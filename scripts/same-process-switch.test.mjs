// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The machine's relay socket switched (a second socket it dialled and moved
// to, or any reconnect of the same process) is invisible to the page: the
// relay says agent_online, the page handshakes again, and the answer opens
// under the very session key it had (the same kid). That is the same
// process, so the page keeps what it had: its handshake state (the same
// object, its count and unacked pieces), its key, and the direct channel.
// No terminal reopened, no WebRTC renegotiated; what the old socket lost is
// sent again by number, and every key arrives once, in order.
//
// Found by an end-to-end run: on every agent_online the page dropped its
// handshake state and reopened the direct channel at once, before the
// handshake said whether it was the same process. A socket switch then
// reopened the terminal two or three times, and the page's count read
// as gone (no pieces) right after.
//
// A new process (another kid) is reset exactly as before. Until the answer
// says which, sealed frames wait behind it, and are opened under the key
// that is right for them. An answer that never comes ends the wait after a
// cap, into the reset as before.
//
// The page's own functions run here (lifted from app.js), on a stand-in
// socket and a stand-in machine that types each numbered piece once.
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
const num = (name, dflt) => { const m = app.match(new RegExp('\\b' + name + ' = (\\d+)')); if (dflt === undefined) assert.ok(m, name + ' is in app.js'); return m ? Number(m[1]) : dflt; };
// A stretch of app.js, as it is, from one text to (not including) another.
function between(from, to) {
  const a = app.indexOf(from);
  assert.ok(a >= 0, JSON.stringify(from.slice(0, 50)) + ' is in app.js');
  const b = app.indexOf(to, a + from.length);
  assert.ok(b > a, JSON.stringify(to.slice(0, 50)) + ' follows it');
  return app.slice(a + from.length, b);
}
// What agent_online does to the key and the handshake state (from the
// machine key forgotten to the handshake started again).
const onlineSrc = between('// next handshake, and an ask still open is sent again after it.', '// Only when the kex_init auth_ok already sent cannot serve.');
// What a PIN handshake's answer does once its key is made and still wanted.
const installSrc = between('if (ws !== kexSock || cryptoKey || kexAttempts.get(msg.ex_id) !== att) return;', "dbg('✓ handshake complete");
// How a message from the relay is taken before it is acted on: behind a key
// still coming, then opened (sealed) or dropped.
const inboundSrc = between('const msgSock = ws; // the connection this message arrived on', "if (DEBUG) dbg('◀ '");

const FUNCS = ['u8ToBase64', 'base64ToU8', 'send', 'deliverInput', 'holdInput', 'dropHeldInput', 'keepHeldFor', 'flushHeldInput', 'reholdRetry',
  'undeliveredWaitsHere', 'queueBehindUndelivered',
  'termNumber', 'termRemember', 'termRekey', 'termResend', 'liveLost', 'liveSameProcess', 'liveOrphansFlush', 'undeliveredHere', 'typedLedger',
  'typedLedgerTake', 'typedLedgerChanged', 'undeliveredChars', 'termCapsSeen', 'termCapsForget', 'termRetag', 'termEpochOK', 'termSameProcess',
  'termAskAcks', 'termKeepPeer', 'termCountsFor', 'onTermAck', 'termSendWanted', 'termOnHandshake', 'termLinkWatch', 'termLinkSend', 'termLinkOk',
  'termLinkFail', 'termLinkRelease', 'termContinue', 'termResendOld', 'termLinkHold', 'termLinkFlush', 'termProcGone', 'termProcWaiting',
  'termProcWaitStart', 'termProcTag', 'termProcWaitEnd', 'termAckCheck', 'termMergedPieces', 'termMergedDrop', 'termCapUndelivered'];
// The keep of a socket switch (absent from a page without it).
const KEEP = ['sealKeepStart', 'sealKeptDrop', 'sealSettle', 'sealKeptResend', 'sealDrop'];
const CONSTS = ['TERM_RESEND_MS', 'TERM_RESEND_MAX', 'LIVE_RESEND_MARGIN_MS', 'TERM_LINK_WAIT_MS', 'TERM_LINK_CAP_MS', 'TERM_LINK_DRAIN_MS',
  'TERM_UNACKED_MAX', 'TERM_PROC_WAIT_MS', 'TERM_ACK_STALE_MS', 'TERM_UNDELIVERED_GROUPS', 'INPUT_HOLD_MS', 'INPUT_HOLD_BYTES', 'REHOLD_TRIES',
  'KEX_TIMEOUT_MS'];

// A stand-in machine process: its session key (kid), its tag, the streams
// its handshakes issued, its counts (stream -> last typed), its frame
// counter, and what its program was given.
class Machine {
  constructor() { this.gen = 0; this.program = ''; this.nextStream = 0; this.fresh(); }
  // A new process: a key, a tag, streams and counts of its own.
  fresh() { this.gen++; this.kid = 'k' + this.gen; this.epoch = 'e' + this.gen; this.streams = new Set(); this.last = new Map(); this.ctr = 0; }
  issue() { const s = ++this.nextStream; this.streams.add(s); return s; }
  // A numbered piece on stream s: opened only if this process issued s (it is
  // sealed under that handshake's key), typed once.
  take(s, n, text, direct) {
    if (!this.streams.has(s)) return;
    const last = this.last.get(s) || 0;
    if (!n) { this.program += text; return; }
    if (direct ? n !== last + 1 : n <= last) return; // a channel copy only when next; a relay copy past the last
    this.last.set(s, n);
    this.program += text;
  }
  ack(s) { return this.last.get(s) || 0; }
  // Output, sealed under this process's key.
  frame(text) { return { type: 'sealed', inner: 'output', ctr: ++this.ctr, kid: this.kid, text }; }
}

function page(sid = 'AAAA1111') {
  const m = new Machine();
  let clock = 1_000_000;
  const timers = [];
  const net = { lose: false, frames: [] };
  const seen = { retry: 0, opened: [], refused: [] };
  const ctx = {
    console, TextEncoder, TextDecoder, Uint8Array, Promise, Math, JSON, btoa, atob, Set, Map, Array, Number, String, Object,
    Date: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f }; timers.push(t); return t; },
    clearTimeout: (t) => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); },
    document: { dispatchEvent() {}, getElementById() { return null; } },
    window: {}, WebSocket: { OPEN: 1 }, Event: class {}, DEBUG: false,
    sessionId: sid, viewerId: 'v1', authed: true, cryptoKey: null, sealState: null, ws: null,
    live: true, agentLive: true, rtcTerm: null, rtcPc: null, termInAt: 0, typeDiag: null,
    heldInput: [], heldBytes: 0, heldSince: 0, heldOverflow: false, heldLateTimer: 0, reholdTries: 0, reholdTimer: 0,
    sendChain: Promise.resolve(), bytesSent: 0, termLive: false, termStream: 0, termN: 0,
    liveOrphans: [], termCaps: { sid: '', link: false, acks: false, epoch: '', from: [] }, termHs: { sid: '', kid: '' }, termLastSt: null, termLastSid: '',
    termProcWait: null, termProc: 1, termLastAckAt: 0, term: { cols: 80, rows: 24 },
    kexAttempts: new Set(), ownerAttempts: new Set(), kexExID: '', ownerCheckingSock: null, earlyResume: null,
    keyComing: null, droppedBeforeKey: null, unparkProbe: null, sealKept: null, winStreamsNeedRestart: false,
    notes: [],
    updateHeldChip() {}, heldWaitSettle() {}, busyWaitEnd() {}, viewerNote: (s) => ctx.notes.push(s), dbg() {}, noteKeySent() {}, keyAskReset() {}, rttPong() {},
    setStatus() {}, warmFailed() {}, relayCopyDrawn: () => false, SEAL_SKIPPED: Object.freeze({ type: '' }),
    retryWebRTC: () => { seen.retry++; ctx.rtcTerm = null; },
    sealable: (t) => !!t && !['pake_resp', 'own_resp', 'agent_online', 'connected', 'pong', 'sealed'].includes(t),
    encrypt: async (_k, d) => 'sealed:' + (typeof d === 'string' ? btoa(d) : ctx.u8ToBase64(d)),
    // A sealed frame opens only under the key it was sealed under, past the
    // last counter this handshake state opened.
    unsealIn: async (f) => {
      const st = ctx.sealState;
      if (!st || st.kid !== f.kid || f.ctr <= st.inLast) { seen.refused.push(f.text + '@' + (st ? st.kid : '-')); return null; }
      st.inLast = f.ctr;
      seen.opened.push(f.text + '@' + st.kid);
      return { type: f.inner, text: f.text };
    },
  };
  for (const c of CONSTS) ctx[c] = num(c);
  ctx.KEY_SETTLE_CAP_MS = num('KEY_SETTLE_CAP_MS', 0);
  let glue = 'function inputLive() { return !!(live && agentLive && authed && cryptoKey && ws && ws.readyState === 1); }\n';
  for (const n of ['termCapable', 'termAcking', 'termRunResendable']) glue += line(n).replace(/^const /, 'var ') + '\n';
  for (const n of FUNCS) glue += need(n) + '\n';
  for (const n of KEEP) glue += fnSrc(app, n) + '\n';
  glue += 'function agentOnline(msg) {\n' + onlineSrc + '\n}\n';
  glue += 'function installKey(st, key, kexSock) {\n' + installSrc + '\n}\n';
  glue += 'async function inbound(msg) {\nconst msgSock = ws;\n' + inboundSrc + '\nreturn msg;\n}\n';
  glue += 'var mbbPrev = null;\n';
  for (const n of ['mbbKeysGo', 'mbbTypeKey', 'mbbLinkAnswered', 'mbbOnMessage']) glue += fnSrc(app, n) + '\n';
  vm.runInNewContext(glue, ctx);

  const text = (data) => { try { return new TextDecoder().decode(ctx.base64ToU8(data.slice(7))); } catch (_) { return '?'; } };
  // The page's relay socket (it stays the same: it is the machine's that switched).
  const sock = {
    readyState: 1,
    send: (s) => {
      const f = JSON.parse(s);
      const st = ctx.sealState;
      net.frames.push({ ...f, stream: st && st.stream });
      if (net.lose) return;
      if (f.type === 'data') m.take(st.stream, f.seq || 0, text(f.data), false);
      if (f.type === 'term_ack') p.later(() => { if (ctx.sealState === st) p.ackNow(st.stream); });
    },
    sendAs: (s, st) => {
      const f = JSON.parse(s);
      net.frames.push({ ...f, stream: st.stream, as: true });
      if (net.lose) return;
      if (f.type === 'data' && st.kid === m.kid) m.take(st.stream, f.seq || 0, text(f.data), false);
    },
  };
  // The direct channel (its peer is the machine process's own).
  const channel = () => ({
    readyState: 'open',
    send: (s) => { const o = JSON.parse(s); if (!net.lose) m.take(o.s, o.n, text(o.data), true); },
  });
  const p = {
    ctx, m, net, seen, pend: [], sock,
    now: () => clock,
    later(f) { p.pend.push(f); },
    async settle() {
      for (let i = 0; i < 8; i++) {
        await ctx.sendChain; await new Promise((r) => setImmediate(r));
        const fs = p.pend.splice(0); for (const f of fs) f();
      }
    },
    async advance(ms) {
      const end = clock + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at);
        const t = timers[0];
        if (!t || t.at > end) break;
        timers.shift(); clock = Math.max(clock, t.at); t.f();
        await p.settle();
      }
      clock = end;
    },
    // A handshake's answer, as completeKex installs it: a stream the machine
    // issued, under its session key now (kid), its frame counter then.
    async answer() {
      const stream = m.issue();
      const st = { stream, numbers: true, inAt: 0, inLast: m.ctr, agentAt: m.ctr, outCtr: 0, kid: m.kid };
      ctx.installKey(st, 'K' + m.kid, ctx.ws);
      await p.settle();
      return st;
    },
    offer() { ctx.termCapsSeen({ termLink: true, termAck: true, termEpoch: m.epoch, termFrom: [] }); },
    ackNow(s) { ctx.onTermAck(s, m.ack(s), m.epoch, 0, []); },
    inbound() { if (ctx.sealState) ctx.sealState.inAt = clock; },
    async type(s) { for (const c of s) { ctx.deliverInput(c, 0); await p.settle(); clock += 120; } },
    // What the page does next once a key is in (startSessionFlow): what was
    // held goes, and the direct channel is asked for if there is none.
    async live() { ctx.flushHeldInput(); await p.settle(); },
    chars: () => ctx.undeliveredChars(),
    unacked: () => { const st = ctx.sealState; return st && st.termSent ? st.termSent.filter((x) => !x.acked).length : -1; },
    newChannel() { ctx.rtcTerm = channel(); if (ctx.sealState) { ctx.sealState.termCh = ctx.rtcTerm; } },
  };
  ctx.ws = sock;
  return p;
}

// A page joined to a machine that links and acks, its direct channel open.
async function joined() {
  const p = page();
  await p.answer();
  p.offer();
  p.newChannel();
  await p.settle();
  return p;
}

test('(a) the machine\'s socket switched, the answer under the same key: the handshake state, its count and the direct channel kept; every key once, in order', async () => {
  const p = await joined();
  await p.type('abc');
  p.ackNow(p.ctx.sealState.stream);
  const st0 = p.ctx.sealState, ch0 = p.ctx.rtcTerm;
  // The old socket goes with these (on both paths: the machine was switching).
  p.net.lose = true;
  await p.type('de');
  p.net.lose = false;
  p.ctx.agentOnline({ type: 'agent_online' });
  assert.equal(p.ctx.sealState, st0, 'kept while the handshake runs');
  assert.ok(p.unacked() >= 0, 'its count is never gone (unacked ' + p.unacked() + ')');
  assert.equal(p.seen.retry, 0, 'the direct channel kept while the handshake runs');
  await p.type('fg'); // typed while the answer is on its way
  await p.answer();
  await p.live();
  assert.equal(p.ctx.sealState, st0, 'the same handshake state, as it was');
  assert.equal(p.ctx.rtcTerm, ch0, 'the same direct channel: no terminal reopened');
  assert.equal(p.seen.retry, 0, 'no WebRTC renegotiation');
  assert.equal(p.ctx.termProcWaiting(), false, 'nothing waits for a tag');
  p.ackNow(st0.stream);
  assert.equal(p.m.program, 'abcdefg', 'the keys before, lost and during, once each, in order');
  assert.equal(p.unacked(), 0, 'every piece acked on the count kept');
  assert.equal(st0.termSent.length > 0, true, 'its pieces intact');
  await p.type('hi');
  p.ackNow(st0.stream);
  assert.equal(p.m.program, 'abcdefghi', 'and after it');
  assert.equal(p.chars(), 0, 'no chip');
  await p.advance(70000);
  assert.equal(p.m.program, 'abcdefghi', 'never typed again');
  assert.equal(p.chars(), 0);
});

test('(a) a second agent_online before the answer (the machine switched twice): still kept, once', async () => {
  const p = await joined();
  await p.type('ab');
  p.ackNow(p.ctx.sealState.stream);
  const st0 = p.ctx.sealState;
  p.ctx.agentOnline({ type: 'agent_online' });
  p.ctx.agentOnline({ type: 'agent_online' });
  await p.type('cd');
  await p.answer();
  await p.live();
  p.ackNow(st0.stream);
  assert.equal(p.ctx.sealState, st0);
  assert.equal(p.seen.retry, 0);
  assert.equal(p.m.program, 'abcd');
  assert.equal(p.unacked(), 0);
});

test('(b) control: the answer under another key (a new process) resets as before', async () => {
  const p = await joined();
  await p.type('ab');
  p.ackNow(p.ctx.sealState.stream);
  const st0 = p.ctx.sealState;
  p.net.lose = true;
  await p.type('cd'); // lost: the new process never had them
  p.net.lose = false;
  p.inbound();
  p.m.fresh();
  p.ctx.agentOnline({ type: 'agent_online' });
  const st1 = await p.answer();
  assert.notEqual(p.ctx.sealState, st0, 'the old handshake state is not kept');
  assert.equal(p.ctx.sealState, st1, 'the new one is this connection\'s');
  assert.equal(p.seen.retry, 1, 'the direct channel renegotiated, once');
  assert.ok(st0.termOld || p.ctx.termProcWaiting(), 'the old count is the old process\'s, or the tag is waited for');
  p.offer();
  await p.settle();
  assert.equal(p.ctx.undeliveredChars(), 2, 'the unacked keys are in the chip ("cd")');
  await p.type('ef');
  assert.equal(p.m.program, 'ab', 'nothing typed ahead of them');
  const t = p.ctx.typedLedgerTake();
  assert.equal(t, 'cdef', 'Send takes them in the order typed');
});

test('(c) frames before the answer wait for it, and are opened under the key that is right for them', async () => {
  for (const same of [true, false]) {
    const p = await joined();
    const st0 = p.ctx.sealState;
    const before = p.m.frame('old-1');
    assert.ok(await p.ctx.inbound(before), 'a frame before the switch opens');
    p.ctx.agentOnline({ type: 'agent_online' });
    if (!same) p.m.fresh();
    // Sent ahead of the answer on the machine's new socket, then the answer.
    const early = [p.m.frame('early-1'), p.m.frame('early-2')];
    const got = early.map((f) => p.ctx.inbound(f));
    await p.settle();
    assert.deepEqual(p.seen.refused, [], (same ? 'same' : 'new') + ': none tried under a key not yet proven');
    // The answer: under a new process's key, its counter then is past the
    // frames it sent before it (the resume asks for the screen again).
    const st1 = await p.answer();
    const out = await Promise.all(got);
    const after = await p.ctx.inbound(p.m.frame('late-1'));
    if (same) {
      assert.equal(p.ctx.sealState, st0, 'same: the kept state');
      assert.deepEqual(out.map((x) => x && x.text), ['early-1', 'early-2'], 'same: opened, once, in order');
      assert.equal(after && after.text, 'late-1');
      assert.deepEqual(p.seen.opened, ['old-1@k1', 'early-1@k1', 'early-2@k1', 'late-1@k1'], 'all under the one key, in order');
    } else {
      assert.equal(p.ctx.sealState, st1, 'new: the new state');
      assert.ok(p.seen.opened.every((x) => x === 'old-1@k1' || x.endsWith('@k2')), 'new: nothing opened under the old key after the switch');
      assert.equal(after && after.text, 'late-1', 'new: its frames open under its own key');
    }
  }
});

// The session's other socket: one a redial kept (make before break), its own
// handshake state under the same session key, its frames opened by its own sealer.
function keptSocket(p, st) {
  const prev = { sid: p.ctx.sessionId, st, key: 'K' + st.kid, keysOnly: true,
    open: async (f) => {
      if (f.kid !== st.kid || f.ctr <= st.inLast) { p.seen.refused.push(f.text + '@other'); return null; }
      st.inLast = f.ctr;
      p.seen.opened.push(f.text + '@other');
      return { type: f.inner, text: f.text };
    } };
  p.ctx.mbbPrev = prev;
  return prev;
}

test('(e) a sealed frame on the session\'s other socket during the keep waits, and is opened only after the same-kid answer', async () => {
  const p = await joined();
  const st0 = p.ctx.sealState;
  const prev = keptSocket(p, { stream: 99, kid: st0.kid, inLast: 0 });
  p.ctx.agentOnline({ type: 'agent_online' });
  let done = false;
  const got = p.ctx.mbbOnMessage(prev, p.m.frame('other-1')).then(() => { done = true; });
  await p.settle();
  assert.equal(done, false, 'it waits for the answer');
  assert.deepEqual(p.seen.opened.filter((x) => x.endsWith('@other')), [], 'nothing tried under the old key before the answer');
  assert.deepEqual(p.seen.refused, []);
  await p.answer();
  await got;
  assert.equal(p.ctx.sealState, st0, 'the same process: kept');
  assert.deepEqual(p.seen.opened.filter((x) => x.endsWith('@other')), ['other-1@other'], 'opened after the answer, once');
});

test('(e) a sealed frame on a page socket other than the one kept waits too, and is never tried under the old key', async () => {
  const p = await joined();
  p.ctx.agentOnline({ type: 'agent_online' });
  // The page's own socket made again meanwhile (its old one lost).
  const sock2 = { readyState: 1, send() {}, sendAs() {} };
  p.ctx.ws = sock2;
  let done = false;
  const got = p.ctx.inbound(p.m.frame('second-1')).then((x) => { done = true; return x; });
  await p.settle();
  assert.equal(done, false, 'it waits for the answer');
  assert.deepEqual(p.seen.opened.filter((x) => x.startsWith('second')), [], 'not opened before the answer');
  assert.deepEqual(p.seen.refused, [], 'not tried under the old key either');
  await p.answer(); // on the new socket: not the kept one's, so the reset as before
  const out = await got;
  assert.equal(done, true, 'let go once the answer is in');
  assert.equal(out && out.text, undefined, 'sent before the answer, so the resume asks for it again');
});

test('(f) during the keep the process tag is waited for as before: an old-tag ack proves nothing, the same-kid answer ends the wait', async () => {
  const p = await joined();
  await p.type('ab');
  p.ackNow(p.ctx.sealState.stream);
  const st0 = p.ctx.sealState;
  p.ctx.agentOnline({ type: 'agent_online' });
  assert.equal(p.ctx.termProcWaiting(), true, 'which process is there is waited for from agent_online on');
  // The old process's ack, read after agent_online (its tag the one waited for).
  p.ackNow(st0.stream);
  assert.equal(p.ctx.termProcWaiting(), true, 'the same tag says nothing: still waiting');
  await p.type('cd');
  assert.equal(p.m.program, 'ab', 'held while waiting');
  await p.answer();
  await p.live();
  p.ackNow(st0.stream);
  assert.equal(p.ctx.termProcWaiting(), false, 'the same key ends the wait');
  assert.equal(p.ctx.sealState, st0, 'kept');
  assert.equal(p.seen.retry, 0, 'no renegotiation');
  assert.equal(p.m.program, 'abcd', 'every key once, in order');
  assert.equal(p.chars(), 0);
});

test('(f) during the keep an ack with another process\'s tag ends the wait as a new process: the old count is old, its unacked keys in the chip', async () => {
  const p = await joined();
  await p.type('ab');
  p.ackNow(p.ctx.sealState.stream);
  const st0 = p.ctx.sealState;
  p.net.lose = true;
  await p.type('cd');
  p.net.lose = false;
  p.inbound();
  p.m.fresh();
  p.ctx.agentOnline({ type: 'agent_online' });
  p.ctx.onTermAck(st0.stream, 0, p.m.epoch, 0, []); // the new process's tag
  assert.equal(p.ctx.termProcWaiting(), false, 'another tag: the wait is over');
  assert.equal(st0.termOld, true, 'the kept count is the old process\'s');
  await p.answer();
  p.offer();
  await p.settle();
  assert.equal(p.seen.retry, 1, 'the reset, as before');
  assert.equal(p.ctx.undeliveredChars(), 2, '"cd" in the chip');
  assert.equal(p.m.program, 'ab', 'none typed twice or ahead');
});

test('(d) an answer that never comes: the wait ends at its cap, into the reset as before; nothing waits forever', async () => {
  const p = await joined();
  await p.type('ab');
  p.ackNow(p.ctx.sealState.stream);
  const st0 = p.ctx.sealState;
  p.net.lose = true;
  await p.type('cd');
  p.net.lose = false;
  p.ctx.agentOnline({ type: 'agent_online' });
  const waiting = p.ctx.inbound(p.m.frame('held'));
  let done = false;
  waiting.then(() => { done = true; });
  await p.advance(Math.max(p.ctx.KEY_SETTLE_CAP_MS, 1) + 100);
  await p.settle();
  assert.equal(done, true, 'the frame waiting behind the answer is let go');
  assert.equal(p.ctx.sealState, null, 'as before: the handshake state dropped');
  assert.equal(p.ctx.cryptoKey, null);
  assert.equal(p.seen.retry, 1, 'as before: the direct channel renegotiated');
  assert.equal(p.ctx.termProcWaiting(), true, 'as before: the next answer or offer says which process it is');
  // The late answer under the same key: the same process, as before (its lost keys sent again by number).
  const st1 = await p.answer();
  assert.equal(p.ctx.sealState, st1);
  assert.equal(p.ctx.termProcWaiting(), false, 'the same key proves the same process');
  await p.live();
  await p.type('ef');
  p.ackNow(st0.stream); p.ackNow(st1.stream);
  assert.equal(p.m.program, 'abcdef', 'every key once, in order');
  assert.equal(p.chars(), 0);
  await p.advance(70000);
  assert.equal(p.m.program, 'abcdef');
});
