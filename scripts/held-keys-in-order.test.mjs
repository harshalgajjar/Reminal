// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Keys that wait for the person (held too long while not connected, or a
// lost socket's that could not be sent again: "may not have been delivered",
// Send and Discard) are never overtaken by keys typed after them.
//
// The case this was found by (offline, a network that dropped five times
// in 20 s, both sides): the page held 119 keys while it reconnected, past
// INPUT_HOLD_MS, so once live they were kept for the person rather than sent.
// The keys typed next went through at once, ahead of them: the program got
// the newer keys with a hole where the older ones were, and Send would have
// typed the older ones after them, out of order. Now newer keys queue behind
// the older ones: Send types all of them in the order typed, Discard lets all
// of them go, and the chip counts all of them.
//
// The page's own functions run here (lifted from app.js), on a stand-in
// socket that records what is put on it.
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

const FUNCS = ['u8ToBase64', 'base64ToU8', 'deliverInput', 'holdInput', 'dropHeldInput', 'keepHeldFor', 'flushHeldInput', 'reholdRetry',
  'undeliveredHere', 'typedLedgerTake', 'typedLedgerChanged', 'undeliveredChars', 'heldCount', 'discardHeld'];
// The page's helpers for keys queued behind (none before the fix: the test
// then shows what the page did without them).
const OPTIONAL = ['undeliveredWaitsHere', 'queueBehindUndelivered', 'undeliveredSplit', 'undeliveredWords'];

function page(sid = 'AAAA1111') {
  let clock = 1_000_000;
  const sent = [];
  const ctx = {
    console, TextEncoder, TextDecoder, Uint8Array, Promise, Math, JSON, btoa, atob, Set, Map, Array, Number, String, Object,
    Date: { now: () => clock },
    setTimeout: () => 0, clearTimeout() {},
    document: { dispatchEvent() {}, getElementById() { return null; } }, Event: class {},
    sessionId: sid, live: true,
    heldInput: [], heldBytes: 0, heldSince: 0, heldOverflow: false, heldLateTimer: 0, reholdTries: 0, reholdTimer: 0,
    sendChain: Promise.resolve(), bytesSent: 0, liveOrphans: [], wakeGate: null, notes: [], inputSerial: 0,
    term: { focus() {} },
    updateHeldChip() {}, heldWaitSettle() {}, busyWaitEnd() {}, viewerNote: (s) => ctx.notes.push(s), dbg() {}, noteKeySent() {},
    liveOrphansFlush() {}, termLinkHold: () => false, termProcWaiting: () => false, endWakeGate() {},
    send: async (m) => { sent.push(new TextDecoder().decode(ctx.base64ToU8(m.data))); return true; },
  };
  for (const c of ['INPUT_HOLD_MS', 'INPUT_HOLD_BYTES', 'REHOLD_TRIES']) ctx[c] = num(c);
  let glue = 'function inputLive() { return live; }\n' + line('heldChars').replace(/^const /, 'var ') + '\n';
  for (const n of FUNCS) glue += need(n) + '\n';
  for (const n of OPTIONAL) glue += fnSrc(app, n) + '\n';
  // A swap's kept socket (make before break): none here.
  glue += 'var mbbPrev = null;\n';
  for (const n of ['mbbKeysGo', 'mbbTypeKey', 'mbbLinkAnswered']) glue += fnSrc(app, n) + '\n';
  vm.runInNewContext(glue, ctx);
  const type = async (s) => { for (const ch of s) await ctx.deliverInput(ch, 0); };
  return { ctx, sent, type, later: (ms) => { clock += ms; } };
}

// The flap: keys held past INPUT_HOLD_MS while not connected, kept for the
// person once live; keys typed after that.
async function flapped(p, typeNew = true) {
  p.ctx.live = false;
  await p.type('old');
  p.later(p.ctx.INPUT_HOLD_MS + 1000);
  p.ctx.live = true;
  p.ctx.flushHeldInput();
  assert.equal(p.sent.join(''), '', 'keys held past INPUT_HOLD_MS are not sent by themselves');
  assert.equal(p.ctx.undeliveredChars(), 3, 'they wait for the person');
  if (typeNew) await p.type('new');
}

test('keys typed after older ones that wait for the person queue behind them; Send types all, in order', async () => {
  const p = page();
  await flapped(p);
  assert.equal(p.sent.join(''), '', 'a key typed after older ones that wait was sent ahead of them (the program got "new" without "old")');
  assert.equal(p.ctx.undeliveredChars(), 6, 'the chip counts all of them');
  assert.equal(p.ctx.typedLedgerTake(), 'oldnew', 'Send types all of them, in the order typed');
  await p.type('!');
  assert.equal(p.sent.join(''), '!', 'once nothing waits, a key goes at once');
});

test('Discard lets the whole queue go, the newer keys with the older', async () => {
  const p = page();
  await flapped(p);
  p.ctx.discardHeld();
  assert.equal(p.ctx.undeliveredChars(), 0, 'nothing left waiting');
  assert.equal(p.sent.join(''), '', 'nothing of the queue was typed');
  await p.type('x');
  assert.equal(p.sent.join(''), 'x', 'after Discard, a key goes at once');
});

test('keys held while not connected go behind older ones that wait, once live', async () => {
  const p = page();
  await flapped(p);
  p.ctx.live = false;
  await p.type('more');
  p.ctx.live = true;
  p.ctx.flushHeldInput();
  assert.equal(p.sent.join(''), '', 'nothing overtakes the older keys');
  assert.equal(p.ctx.typedLedgerTake(), 'oldnewmore', 'all of them, in the order typed');
});

// The chip's line (its signed words), counted in characters.
test('the chip: old keys only', async () => {
  const p = page();
  await flapped(p, false);
  const s = p.ctx.undeliveredSplit(0);
  assert.deepEqual({ ...s }, { old: 3, since: 0 });
  assert.equal(p.ctx.undeliveredWords(s.old, s.since), '3 characters may not have been delivered');
});

test('the chip: old keys and keys typed since', async () => {
  const p = page();
  await flapped(p);
  const s = p.ctx.undeliveredSplit(0);
  assert.equal(p.ctx.undeliveredWords(s.old, s.since), '3 characters may not have been delivered. The 3 typed since wait until you send or discard');
  assert.equal(p.ctx.undeliveredWords(12, 5), '12 characters may not have been delivered. The 5 typed since wait until you send or discard');
});

test('the chip: singulars', () => {
  const p = page();
  assert.equal(p.ctx.undeliveredWords(1, 1), '1 character may not have been delivered. The 1 typed since waits until you send or discard');
  assert.equal(p.ctx.undeliveredWords(1, 0), '1 character may not have been delivered');
});

test('the chip: keys held while not connected count as typed since', async () => {
  const p = page();
  await flapped(p);
  p.ctx.live = false;
  await p.type('ab');
  const s = p.ctx.undeliveredSplit(p.ctx.heldCount());
  assert.deepEqual({ ...s }, { old: 3, since: 5 });
});

// With #804 (a late link ok joins the new stream to the old count): an ack shows the older keys did arrive, and
// their group leaves. The keys queued behind it then waited for nothing: released by themselves, in the order
// typed, and typing goes on (before: they stayed "undelivered" for good, and every key after queued behind them).
test('an ack that clears the older keys releases the keys queued behind them, in order', async () => {
  const p = page();
  await flapped(p);
  await p.type('!?');
  const old = p.ctx.liveOrphans.find((g) => !g.behind);
  old.state = 'resent'; // as onTermAck leaves a group every piece of which the machine acked
  p.ctx.typedLedgerChanged();
  await p.ctx.sendChain;
  assert.equal(p.sent.join(''), 'new!?', 'the queued keys went, in the order typed');
  assert.equal(p.ctx.undeliveredChars(), 0, 'nothing left in the chip');
  await p.type('x');
  assert.equal(p.sent.join(''), 'new!?x', 'typing goes on at once');
});

test('another session\'s kept keys hold back nothing here', async () => {
  const p = page();
  p.ctx.liveOrphans.push({ st: null, sid: 'BBBB2222', pieces: [], unconf: [{ n: 0, at: 0, plain: p.ctx.u8ToBase64(new TextEncoder().encode('theirs')) }], at: 0, state: 'undelivered' });
  await p.type('mine');
  assert.equal(p.sent.join(''), 'mine', 'keys for this session go at once');
});
