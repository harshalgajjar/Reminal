// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// "On a slow connection my keys are typed twice." A socket that is only slow
// is given up as dead (socketDead: no echo, then no answer to the probe, past
// probeDeadline). Keys the machine had already typed on it lose their acks
// with it. On the new socket the page links its new stream to the old count
// (term_link), and waits TERM_LINK_WAIT_MS for the answer to its ack request.
// On a slow link that answer is late: the page gives up (termLinkFail), goes
// on with the old count's numbering on the new stream (termContinue), and
// puts the old count's unacked keys in the chip ("may not have been
// delivered", Send and Discard). The machine HAD linked the stream: every ack
// that comes on the new stream says how far the old count is typed, and
// covers those keys. But the page matches the new stream's acks only to the
// new handshake (termCountsFor): the old count never takes it, and the late
// ok is dropped (onTermLinkAnswer: no link pending). So the chip keeps keys
// the machine typed, and Send types them a second time.
//
// The page's own functions run here (lifted from app.js), as in
// keys-after-restarts.test.mjs, on a stand-in socket whose answers come late
// (a slow link) and a stand-in machine that types each numbered piece once and
// links a stream to an old count as termchannel.go does.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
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
const line = (name) => { const m = app.match(new RegExp('\\n\\s*(const ' + name + ' = [^\\n]*;)')); assert.ok(m, name + ' is in app.js'); return m[1]; };
const num = (name) => { const m = app.match(new RegExp('\\b' + name + ' = (\\d+)')); assert.ok(m, name + ' is in app.js'); return Number(m[1]); };

const FUNCS = ['u8ToBase64', 'base64ToU8', 'send', 'deliverInput', 'holdInput', 'dropHeldInput', 'keepHeldFor', 'flushHeldInput', 'reholdRetry',
  'termNumber', 'termRemember', 'termRekey', 'termResend', 'liveLost', 'liveSameProcess', 'liveOrphansFlush', 'undeliveredHere', 'typedLedger',
  'typedLedgerTake', 'typedLedgerChanged', 'undeliveredChars', 'termCapsSeen', 'termCapsForget', 'termRetag', 'termEpochOK', 'termSameProcess',
  'termAskAcks', 'termKeepPeer', 'termCountsFor', 'onTermAck', 'termSendWanted', 'termOnHandshake', 'termLinkWatch', 'termLinkSend', 'termLinkOk',
  'termLinkFail', 'termLinkRelease', 'termContinue', 'termResendOld', 'termLinkHold', 'termLinkFlush', 'termProcGone', 'termProcWaiting',
  'termProcWaitStart', 'termProcTag', 'termProcWaitEnd', 'termAckCheck', 'termMergedPieces', 'termMergedDrop', 'termCapUndelivered',
  'onTermLinkAnswer'];
const CONSTS = ['TERM_RESEND_MS', 'TERM_RESEND_MAX', 'LIVE_RESEND_MARGIN_MS', 'TERM_LINK_WAIT_MS', 'TERM_LINK_CAP_MS', 'TERM_LINK_DRAIN_MS',
  'TERM_UNACKED_MAX', 'TERM_PROC_WAIT_MS', 'TERM_ACK_STALE_MS', 'TERM_UNDELIVERED_GROUPS', 'INPUT_HOLD_MS', 'INPUT_HOLD_BYTES', 'REHOLD_TRIES'];

// A stand-in machine (one process): counts by stream, links as linkTermInput
// does (a stream that typed nothing of its own goes on with an old count), and
// what its program was given.
class Machine {
  constructor() { this.epoch = 'e1'; this.last = new Map(); this.root = new Map(); this.typedOn = new Set(); this.program = ''; this.nextStream = 0; }
  count(s) { return this.root.get(s) || s; }
  take(s, n, text) {
    if (!n) { this.program += text; return; }
    const c = this.count(s), last = this.last.get(c) || 0;
    if (n <= last) return;
    this.last.set(c, n); this.typedOn.add(s);
    this.program += text;
  }
  link(s, from) { if (this.typedOn.has(s) || this.root.has(s)) return false; this.root.set(s, this.count(from)); return true; }
  ack(s) { return this.last.get(this.count(s)) || 0; }
}

function page() {
  const m = new Machine();
  let clock = 1_000_000;
  const timers = [];
  const ctx = {
    console, TextEncoder, TextDecoder, Uint8Array, Promise, Math, JSON, btoa, atob, Set, Map, Array, Number, String, Object,
    Date: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f }; timers.push(t); return t; },
    clearTimeout: (t) => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); },
    document: { dispatchEvent() {}, getElementById() { return null; } },
    window: {}, WebSocket: { OPEN: 1 }, Event: class {},
    sessionId: 'AAAA1111', viewerId: 'v1', authed: true, cryptoKey: null, sealState: null, ws: null,
    live: true, agentLive: true, rtcTerm: null, rtcPc: null, termInAt: 0, typeDiag: null,
    heldInput: [], heldBytes: 0, heldSince: 0, heldOverflow: false, heldLateTimer: 0, reholdTries: 0, reholdTimer: 0,
    sendChain: Promise.resolve(), bytesSent: 0, termLive: false, termStream: 0, termN: 0,
    liveOrphans: [], termCaps: { sid: '', link: false, acks: false, epoch: '', from: [] }, termHs: { sid: '', kid: '' }, termLastSt: null, termLastSid: '',
    termProcWait: null, termProc: 1, termLastAckAt: 0, term: { cols: 80, rows: 24 },
    notes: [],
    heldWake: '', wakeFrameFor: '', wakeSeen: null, wakeAwaitPrompt: false, sleepWaitsAgent: () => false,
    updateHeldChip() {}, heldWaitSettle() {}, busyWaitEnd() {}, viewerNote: (s) => ctx.notes.push(s), dbg() {}, noteKeySent() {},
    viewOnly: () => false,
    encrypt: async (_k, d) => 'sealed:' + (typeof d === 'string' ? btoa(d) : ctx.u8ToBase64(d)),
    decrypt: async (_k, d) => ctx.base64ToU8(String(d).slice(7)),
  };
  for (const c of CONSTS) ctx[c] = num(c);
  let glue = 'function inputLive() { return !!(live && agentLive && authed && cryptoKey && ws && ws.readyState === 1); }\n';
  for (const n of ['termCapable', 'termAcking', 'termRunResendable']) glue += line(n).replace(/^const /, 'var ') + '\n';
  for (const n of FUNCS) glue += need(n) + '\n';
  // Helpers some builds of the page have and others do not (the queue behind
  // keys that wait for Send or Discard): lifted when there.
  for (const n of ['undeliveredWaitsHere', 'queueBehindUndelivered', 'heldIsText']) glue += fnSrc(app, n) + '\n';
  // A swap's kept socket (make before break): none here.
  glue += 'var mbbPrev = null;\n';
  for (const n of ['mbbKeysGo', 'mbbTypeKey', 'mbbLinkAnswered']) glue += fnSrc(app, n) + '\n';
  vm.runInNewContext(glue, ctx);

  const text = (data) => { try { return new TextDecoder().decode(ctx.base64ToU8(data.slice(7))); } catch (_) { return '?'; } };
  const sealed = (o) => ({ data: 'sealed:' + btoa(JSON.stringify(o)) });
  // The relay socket of one handshake. What the page puts on it reaches the
  // machine at once (in order); what the machine answers comes back after
  // p.delay ms (0: at once). net.dead: the page has given this socket up, and
  // nothing on it comes back any more (an ack on it is lost).
  const sock = (st) => {
    const s = {
      readyState: 1, dead: false,
      send: (raw) => {
        const f = JSON.parse(raw);
        if (f.type === 'data') m.take(st.stream, f.seq || 0, text(f.data));
        if (f.type === 'term_ack') p.answer(s, () => { if (ctx.sealState === st) p.ackNow(st.stream); });
        if (f.type === 'term_link') {
          const from = JSON.parse(text(f.data)).from;
          const ok = m.link(st.stream, from);
          p.answer(s, () => ctx.onTermLinkAnswer(sealed({ stream: st.stream, from, ok, e: m.epoch })));
        }
      },
      sendAs: (raw, old) => { const f = JSON.parse(raw); if (f.type === 'data' && old.kid === m.kid) m.take(old.stream, f.seq || 0, text(f.data)); },
    };
    return s;
  };
  const p = {
    ctx, m, delay: 0,
    answer(s, f) { const t = { at: clock + p.delay, f: () => { if (!s.dead) f(); } }; timers.push(t); },
    async settle() { for (let i = 0; i < 8; i++) { await ctx.sendChain; await new Promise((r) => setImmediate(r)); } },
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
    async handshake() {
      const stream = ++m.nextStream;
      m.kid = 'k' + stream; // each handshake its own session key
      ctx.sealState = { stream, numbers: true, inAt: 0, inLast: 0, agentAt: 0, kid: m.kid };
      ctx.ws = sock(ctx.sealState);
      ctx.cryptoKey = 'K' + stream;
      ctx.termOnHandshake(ctx.sealState);
      await p.settle();
      ctx.flushHeldInput(); // live: what was held goes (as the page does once the handshake is done)
      await p.settle();
      return stream;
    },
    offer() { ctx.termCapsSeen({ termLink: true, termAck: true, termEpoch: m.epoch, termFrom: [] }); },
    ackNow(s) { ctx.onTermAck(s, m.ack(s), m.epoch, 0, []); },
    async type(s) { for (const c of s) { ctx.deliverInput(c, 0); await p.settle(); clock += 120; } },
    // socketDead: the page gives the socket up (only slow, not gone: what was
    // put on it reached the machine; what comes back on it is lost).
    giveUp() { ctx.ws.dead = true; ctx.liveLost(ctx.sealState); ctx.ws = null; },
    chip: () => plain(ctx.typedLedger().undelivered).map((x) => x.text).join(''),
    async pressSend() { const t = ctx.typedLedgerTake(); if (t) await p.type(t); await p.advance(p.delay + 10); },
  };
  return p;
}

// A page joined to the machine (handshake, offer), 'ab' typed and acked, then
// 'xyz' typed: the machine types them, but the socket is given up before
// their ack comes back. A new handshake; its answers come after `late` ms.
async function slowLinkCase(late) {
  const p = page();
  await p.handshake();
  p.offer();
  await p.type('ab');
  p.ackNow(p.ctx.sealState.stream);
  p.delay = late;
  await p.type('xyz');
  assert.equal(p.m.program, 'abxyz', 'the machine typed xyz on the slow socket');
  p.giveUp();
  await p.handshake();
  await p.type('Q'); // typed while the link is unanswered: held, then sent once it ends
  await p.advance(late + p.ctx.TERM_LINK_CAP_MS + p.ctx.TERM_LINK_DRAIN_MS + 1000);
  p.ackNow(p.ctx.sealState.stream); // the machine's next ack on the new stream (its count: the old one's, linked)
  await p.settle();
  return p;
}

test('control: the link answered in time (fast link): nothing in the chip, every key typed once', async () => {
  const p = await slowLinkCase(200);
  assert.equal(p.m.program, 'abxyzQ');
  assert.equal(p.chip(), '', 'nothing said undelivered');
  await p.pressSend();
  assert.equal(p.m.program, 'abxyzQ', 'once');
});

test('slow link: the answer to the new handshake comes after TERM_LINK_WAIT_MS: keys the machine typed are never in the chip, and never typed twice', async () => {
  const p = await slowLinkCase(num('TERM_LINK_WAIT_MS') + 1500);
  assert.equal(p.m.program, 'abxyzQ', 'every key reached the machine once, in order');
  // The machine linked the new stream to the old count and says on it that
  // the count is typed past xyz: the chip must not offer them again.
  const chip = p.chip();
  await p.pressSend(); // as a person reading the chip would
  assert.equal(p.m.program, 'abxyzQ', 'Send never types a key the machine already typed (the chip held ' + JSON.stringify(chip) + ')');
  assert.equal(chip, '', 'keys the machine typed (and acked on the linked stream) are not "may not have been delivered"');
});

test('control: keys that truly never reached the machine are in the chip, and Send types them once', async () => {
  const p = page();
  await p.handshake();
  p.offer();
  await p.type('ab');
  p.ackNow(p.ctx.sealState.stream);
  p.delay = num('TERM_LINK_WAIT_MS') + 1500;
  const s1 = p.ctx.ws;
  s1.send = () => {}; // the slow socket swallows xyz: never reaches the machine
  await p.type('xyz');
  p.giveUp();
  await p.handshake();
  await p.advance(p.delay + p.ctx.TERM_LINK_CAP_MS + p.ctx.TERM_LINK_DRAIN_MS + 1000);
  p.ackNow(p.ctx.sealState.stream);
  await p.settle();
  assert.equal(p.m.program, 'ab');
  assert.equal(p.chip(), 'xyz', 'said in the chip');
  await p.pressSend();
  assert.equal(p.m.program, 'abxyz', 'Send types them once');
});
