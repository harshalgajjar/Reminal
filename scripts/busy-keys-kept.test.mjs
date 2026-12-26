// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Keys typed while the PIN handshake waits out a "busy" answer, on a socket
// that is up, are kept and sent once the handshake is through, however long
// the wait asked for.
//
// The case this was found by (scripts/mobile-input-test, nine quick socket
// closes while typing, with a hardware keyboard too): every reconnect runs a
// PIN handshake, and nine in a few seconds spent the allowance the machine and
// the relay keep for them. The tenth was answered "busy" by the machine (try
// again in 3.5 s) and then by the relay (try again in 40 s). The socket stayed
// open the whole time, the keys typed in it were held, and once the handshake
// was through they had been held 44 s: past INPUT_HOLD_MS, so they were set
// aside for Send or Discard, as for a connection that was gone that long. The
// rule for keys held too long stays for a connection really gone: a busy wait
// the page was told of does not age them. And the page kept asking only three
// times; it now asks for as long as the socket is up, waiting as told.
//
// The page's own functions run here (lifted from app.js), with stand-ins for
// the socket and the clock.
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
const line = (name) => { const m = app.match(new RegExp('\\n\\s*(const ' + name + ' = [^\\n]*;)')); assert.ok(m, name + ' is in app.js'); return m[1]; };
const num = (name) => { const m = app.match(new RegExp('\\b' + name + ' = (\\d+)')); assert.ok(m, name + ' is in app.js'); return Number(m[1]); };
const caseSrc = (from, to) => {
  const a = app.indexOf(from), b = app.indexOf(to, a);
  assert.ok(a > 0 && b > a, from + ' is in app.js');
  return app.slice(a, b);
};

const FUNCS = ['u8ToBase64', 'base64ToU8', 'deliverInput', 'holdInput', 'dropHeldInput', 'keepHeldFor', 'flushHeldInput', 'reholdRetry',
  'undeliveredHere', 'typedLedgerTake', 'typedLedgerChanged', 'undeliveredChars', 'heldCount',
  'undeliveredWaitsHere', 'queueBehindUndelivered', 'undeliveredSplit', 'undeliveredWords', 'undeliveredHasReturn', 'updateHeldChip'];
// The busy wait's own (none before the fix: the test then shows what the page did without them).
const BUSY = ['busyWaitStart', 'heldWaitSettle', 'busyWaiting', 'busyWaitEnd'];

function page() {
  let clock = 1_000_000;
  const timers = [];
  const sent = [], kexSent = [], statuses = [];
  const chip = { hidden: true }, chipText = { textContent: '' }, btn = { hidden: true };
  const els = { 'held-chip': chip, 'held-chip-text': chipText, 'held-send': btn, 'held-discard': { hidden: true } };
  // The relay socket: open, signed in; a close runs its close listeners.
  const sock = () => {
    const s = { readyState: 1, listeners: [], addEventListener(t, f) { if (t === 'close') s.listeners.push(f); } };
    return s;
  };
  const ctx = {
    console, TextEncoder, TextDecoder, Uint8Array, Promise, Math, JSON, btoa, atob, Set, Map, Array, Number, String, Object,
    Date: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f }; timers.push(t); return t; },
    clearTimeout: (t) => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); },
    document: { dispatchEvent() {}, getElementById: (id) => els[id] || null }, Event: class {},
    WebSocket: { OPEN: 1 },
    sessionId: 'AAAA1111', authed: true, cryptoKey: null, agentLive: true,
    heldInput: [], heldBytes: 0, heldSince: 0, heldOverflow: false, heldLateTimer: 0, reholdTries: 0, reholdTimer: 0,
    sendChain: Promise.resolve(), bytesSent: 0, liveOrphans: [], wakeGate: null, notes: [], inputSerial: 0,
    notShownTimer: 0, busyWait: null, sealState: null,
    kexAttempts: new Map(), kexTimer: 0, pakeBusyTries: 0,
    term: { focus() {} },
    viewerNote: (s) => ctx.notes.push(s), dbg() {}, noteKeySent() {},
    liveOrphansFlush() {}, termLinkHold: () => false, termProcWaiting: () => false, endWakeGate() {},
    sentNotShown: () => ({ n: 0, any: false }), wakeSlow: () => false,
    setStatus: (s, kind) => statuses.push({ s, kind }),
    // As the page's: a fresh attempt on this socket, answered by the test.
    sendKexInit: async () => { if (ctx.cryptoKey) return; const id = 'k' + kexSent.length; kexSent.push(id); ctx.kexAttempts.set(id, {}); },
    send: async (m) => { sent.push(new TextDecoder().decode(ctx.base64ToU8(m.data))); return true; },
  };
  ctx.ws = sock();
  for (const c of ['INPUT_HOLD_MS', 'INPUT_HOLD_BYTES', 'REHOLD_TRIES']) ctx[c] = num(c);
  const m = app.match(/\bPAKE_BUSY_MAX_MS = (\d+)/);
  ctx.PAKE_BUSY_MAX_MS = m ? Number(m[1]) : 90000;
  let glue = 'function inputLive() { return !!(cryptoKey && ws && ws.readyState === WebSocket.OPEN); }\n' + line('heldChars').replace(/^const /, 'var ') + '\n';
  for (const n of FUNCS) glue += need(n) + '\n';
  for (const n of BUSY) glue += fnSrc(app, n) + '\n';
  glue += 'var mbbPrev = null;\n';
  for (const n of ['mbbKeysGo', 'mbbTypeKey', 'mbbLinkAnswered']) glue += fnSrc(app, n) + '\n';
  // The page's answer to a handshake answered "busy", as its message switch has it.
  glue += 'async function onMessage(msg) { switch (msg.type) {\n' + caseSrc("        case 'pake_busy': {", "        case 'pake_resp':") + '} }\n';
  // The handshake through (completeKex), and the socket gone (its onclose), as the page has them.
  glue += 'function keyed() { cryptoKey = "K"; if (typeof busyWaitEnd === "function") busyWaitEnd(false); flushHeldInput(); }\n';
  // (onclose runs with the socket already closed, and ws still it.)
  glue += 'function socketGone() { ws.readyState = 3; if (typeof busyWaitEnd === "function") busyWaitEnd(true); for (const f of ws.listeners) f(); ws = null; cryptoKey = null; }\n';
  vm.runInNewContext(glue, ctx);
  const p = {
    ctx, sent, kexSent, statuses, chipText,
    async type(s) { for (const ch of s) await ctx.deliverInput(ch, 0); await ctx.sendChain; },
    // The clock moves on, running the page's timers as it passes them.
    async later(ms) {
      const end = clock + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at);
        const t = timers[0];
        if (!t || t.at > end) break;
        timers.shift(); clock = Math.max(clock, t.at); t.f();
        await ctx.sendChain;
      }
      clock = end;
    },
    // The handshake on this socket is answered "busy" (retry_ms as asked).
    async busy(retryMs) {
      if (!ctx.kexAttempts.size) await ctx.sendKexInit();
      const id = [...ctx.kexAttempts.keys()].pop();
      await ctx.onMessage({ type: 'pake_busy', ex_id: id, retry_ms: retryMs });
    },
    newSocket() { ctx.ws = sock(); ctx.kexAttempts.clear(); },
  };
  return p;
}

test('keys typed while the handshake waits out "busy" for 44 s on a socket that is up are sent once it is through', async () => {
  const p = page();
  await p.busy(3500);       // the machine: try again in 3.5 s
  await p.type('ommand');
  await p.later(4000);
  await p.busy(39800);      // the relay: try again in 40 s
  await p.type(' now 42');
  await p.later(41000);
  assert.ok(p.kexSent.length >= 3, 'asked again after each wait (' + p.kexSent.length + ' asks)');
  p.ctx.keyed();
  await p.ctx.sendChain;
  assert.equal(p.ctx.undeliveredChars(), 0, 'set aside for Send or Discard (held ' + 44 + ' s on an open socket): ' + p.ctx.notes.join(' | '));
  assert.equal(p.sent.join(''), 'ommand now 42', 'every key held, sent once, in order');
});

test('while it waits, the chip says the keys are kept', async () => {
  const p = page();
  await p.busy(39800);
  await p.type('abc');
  await p.later(31000);
  p.ctx.updateHeldChip();
  assert.equal(p.chipText.textContent, '3 characters typed. Waiting for the machine (busy). Your keys are kept.');
});

test('control: keys held while the socket is really gone longer than INPUT_HOLD_MS are set aside, as before', async () => {
  const p = page();
  p.ctx.socketGone();
  await p.type('old');
  await p.later(p.ctx.INPUT_HOLD_MS + 1000);
  p.newSocket();
  p.ctx.keyed();
  await p.ctx.sendChain;
  assert.equal(p.sent.join(''), '', 'not sent by themselves');
  assert.equal(p.ctx.undeliveredChars(), 3, 'they wait for the person');
});

test('a busy wait, then the socket gone: only the time it was gone counts', async () => {
  // 25 s busy on a socket that is up, then 20 s gone: 20 s, under the hold: sent.
  const p = page();
  await p.busy(60000);
  await p.type('abc');
  await p.later(25000);
  p.ctx.socketGone();
  await p.later(20000);
  p.newSocket();
  p.ctx.keyed();
  await p.ctx.sendChain;
  assert.equal(p.sent.join(''), 'abc', 'sent: gone only 20 s');
  // 5 s busy, then 31 s gone: past the hold: set aside.
  const q = page();
  await q.busy(60000);
  await q.type('xyz');
  await q.later(5000);
  q.ctx.socketGone();
  await q.later(q.ctx.INPUT_HOLD_MS + 1000);
  q.newSocket();
  q.ctx.keyed();
  await q.ctx.sendChain;
  assert.equal(q.sent.join(''), '', 'gone longer than the hold: not sent by themselves');
  assert.equal(q.ctx.undeliveredChars(), 3, 'they wait for the person');
});

test('the page keeps asking past three "busy" answers while the socket is up, waiting as told', async () => {
  const p = page();
  for (let i = 0; i < 8; i++) {
    await p.busy(5000);
    const before = p.kexSent.length;
    await p.later(4999);
    assert.equal(p.kexSent.length, before, 'not before the wait asked for (answer ' + (i + 1) + ')');
    await p.later(1001 + 500);
    assert.equal(p.kexSent.length, before + 1, 'asked again after "busy" answer ' + (i + 1) + ' (said: ' + p.statuses.map((x) => x.s).pop() + ')');
  }
  assert.ok(!p.statuses.some((x) => x.kind === 'error'), 'never given up on while the socket is up');
});

test('a "busy" wait is capped, and one with no wait given backs off from 1 s', async () => {
  const p = page();
  await p.busy(3600000); // an hour asked
  const before = p.kexSent.length;
  await p.later(p.ctx.PAKE_BUSY_MAX_MS + 1001);
  assert.equal(p.kexSent.length, before + 1, 'asked again within the cap');
  const q = page();
  await q.busy(0);
  const b2 = q.kexSent.length;
  await q.later(1101);
  assert.equal(q.kexSent.length, b2 + 1, 'no wait given: about 1 s');
});

test('the socket gone during a busy wait: no retry on it (the reconnect takes over)', async () => {
  const p = page();
  await p.busy(5000);
  const before = p.kexSent.length;
  p.ctx.socketGone();
  p.newSocket();
  await p.later(7000);
  assert.equal(p.kexSent.length, before, 'nothing asked on the old socket\'s timer');
});
