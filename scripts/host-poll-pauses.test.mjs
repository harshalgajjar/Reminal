// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The Host menu's stats poll runs only while the menu can be read.
//
// While the Host menu is open the page asks the computer for its stats
// (host_info) every 1.5 s. It went on asking with the page hidden (another
// tab, a phone's screen off) or the window in the background: a message every
// 1.5 s, all day, for a panel nobody could see. Now the poll stops when the
// page is hidden or loses focus, and starts again (asking at once) when it is
// shown and focused with the menu still open. Closing the menu stops it, as
// before.
//
// The page's own functions run here (lifted from app.js) on a clock of the
// test's own.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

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
const need = (name) => { const s = fnSrc(app, name); assert.ok(s, name + ' is in app.js'); return s; };

function page() {
  let clock = 1_000_000, tid = 0;
  const timers = [];
  const sent = [];
  const host = { open: false };
  const doc = { hidden: false, focused: true, getElementById: (id) => (id === 'host' ? host : null), hasFocus: () => doc.focused };
  const ctx = {
    console, Math, JSON,
    Date: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f, id: ++tid }; timers.push(t); return t.id; },
    clearTimeout: (id) => { const i = timers.findIndex((t) => t.id === id); if (i >= 0) timers.splice(i, 1); },
    setInterval: (f, ms) => { const t = { at: clock + ms, every: ms, f, id: ++tid }; timers.push(t); return t.id; },
    clearInterval: (id) => { const i = timers.findIndex((t) => t.id === id); if (i >= 0) timers.splice(i, 1); },
    document: doc,
    sendWin: (type) => sent.push([type, clock]),
    renderHost: () => {}, lastHostInfo: { hostname: 'box' },
    rttSync: () => {},
    hostPollTimer: null,
  };
  let glue = '';
  for (const n of ['hostPollWanted', 'hostPollSync', 'hostPollTick', 'hostWatch']) glue += need(n) + '\n';
  vm.createContext(ctx);
  vm.runInContext(glue, ctx);
  return {
    ctx, host, doc, sent,
    polls: () => sent.filter((s) => s[0] === 'host_info').length,
    timers: () => timers.length,
    advance(ms) {
      const end = clock + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at || a.id - b.id);
        const t = timers[0];
        if (!t || t.at > end) break;
        clock = t.at;
        if (t.every) t.at += t.every; else timers.shift();
        t.f();
      }
      clock = end;
    },
  };
}

// The menu opened: as the page's toggle handler does.
function open(p) { p.host.open = true; p.ctx.hostPollSync(); }

test('open, shown and focused: the stats are asked for every 1.5 s', () => {
  const p = page();
  open(p);
  p.advance(6000);
  assert.equal(p.polls(), 4, 'four polls in 6 s');
});

test('the page losing focus stops the poll; focus back starts it again at once', () => {
  const p = page();
  open(p);
  p.advance(3000);
  assert.equal(p.polls(), 2);
  p.doc.focused = false; p.ctx.hostWatch(); // window blur
  assert.equal(p.ctx.hostPollTimer, null, 'the timer cleared on blur');
  p.advance(30000);
  assert.equal(p.polls(), 2, 'no poll while the window is in the background');
  p.doc.focused = true; p.ctx.hostWatch(); // window focus
  assert.equal(p.polls(), 3, 'asked at once on focus');
  p.advance(3000);
  assert.equal(p.polls(), 5, 'and every 1.5 s again');
});

test('the page hidden stops the poll; shown again starts it', () => {
  const p = page();
  open(p);
  p.doc.hidden = true; p.ctx.hostWatch(); // visibilitychange
  assert.equal(p.ctx.hostPollTimer, null, 'the timer cleared when hidden');
  p.advance(30000);
  assert.equal(p.polls(), 0, 'no poll while hidden');
  p.doc.hidden = false; p.ctx.hostWatch();
  p.advance(1500);
  assert.equal(p.polls(), 2, 'asked at once on being shown, then on the poll');
});

test('a tick that finds the page hidden (its event missed) stops the poll itself', () => {
  const p = page();
  open(p);
  p.doc.hidden = true; // no visibilitychange seen
  p.advance(1500);
  assert.equal(p.polls(), 0);
  assert.equal(p.ctx.hostPollTimer, null, 'the timer cleared');
  assert.equal(p.timers(), 0, 'nothing left running');
});

test('closed: shown or focused again never starts it', () => {
  const p = page();
  open(p);
  p.host.open = false; p.ctx.hostPollSync(); // the toggle handler on close
  assert.equal(p.ctx.hostPollTimer, null);
  p.ctx.hostWatch();
  p.advance(10000);
  assert.equal(p.polls(), 0, 'no poll with the menu closed');
});

test('the page watches visibility, blur and focus with it', () => {
  for (const [on, ev] of [['document', 'visibilitychange'], ['window', 'blur'], ['window', 'focus']]) {
    assert.ok(new RegExp(on + "\\.addEventListener\\('" + ev + "', hostWatch\\)").test(app), on + ' ' + ev + ' calls hostWatch');
  }
  const toggle = app.match(/getElementById\('host'\)\.addEventListener\('toggle', \(e\) => \{[\s\S]*?\n    \}\);/);
  assert.ok(toggle, 'the Host menu toggle handler is in app.js');
  assert.ok(/hostPollSync\(\)/.test(toggle[0]), 'the toggle handler starts and stops the poll through hostPollSync');
  assert.ok(!/setInterval/.test(toggle[0]), 'no poll of its own in the toggle handler');
});
