// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A tap on a notification opens what it names. A machine's alert names one of
// its sessions ("/?s=" and its id): the service worker (sw.js) tells an open
// reminal page to open it and brings that page forward, or opens a page there
// when none is open; the page opens it as a tap in its session dock would. A
// `reminal notify` notification the page shows itself opens the session that
// said it. These run sw.js and the page's own functions (lifted from app.js)
// against stand-ins.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const sw = readFileSync(new URL('../internal/client/web/sw.js', import.meta.url), 'utf8');
const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');

function fnSrc(src, name) {
  let start = src.indexOf('async function ' + name + '(');
  if (start < 0) start = src.indexOf('function ' + name + '(');
  if (start < 0) return '';
  let i = src.indexOf('{', start), depth = 0, q = '';
  for (; i < src.length; i++) {
    const ch = src[i];
    if (q) { if (ch === '\\') i++; else if (ch === q) q = ''; continue; }
    if (ch === '/' && src[i + 1] === '/') { i = src.indexOf('\n', i); continue; }
    if (ch === '/' && src[i + 1] === '*') { i = src.indexOf('*/', i) + 1; continue; }
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '{') depth++;
    else if (ch === '}' && --depth === 0) return src.slice(start, i + 1);
  }
  throw new Error(name + ': no end');
}
// Out of the vm's realm, so deepEqual compares values, not prototypes.
const plain = (x) => JSON.parse(JSON.stringify(x));
const need = (name) => { const s = fnSrc(app, name); assert.ok(s, name + ' is in app.js'); return s; };

// ------------------------------------------------------------- the worker
const ORIGIN = 'https://reminal.example';

// sw.js in a vm, with the windows open on its origin (first = first listed).
function worker(windows) {
  const handlers = {};
  const opened = [];
  const self = {
    location: new URL(ORIGIN + '/sw.js'),
    addEventListener: (type, fn) => { handlers[type] = fn; },
    skipWaiting() {},
    registration: { showNotification: async () => {}, getNotifications: async () => [] },
    clients: {
      claim: async () => {},
      matchAll: async () => windows,
      openWindow: async (u) => { opened.push(u); return null; },
    },
  };
  vm.runInNewContext(sw, { self, URL, caches: {}, Response: class {}, console });
  async function tap(url) {
    let closed = false, done;
    handlers.notificationclick({
      notification: { data: { url }, close() { closed = true; } },
      waitUntil(p) { done = p; },
    });
    await done;
    assert.ok(closed, 'the notification is closed');
  }
  return { tap, opened };
}

function win(path, focused = false) {
  return {
    url: ORIGIN + path,
    focused,
    posted: [],
    focusedBy: 0,
    postMessage(m) { this.posted.push(plain(m)); },
    focus() { this.focusedBy++; return Promise.resolve(this); },
  };
}
const open = (url) => ({ type: 'notification-open', url });

test('a tap with the page open on the session it names: that page opens it and comes forward', async () => {
  const other = win('/?s=ABCD2345', true), same = win('/?s=WXYZ6789');
  const w = worker([other, same]);
  await w.tap('/?s=WXYZ6789');
  assert.deepEqual(same.posted, [open('/?s=WXYZ6789')]);
  assert.equal(same.focusedBy, 1);
  assert.deepEqual(other.posted, []);
  assert.equal(other.focusedBy, 0);
  assert.deepEqual(w.opened, []);
});

test('a tap with the page open on another session: the page in front is told to open it', async () => {
  const back = win('/?s=PQRS2345'), front = win('/?s=ABCD2345', true);
  const w = worker([back, front]);
  await w.tap('/?s=WXYZ6789');
  assert.deepEqual(front.posted, [open('/?s=WXYZ6789')]);
  assert.equal(front.focusedBy, 1);
  assert.deepEqual(back.posted, []);
  assert.deepEqual(w.opened, []);
});

test('a tap with the page open on no session (signed out, or home)', async () => {
  const home = win('/');
  const w = worker([home]);
  await w.tap('/?s=WXYZ6789');
  assert.deepEqual(home.posted, [open('/?s=WXYZ6789')]);
  assert.equal(home.focusedBy, 1);
  assert.deepEqual(w.opened, []);
});

test('a tap with no page open opens one on the session it names', async () => {
  const w = worker([]);
  await w.tap('/?s=WXYZ6789');
  assert.deepEqual(w.opened, ['/?s=WXYZ6789']);
});

test('a window that is not the page (a mirrored window tab, another page) is not the one told', async () => {
  const pane = win('/?s=WXYZ6789&pane=win%3A1', true), page = win('/guides/', false);
  const w = worker([pane, page]);
  await w.tap('/?s=WXYZ6789');
  assert.deepEqual(pane.posted, []);
  assert.deepEqual(page.posted, []);
  assert.deepEqual(w.opened, ['/?s=WXYZ6789']);
});

test('an alert that names no session brings the page forward, or opens home', async () => {
  const front = win('/?s=ABCD2345', true);
  const w = worker([win('/?s=PQRS2345'), front]);
  await w.tap('/');
  assert.equal(front.focusedBy, 1);
  assert.deepEqual(front.posted, [open('/')]);
  const none = worker([]);
  await none.tap('/');
  assert.deepEqual(none.opened, ['/']);
});

test('an address the worker does not take (elsewhere, a fragment, more parameters) is home', async () => {
  for (const bad of ['https://elsewhere.example/', '/?s=WXYZ6789#1234', '/?s=WXYZ6789&x=1', '/?s=wxyz6789', '//elsewhere.example/']) {
    const w = worker([]);
    await w.tap(bad);
    assert.deepEqual(w.opened, ['/'], bad);
  }
});

// ---------------------------------------------------------------- the page
// The page's handlers, with sessdockConnect (what a tap in the session dock
// runs) watched: every open goes through it.
function page({ sessionId = '', pins = {}, live = false, asleep = [], paneOnly = '' } = {}) {
  const calls = { dock: [], owned: [], pin: [], woken: [], focus: 0, tokens: 0 };
  const shown = [];
  const ctx = {
    sessionId, paneOnly, calls, shown,
    historyPin: (id) => pins[id] || '',
    sessdockDialing: () => live,
    wakeIfAsleep: (id) => { if (!asleep.includes(id)) return false; calls.woken.push(id); return true; },
    connectOwned: (id) => calls.owned.push(id),
    connectToSession: (id, pin) => calls.pin.push(plain([id, pin])),
    deliverAlertTokens: () => { calls.tokens++; },
    term: { write() {} },
    viewerNote() {},
  };
  class Notification {
    constructor(title, opts) { this.title = title; this.opts = opts; this.closed = false; shown.push(this); }
    close() { this.closed = true; }
  }
  Notification.permission = 'granted';
  ctx.Notification = Notification;
  ctx.window = { Notification, focus: () => { calls.focus++; } };
  vm.createContext(ctx);
  vm.runInContext([
    need('sessdockConnect').replace('function sessdockConnect(', 'function realSessdockConnect('),
    'function sessdockConnect(e) { calls.dock.push(e.id); return realSessdockConnect(e); }',
    need('openNotificationTarget'),
    need('serviceWorkerMessage'),
    need('fireNotification'),
  ].join('\n'), ctx);
  return ctx;
}
const posted = (url) => ({ data: { type: 'notification-open', url } });

test('the page opens a posted session as a tap in its session dock would', () => {
  // Another session open here: switched to it, PIN-free as an owner.
  let p = page({ sessionId: 'ABCD2345', live: true });
  p.serviceWorkerMessage(posted('/?s=WXYZ6789'));
  assert.deepEqual(p.calls.dock, ['WXYZ6789']);
  assert.deepEqual(p.calls.owned, ['WXYZ6789']);
  // One this browser keeps a PIN for: with that PIN.
  p = page({ pins: { WXYZ6789: '424242' } });
  p.serviceWorkerMessage(posted('/?s=WXYZ6789'));
  assert.deepEqual(p.calls.pin, [['WXYZ6789', '424242']]);
  // Already open and live here: nothing to do.
  p = page({ sessionId: 'WXYZ6789', live: true });
  p.serviceWorkerMessage(posted('/?s=WXYZ6789'));
  assert.deepEqual(p.calls.dock, ['WXYZ6789']);
  assert.deepEqual([p.calls.owned, p.calls.pin], [[], []]);
  // Asleep: woken.
  p = page({ asleep: ['WXYZ6789'] });
  p.serviceWorkerMessage(posted('/?s=WXYZ6789'));
  assert.deepEqual(p.calls.woken, ['WXYZ6789']);
});

test('the page opens nothing for home, a stray address, or in a mirrored window tab', () => {
  for (const url of ['/', '/?s=WXYZ6789#1', 'https://elsewhere.example/?s=WXYZ6789', undefined]) {
    const p = page({ sessionId: 'ABCD2345' });
    p.serviceWorkerMessage(posted(url));
    assert.deepEqual(p.calls.dock, [], String(url));
  }
  const p = page({ paneOnly: 'win:1' });
  p.serviceWorkerMessage(posted('/?s=WXYZ6789'));
  assert.deepEqual(p.calls.dock, []);
  // The worker's other word still lands.
  p.serviceWorkerMessage({ data: { type: 'alert-token' } });
  assert.equal(p.calls.tokens, 1);
});

test('a tap on a `reminal notify` notification opens the session that said it', () => {
  const p = page({ sessionId: 'ABCD2345', live: true });
  p.fireNotification('build finished');
  assert.equal(p.shown.length, 1);
  const n = p.shown[0];
  assert.equal(typeof n.onclick, 'function', 'the notification answers a tap');
  // The page has moved to another session since.
  p.sessionId = 'WXYZ6789';
  let prevented = false;
  n.onclick({ preventDefault() { prevented = true; } });
  assert.ok(prevented, 'the browser does not also focus some other window');
  assert.equal(p.calls.focus, 1, 'the page comes forward');
  assert.ok(n.closed);
  assert.deepEqual(p.calls.dock, ['ABCD2345']);
  assert.deepEqual(p.calls.owned, ['ABCD2345']);
});
