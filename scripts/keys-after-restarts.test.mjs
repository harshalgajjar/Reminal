// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Keys a socket lost, with a machine that came back as a process the page
// cannot prove is the same one, are never let go unsaid: every one the
// machine did not say it typed is in the chip ("N characters may not have
// been delivered", Send and Discard), and none is typed twice.
//
// The case this was found by: a machine that acks typed input answers the
// page's ack request on a new handshake at once, before anything is typed on
// it. That answer was matched only against counts that already had pieces,
// so it was dropped, and the handshake was not taken as acking. Keys typed
// next and lost with the socket were then judged the old way (anything that
// came back on the socket after a key was sent counted as its echo): the
// restart's own messages came back after them, so they counted as arrived,
// and the chip said nothing. fixtures/keys-after-restarts.json is that case
// recorded end to end (Playwright, this tree's machine and relay).
//
// The page's own functions run here (lifted from app.js), on a stand-in
// socket and a stand-in machine that types each numbered piece once.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const fixture = JSON.parse(readFileSync(new URL('./fixtures/keys-after-restarts.json', import.meta.url), 'utf8'));
const plain = (x) => JSON.parse(JSON.stringify(x));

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
// A one-line const of app.js (an arrow function or a number), as it is.
const line = (name) => { const m = app.match(new RegExp('\\n\\s*(const ' + name + ' = [^\\n]*;)')); assert.ok(m, name + ' is in app.js'); return m[1]; };
const num = (name) => { const m = app.match(new RegExp('\\b' + name + ' = (\\d+)')); assert.ok(m, name + ' is in app.js'); return Number(m[1]); };
// What the page does on agent_online to its key and handshake state, as
// app.js has it (from the machine key forgotten to the handshake started again).
const onlineSrc = (() => {
  const from = '// next handshake, and an ask still open is sent again after it.';
  const a = app.indexOf(from);
  assert.ok(a > 0, 'agent_online puts the key aside');
  const b = app.indexOf('// Only when the kex_init auth_ok already sent cannot serve.', a);
  assert.ok(b > a, 'then handshakes again');
  return app.slice(a + from.length, b);
})();

const FUNCS = ['u8ToBase64', 'base64ToU8', 'send', 'deliverInput', 'holdInput', 'dropHeldInput', 'keepHeldFor', 'flushHeldInput', 'reholdRetry',
  'undeliveredWaitsHere', 'queueBehindUndelivered',
  'termNumber', 'termRemember', 'termRekey', 'termResend', 'liveLost', 'liveSameProcess', 'liveOrphansFlush', 'undeliveredHere', 'typedLedger',
  'typedLedgerTake', 'typedLedgerChanged', 'undeliveredChars', 'termCapsSeen', 'termCapsForget', 'termRetag', 'termEpochOK', 'termSameProcess',
  'termAskAcks', 'termKeepPeer', 'termCountsFor', 'onTermAck', 'termSendWanted', 'termOnHandshake', 'termLinkWatch', 'termLinkSend', 'termLinkOk',
  'termLinkFail', 'termLinkRelease', 'termContinue', 'termResendOld', 'termLinkHold', 'termLinkFlush', 'termProcGone', 'termProcWaiting',
  'termProcWaitStart', 'termProcTag', 'termProcWaitEnd', 'termAckCheck', 'termMergedPieces', 'termMergedDrop', 'termCapUndelivered'];
const CONSTS = ['TERM_RESEND_MS', 'TERM_RESEND_MAX', 'LIVE_RESEND_MARGIN_MS', 'TERM_LINK_WAIT_MS', 'TERM_LINK_CAP_MS', 'TERM_LINK_DRAIN_MS',
  'TERM_UNACKED_MAX', 'TERM_PROC_WAIT_MS', 'TERM_ACK_STALE_MS', 'TERM_UNDELIVERED_GROUPS', 'INPUT_HOLD_MS', 'INPUT_HOLD_BYTES', 'REHOLD_TRIES',
  'KEY_SETTLE_CAP_MS'];

// A stand-in machine: its process tag, the tags it carries on from (a hot
// restart hands its counts over), its counts (stream -> last typed) and the
// streams linked to a count, and what its program was given.
class Machine {
  constructor() { this.n = 0; this.epoch = 'e0'; this.from = []; this.last = new Map(); this.root = new Map(); this.program = ''; this.nextStream = 0; this.restart(); }
  // A hot restart: a new tag, the old one carried (at most four), counts kept.
  restart() { const was = this.epoch; this.epoch = 'e' + (++this.n); if (this.n > 1) this.from = [was, ...this.from].slice(0, 4); }
  count(s) { return this.root.get(s) || s; }
  // One numbered piece on stream s: typed once (a copy at or under the
  // count's last is dropped), as the machine's place() does for relay copies.
  take(s, n, text) {
    if (!n) { this.program += text; return; }
    const c = this.count(s), last = this.last.get(c) || 0;
    if (n <= last) return;
    this.last.set(c, n);
    this.program += text;
  }
  ack(s) { return this.last.get(this.count(s)) || 0; }
}

// One page on session sid, with its own clock and timers.
function page(sid = 'AAAA1111') {
  const m = new Machine();
  let clock = 1_000_000;
  const timers = [];
  const net = { lose: false, frames: [] };
  const ctx = {
    console, TextEncoder, TextDecoder, Uint8Array, Promise, Math, JSON, btoa, atob, Set, Map, Array, Number, String, Object,
    Date: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f }; timers.push(t); return t; },
    clearTimeout: (t) => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); },
    document: { dispatchEvent() {}, getElementById() { return null; } },
    window: {}, WebSocket: { OPEN: 1 }, Event: class {},
    sessionId: sid, viewerId: 'v1', authed: true, cryptoKey: null, sealState: null, ws: null,
    live: true, agentLive: true, rtcTerm: null, rtcPc: null, termInAt: 0, typeDiag: null,
    heldInput: [], heldBytes: 0, heldSince: 0, heldOverflow: false, heldLateTimer: 0, reholdTries: 0, reholdTimer: 0,
    sendChain: Promise.resolve(), bytesSent: 0, termLive: false, termStream: 0, termN: 0,
    liveOrphans: [], termCaps: { sid: '', link: false, acks: false, epoch: '', from: [] }, termHs: { sid: '', kid: '' }, termLastSt: null, termLastSid: '',
    termProcWait: null, termProc: 1, termLastAckAt: 0, term: { cols: 80, rows: 24 },
    kexAttempts: new Set(), ownerAttempts: new Set(), kexExID: '', ownerCheckingSock: null, earlyResume: null,
    sealKept: null, winStreamsNeedRestart: false, keyAskReset() {}, retryWebRTC() {},
    notes: [],
    updateHeldChip() {}, heldWaitSettle() {}, busyWaitEnd() {}, viewerNote: (s) => ctx.notes.push(s), dbg() {}, noteKeySent() {},
    encrypt: async (_k, d) => 'sealed:' + (typeof d === 'string' ? btoa(d) : ctx.u8ToBase64(d)),
  };
  for (const c of CONSTS) ctx[c] = num(c);
  let glue = 'function inputLive() { return !!(live && agentLive && authed && cryptoKey && ws && ws.readyState === 1); }\n';
  for (const n of ['termCapable', 'termAcking', 'termRunResendable']) glue += line(n).replace(/^const /, 'var ') + '\n';
  for (const n of FUNCS) glue += need(n) + '\n';
  for (const n of ['sealKeepStart', 'sealKeptDrop', 'sealDrop', 'sealSettle', 'sealKeptResend']) glue += need(n) + '\n';
  glue += 'function agentOnline(msg) {\n' + onlineSrc + '\n}\n';
  // A swap's kept socket (make before break): none here.
  glue += 'var mbbPrev = null;\n';
  for (const n of ['mbbKeysGo', 'mbbTypeKey', 'mbbLinkAnswered']) glue += fnSrc(app, n) + '\n';
  vm.runInNewContext(glue, ctx);

  const text = (data) => { try { return new TextDecoder().decode(ctx.base64ToU8(data.slice(7))); } catch (_) { return '?'; } };
  // The relay socket: what the page puts on it reaches the machine, unless lost.
  const sock = () => ({
    readyState: 1,
    send: (s) => {
      const f = JSON.parse(s);
      net.frames.push(f);
      if (net.lose) return;
      const st = ctx.sealState;
      if (f.type === 'data') m.take(st.stream, f.seq || 0, text(f.data));
      // The machine answers an ack request at once, with how far the
      // stream's count is typed (0 for a new one).
      if (f.type === 'term_ack') p.later(() => { if (ctx.sealState === st) p.ackNow(st.stream); });
      // A link to the old count: granted (the machine carries that count),
      // its answer handled as onTermLinkAnswer does once it opens.
      if (f.type === 'term_link') p.later(() => {
        if (ctx.sealState !== st || !st.linkPending) return;
        m.root.set(st.stream, m.count(st.linkPending.prev.stream));
        ctx.termLinkOk(st);
      });
    },
    sendAs: (s, st) => {
      const f = JSON.parse(s);
      net.frames.push({ ...f, as: st.stream });
      if (net.lose) return;
      // Sealed under the old stream's key: it opens only in the process
      // that issued that stream's key (the same session key).
      if (f.type === 'data' && st.kid === m.kid) m.take(st.stream, f.seq || 0, text(f.data));
    },
  });
  const p = {
    ctx, m, net, pend: [],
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
    // A handshake: a new stream from the machine, under a new session key
    // (kid), the socket live; the page asks for acks (termOnHandshake), and
    // the machine answers at once with how far that stream's count is typed.
    // sameKey: the same machine process (its relay socket made again): its
    // session key is its own for its whole life, so the key is the same.
    async handshake({ sameKey = false } = {}) {
      const stream = ++m.nextStream;
      if (!sameKey || !m.kid) m.kid = 'k' + stream;
      ctx.ws = sock();
      // Installed as completeKex does (sealSettle): a socket of its own here,
      // so a state kept over agent_online is never this one's.
      ctx.sealSettle({ stream, numbers: true, inAt: 0, inLast: 0, agentAt: 0, kid: m.kid }, 'K' + stream);
      await p.settle();
      return stream;
    },
    // The machine's offer: what it takes, and its tag (and those it carries).
    offer() { ctx.termCapsSeen({ termLink: true, termAck: true, termEpoch: m.epoch, termFrom: m.from.slice() }); },
    ackNow(s) { ctx.onTermAck(s, m.ack(s), m.epoch, 0, m.from.slice()); },
    // Anything that comes back on the socket (output, a ping's answer, the
    // machine saying it restarts): noteInbound's mark.
    inbound() { if (ctx.sealState) ctx.sealState.inAt = clock; },
    async type(s) { for (const c of s) { ctx.deliverInput(c, 0); await p.settle(); clock += 120; } },
    // The machine restarted in place. The page cannot prove it is the same
    // process: its offer does not come within the wait (proven: false), or
    // it does (proven: true).
    async restart({ proven }) {
      p.inbound(); // the machine says it restarts, on the socket the keys went on
      m.restart();
      ctx.agentOnline({ type: 'agent_online' });
      net.lose = false;
      await p.handshake();
      if (proven) p.offer();
      else { await p.advance(ctx.TERM_PROC_WAIT_MS + 100); p.offer(); }
      await p.settle();
    },
    undelivered: () => plain(ctx.typedLedger().undelivered).map((x) => x.text).join(''),
    chars: () => ctx.undeliveredChars(),
    async sendChip() { const t = ctx.typedLedgerTake(); if (t) await p.type(t); },
  };
  return p;
}

// A page joined to a machine (handshake, offer), as a page opens.
async function joined() {
  const p = page();
  await p.handshake();
  p.offer();
  await p.settle();
  return p;
}

test('the recorded case: the first keys on a handshake, lost with a restart, are in the chip', async () => {
  const r = fixture;
  const p = await joined();
  for (let i = 0; i < r.restartsBefore; i++) await p.restart({ proven: true });
  // The page's first keys on this handshake, each piece as recorded: nothing
  // acked on it yet (the machine only answered the ack request, n = 0).
  const unhex = (h) => new TextDecoder().decode(Uint8Array.from(h.match(/../g).map((x) => parseInt(x, 16))));
  const typed = r.pieces.map((x) => unhex(x.hex));
  p.net.lose = true;
  for (const d of typed) await p.type([d]);
  p.inbound(); // something came back on the socket after them
  assert.deepEqual(plain(p.ctx.typedLedger().pieces).map((x) => x.n), r.pieces.map((x) => x.n), 'numbered as recorded');
  assert.ok(plain(p.ctx.typedLedger().pieces).every((x) => x.state === 'sending'), 'none confirmed: the machine acks, and acked none (recorded: all "' + r.pieces[0].state + '")');
  await p.restart({ proven: false });
  assert.equal(p.m.program, r.machineGot, 'the machine never got them (recorded: "' + r.machineGot + '")');
  assert.equal(p.undelivered(), typed.join(''), 'every lost piece is in the chip (recorded: "' + r.chipAfter + '")');
  assert.equal(p.chars(), typed.join('').length);
  await p.sendChip();
  assert.equal(p.m.program, typed.join(''), 'Send types them once');
});

for (const restarts of [0, 1, 2, 3]) {
  for (const firstKeys of [true, false]) {
    test(`keys lost with a restart after ${restarts} earlier restart(s), ${firstKeys ? 'the first keys on the handshake' : 'after keys that were acked'}: in the chip, sent once`, async () => {
      const p = await joined();
      let want = '';
      for (let i = 0; i < restarts; i++) {
        await p.type('a' + i); want += 'a' + i;
        p.ackNow(p.ctx.sealState.stream);
        await p.restart({ proven: true });
      }
      if (!firstKeys) { await p.type('ok'); want += 'ok'; p.ackNow(p.ctx.sealState.stream); p.inbound(); }
      p.net.lose = true;
      await p.type('zk1');
      p.inbound(); // something came back on the socket after them (not their echo)
      await p.restart({ proven: false });
      assert.equal(p.m.program, want, 'the lost keys never reached the machine');
      assert.equal(p.undelivered(), 'zk1', 'said in the chip');
      await p.sendChip();
      p.ackNow(p.ctx.sealState.stream);
      assert.equal(p.m.program, want + 'zk1', 'Send types them once');
      assert.equal(p.chars(), 0, 'nothing left in the chip');
      await p.advance(70000);
      assert.equal(p.m.program, want + 'zk1', 'and never again');
    });
  }
}

test('keys the machine typed and acked are never in the chip, and never typed twice', async () => {
  const p = await joined();
  await p.restart({ proven: true });
  await p.restart({ proven: true });
  await p.type('zk1');
  p.ackNow(p.ctx.sealState.stream);
  p.inbound();
  await p.restart({ proven: false });
  assert.equal(p.m.program, 'zk1');
  assert.equal(p.chars(), 0, 'acked: delivered, nothing to offer');
  await p.advance(70000);
  assert.equal(p.m.program, 'zk1');
});

test('keys typed and lost, the same process proven back (its offer in the wait): sent again, typed once', async () => {
  for (const reached of [false, true]) {
    const p = await joined();
    await p.restart({ proven: true });
    await p.restart({ proven: true });
    // reached: the machine typed them, only its ack was lost.
    if (!reached) p.net.lose = true;
    await p.type('zk1');
    p.net.lose = true;
    p.inbound();
    await p.restart({ proven: true });
    await p.advance(1000);
    p.ackNow(p.ctx.sealState.stream);
    assert.equal(p.m.program, 'zk1', (reached ? 'typed before' : 'sent again') + ': once');
    assert.equal(p.chars(), 0, 'nothing in the chip');
    await p.advance(70000);
    assert.equal(p.m.program, 'zk1');
  }
});

test('keys typed during the wait for the tag are held, then queued behind the lost ones offered (never ahead of them)', async () => {
  const p = await joined();
  await p.restart({ proven: true });
  p.net.lose = true;
  await p.type('zk1');
  p.inbound();
  p.ctx.agentOnline({ type: 'agent_online' });
  p.m.restart();
  p.net.lose = false;
  await p.handshake();
  await p.type('wq2'); // during the wait
  assert.equal(p.m.program, '', 'held while the page waits');
  await p.advance(p.ctx.TERM_PROC_WAIT_MS + 100);
  p.offer();
  await p.settle();
  p.ackNow(p.ctx.sealState.stream);
  // The lost ones wait for the person (Send or Discard): the keys typed
  // after them queue behind them, never typed ahead (held keys in order).
  // Send types them all, in the order typed, once.
  assert.equal(p.m.program, '', 'nothing typed ahead of the lost keys');
  assert.equal(p.undelivered(), 'zk1wq2', 'the lost ones are offered, the later keys behind them');
  const t = p.ctx.typedLedgerTake();
  assert.equal(t, 'zk1wq2', 'Send takes them all, in the order typed');
});

// The machine's own relay socket flaps (a reset, back in about 1.5 s): the
// same process, its counts in memory, its session key its own. Found in
// a live test (an agent socket reset): the page waited for the next WebRTC offer
// to say "the same process", none came within TERM_PROC_WAIT_MS (no direct
// channel), and every unacked key went to the chip, every later key queued
// behind it. Acks come at most every 50 ms, so the last keys before a reset
// are often typed but unacked: Send then typed them a second time.
// The handshake after agent_online opens under the same session key: that
// is the proof (a new process has a key of its own).
async function flap(p, typedMeanwhile = '') {
  p.ctx.agentOnline({ type: 'agent_online' });
  p.net.lose = false;
  if (typedMeanwhile) await p.type(typedMeanwhile);
  await p.handshake({ sameKey: true });
  await p.settle();
}

for (const late of ['none', 'offer']) {
  test(`the machine's socket flaps and the same process is back (${late === 'none' ? 'no offer comes' : 'its offer late'}): no chip, every key typed once, in order`, async () => {
    const p = await joined();
    await p.type('abc');
    p.ackNow(p.ctx.sealState.stream);
    p.inbound();
    // The 50 ms before the reset: typed there, their ack not due yet.
    await p.type('de');
    p.inbound(); // their echo
    // Then the reset: these never reach the machine.
    p.net.lose = true;
    await p.type('fg');
    await flap(p, 'hi');
    assert.equal(p.chars(), 0, 'no chip');
    assert.equal(p.ctx.termProcWaiting(), false, 'the same key proves the same process: no wait for an offer');
    await p.type('jk');
    p.ackNow(p.ctx.sealState.stream);
    assert.equal(p.m.program, 'abcdefghijk', 'every key once, in order, none held');
    await p.advance(p.ctx.TERM_PROC_WAIT_MS + 100);
    if (late === 'offer') { p.offer(); await p.settle(); }
    assert.equal(p.chars(), 0, 'no chip later either');
    assert.equal(p.ctx.typedLedgerTake(), '', 'nothing for Send to type');
    await p.advance(70000);
    assert.equal(p.m.program, 'abcdefghijk', 'and never again');
  });
}

test('the doubled "o": a key echoed but not acked before the reset is not typed again (Send included)', async () => {
  const p = await joined();
  await p.type('g');
  p.ackNow(p.ctx.sealState.stream);
  p.inbound();
  await p.type('o'); // typed 71 ms before the reset, echoed at +8 ms, its ack not due yet
  p.inbound();
  p.net.lose = true;
  await flap(p);
  await p.advance(p.ctx.TERM_PROC_WAIT_MS + 100); // no offer (no direct channel)
  if (p.chars()) await p.sendChip(); // the person taps Send if asked
  p.ackNow(p.ctx.sealState.stream);
  assert.equal(p.m.program, 'go', 'the "o" typed once');
  await p.advance(70000);
  assert.equal(p.m.program, 'go');
});

test('control: a real restart (a new process, a new tag it does not carry) still sets unacked keys aside for Send or Discard', async () => {
  const p = await joined();
  await p.type('ab');
  p.ackNow(p.ctx.sealState.stream);
  p.inbound();
  p.net.lose = true;
  await p.type('cd');
  p.inbound();
  // A new process: its tag new, nothing carried, its counts empty, its key its own.
  p.m.restart(); p.m.from = []; p.m.last = new Map(); p.m.root = new Map();
  p.ctx.agentOnline({ type: 'agent_online' });
  p.net.lose = false;
  await p.handshake();
  assert.equal(p.ctx.termProcWaiting(), true, 'another key proves nothing: still waiting for the tag');
  p.offer();
  await p.settle();
  assert.equal(p.undelivered(), 'cd', 'the unacked keys are in the chip');
  await p.type('ef');
  assert.equal(p.m.program, 'ab', 'nothing typed ahead of them');
  await p.sendChip();
  assert.equal(p.m.program, 'abcdef', 'Send types them once, in order');
});
