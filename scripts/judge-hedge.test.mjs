// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The no-echo judge hedges; it never closes a working link.
//
// On a released viewer (a phone's link: 412 Android, 4x CPU, a busy session, netem
// and stalls) every drop was the page's own judge (silenceStep, 'no echo'):
// it gave up links that were already back, or that the direct channel was
// carrying, and said "may not have reached" of keys whose echoes all came
// back. Now (the owner's rules):
//   - once a key's silence is past hedgeAfter (a second, or three of the
//     link's usual round trips, at most three seconds) a new socket is
//     dialled alongside and the old one kept (make before break). The old
//     answering first stays the page's and the new one is dropped
//     (mbbRevert); the new live first, the old is let go. Keys go on the old
//     one meanwhile and again on the new stream at its link: typed once, in
//     order. At most one hedge in flight, none within HEDGE_BACKOFF_MS, and
//     a PIN-keyed page at most HEDGE_PIN_MAX in HEDGE_PIN_WINDOW_MS;
//   - inbound on the direct channel ends a key's silence, and no hedge goes
//     while it carries: relay silence then is by design;
//   - nothing is said lost of numbered keys (they go again at the link, or
//     show in the chip as undelivered).
//
// The page's own functions run here (lifted from app.js) against stand-in
// sockets and a stand-in machine, on a clock of the test's own.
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
const optNum = (name, dflt) => { const m = app.match(new RegExp('\\b' + name + ' = (\\d+)')); return m ? Number(m[1]) : dflt; };
// The link's judgement and the hedge's numbers, as the page has them.
const LINK_CONSTS = [...app.matchAll(/\n\s*(const (?:LINK_|RELAY_SILENT_MAX|HEDGE_|IDLE_BEAT_)[^\n]*;)/g)].map((m) => m[1].replace(/^const /, 'var ')).join('\n');

// The connection's life and the keys' way out.
const PAGE = ['u8ToBase64', 'base64ToU8', 'socketDead', 'openSocket', 'wireSocket', 'startSessionFlow', 'linkOffline',
  'inputLive', 'send', 'deliverInput', 'holdInput', 'dropHeldInput', 'keepHeldFor', 'flushHeldInput', 'reholdRetry',
  'mbbKeep', 'mbbDrop', 'mbbOnMessage',
  // A key's silence, the probe, and the link's judgement.
  'noteKeySent', 'noteInbound', 'silenceStep', 'probeSocket', 'probeDeadline', 'linkNote', 'linkP99', 'linkStable', 'linkDeadAfter',
  'directCarries'];
// The numbering, its acks and the link (stage 2).
const TERM = ['termNumber', 'termRemember', 'termRekey', 'termResend', 'liveLost', 'liveSameProcess', 'liveOrphansFlush', 'undeliveredHere', 'typedLedger',
  'typedLedgerTake', 'typedLedgerChanged', 'undeliveredChars', 'termCapsSeen', 'termCapsForget', 'termRetag', 'termEpochOK', 'termSameProcess',
  'termAskAcks', 'termKeepPeer', 'termCountsFor', 'onTermAck', 'termSendWanted', 'termOnHandshake', 'termLinkWatch', 'termLinkSend', 'termLinkOk',
  'termLinkFail', 'termLinkRelease', 'termContinue', 'termResendOld', 'termLinkHold', 'termLinkFlush', 'termProcGone', 'termProcWaiting',
  'termProcWaitStart', 'termProcTag', 'termProcWaitEnd', 'termAckCheck', 'termMergedPieces', 'termMergedDrop', 'termCapUndelivered',
  'onTermLinkAnswer'];
// Helpers some builds of the page have and others do not: lifted when there.
const OPTIONAL = ['undeliveredWaitsHere', 'queueBehindUndelivered', 'heldIsText', 'mbbKeysGo', 'mbbTypeKey', 'mbbLive', 'mbbLinkAnswered',
  'linkRttP90', 'hedgeAfter', 'hedgeAllowed', 'socketHedge', 'idleBeat', 'beatDeadline', 'mbbCanRevert', 'mbbRevert', 'noteDirectInbound', 'silenceOver', 'relayPing', 'termAckQuick'];
const CONSTS = ['TERM_RESEND_MS', 'TERM_RESEND_MAX', 'LIVE_RESEND_MARGIN_MS', 'TERM_LINK_WAIT_MS', 'TERM_LINK_CAP_MS', 'TERM_LINK_DRAIN_MS',
  'TERM_UNACKED_MAX', 'TERM_PROC_WAIT_MS', 'TERM_ACK_STALE_MS', 'TERM_UNDELIVERED_GROUPS', 'INPUT_HOLD_MS', 'INPUT_HOLD_BYTES', 'REHOLD_TRIES',
  'MBB_KEEP_MS'];
const HEDGE_BACKOFF_MS = optNum('HEDGE_BACKOFF_MS', 10000);

// A stand-in machine (one process) with termOrder's rules (swap-keys-flow.test.mjs):
// a number at or under the last typed is dropped; past a gap, held until it fills.
class Machine {
  constructor(now) { this.now = now; this.epoch = 'e1'; this.last = new Map(); this.root = new Map(); this.typedOn = new Set(); this.held = new Map(); this.program = ''; this.typed = []; this.at = []; this.nextStream = 0; }
  count(s) { return this.root.get(s) || s; }
  take(s, n, text) {
    if (!n) { this.program += text; return; }
    const c = this.count(s), known = this.last.has(c), last = this.last.get(c) || 0;
    if (n <= last) return;
    if (known && n > last + 1) { if (!this.held.has(c)) this.held.set(c, new Map()); this.held.get(c).set(n, text); return; }
    this.type(c, n, text); this.typedOn.add(s);
    const h = this.held.get(c);
    while (h && h.has(this.last.get(c) + 1)) { const k = this.last.get(c) + 1; const t = h.get(k); h.delete(k); this.type(c, k, t); }
  }
  type(c, n, text) { this.last.set(c, n); this.program += text; this.typed.push(c + ':' + n); this.at.push([text, this.now()]); }
  link(s, from) { if (this.typedOn.has(s) || this.root.has(s) || this.last.has(s)) return false; this.root.set(s, this.count(from)); return true; }
  ack(s) { return this.last.get(this.count(s)) || 0; }
}

function page() {
  let clock = 1_000_000, tid = 0;
  const m = new Machine(() => clock);
  const timers = [];
  const socks = [];
  const drawn = [];
  const noop = () => {};
  let outSeq = 10;
  const ctx = {
    console, TextEncoder, TextDecoder, Uint8Array, Promise, Math, JSON, btoa, atob, Set, Map, Array, Number, String, Object, WeakSet,
    Date: { now: () => clock },
    performance: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f, id: ++tid }; timers.push(t); return t.id; },
    clearTimeout: (id) => { const i = timers.findIndex((t) => t.id === id || t === id); if (i >= 0) timers.splice(i, 1); },
    document: { dispatchEvent() {}, getElementById() { return null; }, visibilityState: 'visible', hidden: false }, Event: class {},
    window: { __demoMode: false }, DEBUG: false, ownsTerminal: true, viewerId: 'v1', term: { cols: 80, rows: 24 },
    navigator: {},
    // The connection (made by openSocket below).
    ws: null, authed: false, agentLive: false, cryptoKey: null, sealState: null, keyComing: null, sealKept: null, typeDiag: null,
    earlyResume: null, droppedBeforeKey: null, keyExID: '', kexAttempts: new Set(), kexExID: '', kexInFlight: false,
    ownerAttempts: new Set(), ownerTimer: 0, keyByPin: false, connMachineKey: '', iOwnThisMachine: false, rtcRetryAt: 0, pakeBusyTries: 0,
    sessionId: 'AAAA1111', switchingTo: '', manualClose: false, fatal: false, helloShown: true, fatalWords: '', helloNoteEl: null,
    reconnectMessagePending: false, winStreamsNeedRestart: false, backoffMs: 1000, reconnectTimer: null, dialTimer: null,
    DIAL_TIMEOUT_MS: 1e9, lastDialMs: 0, observedRTT: 0, lastPingAt: 0, staleScreen: false,
    probe: null, echoWatch: 0, unechoed: 0, silence: null, wsRtt: 0, linkRtts: [], linkStalls: [], linkType: '',
    notShownTimer: 0, chipRefreshThrottled: noop, lastInAt: 0, hedgeTimes: [], hedgeSince: 0, nextDialWhy: '', setBtnDisconnect: noop,
    lastSeq: 10, termSeq: 0, wsDataStarted: 0, awaitingSnapshotUntil: 0, snapAsm: null, snapLive: null, snapPartsOff: false,
    resumeHold: null, mbbPrev: null,
    // Keys.
    heldInput: [], heldBytes: 0, heldSince: 0, heldOverflow: false, heldLateTimer: 0, reholdTries: 0, reholdTimer: 0,
    heldWake: '', wakeFrameFor: '', wakeSeen: null, wakeGated: [], wakeAwaitPrompt: false,
    sleepWake: null, sleepWakeAsked: '', sleepAskedFor: '',
    sendChain: Promise.resolve(), bytesSent: 0, termLive: false, termStream: 0, termN: 0,
    liveOrphans: [], termCaps: { sid: '', link: false, acks: false, epoch: '', from: [] }, termHs: { sid: '', kid: '' }, termLastSt: null, termLastSid: '',
    termProcWait: null, termProc: 1, termLastAckAt: 0, rtcTerm: null, rtcPc: null, termInAt: 0, handshakeSock: null, iOwnThisMachine: false,
    notes: [],
    sleepWaitsAgent: () => false, updateHeldChip: noop, heldWaitSettle: noop, busyWaitEnd: noop, busyWait: null, viewerNote: (s) => ctx.notes.push(s), dbg: noop, diag: noop,
    viewOnly: () => false,
    encrypt: async (_k, d) => 'sealed:' + (typeof d === 'string' ? btoa(d) : ctx.u8ToBase64(d)),
    decrypt: async (_k, d) => ctx.base64ToU8(String(d).slice(7)),
    // The rest of the page, stood in.
    cancelReconnect() { ctx.reconnectTimer = null; }, cancelDial: noop, scheduleReconnect() { ctx.openSocket(); },
    orgAwaySyncWatch: noop, keyAskReset: noop, holdOwnWarning: noop, isOwnedMachine: () => Promise.resolve(false),
    teardownWebRTC: noop, setStatus: noop, showOverlay: noop, hideOverlay: noop, setBtnBusy: noop, setBtnConnect: noop,
    connectBtn: { classList: { add: noop } }, moveOwnCheckOn: noop, relayURL: () => 'wss://relay', resumeHoldEnd: noop,
    startHandshake: async () => {}, forgetCachedScreen: noop, resetPredictionsHard: noop,
    orgHoldRelease: noop, hideSleepWakeScreen: noop, settleUploadWaiters: noop, orgSetupOnHost: null, ownNoteKind: '', ownNoteUnread: false,
    holdOwnWarningUntil: noop, paintMachineNotice: noop, upgradeState: null, sendResume: noop, publishSize: noop, agentBehind: () => true,
    restartWinStreams: noop, pendingRestore: false, sendWin: noop, refreshOpenApps: noop, ensureWebRTC: noop, SoftKeyboard: { restoreTerminal: noop },
    sealable: () => true, wakeHolding: () => false,
    // Output: what is drawn, in order, and how far.
    drawEntry: (seq, bytes) => { drawn.push(new TextDecoder().decode(bytes)); ctx.lastSeq = seq; },
    // The live socket's output (handleMessage): drawn the same way.
    handleMessage: async (msg) => {
      if (msg.type === 'sealed' && msg.inner === 'data' && msg.seq > ctx.lastSeq) ctx.drawEntry(msg.seq, ctx.base64ToU8(msg.payload.slice(7)));
    },
  };
  for (const c of CONSTS) ctx[c] = num(c);
  const tag = (text, st) => { const f = JSON.parse(text); if (st && f.type !== 'auth' && f.type !== 'ping') f.stream = st.stream; return JSON.stringify(f); };
  ctx.sessionSend = (raw, text) => raw(tag(text, ctx.sealState));
  ctx.sessionSealer = { send: (raw, text, st) => raw(tag(text, st || ctx.sealState)) };
  ctx.makeSealer = (getState) => ({ open: async (f) => (f && f.inner ? { type: f.inner, data: f.payload, seq: f.seq } : null), send: (raw, text, st) => raw(tag(text, st || getState())) });

  const text = (data) => { try { return new TextDecoder().decode(ctx.base64ToU8(String(data).slice(7))); } catch (_) { return '?'; } };
  const sealed = (o) => ({ data: 'sealed:' + btoa(JSON.stringify(o)) });
  const answer = (f) => { timers.push({ at: clock + p.delay, id: ++tid, f: () => { if (ctx.ws && ctx.ws.readyState === 1 && ctx.authed) f(); } }); };
  // Something the machine (or the relay, for a ping) sends back on socket s,
  // after s's round trip: through whatever handler s has then (the live
  // socket's, or the kept socket's). A dead socket brings nothing.
  // The phone's link stalls until p.stallUntil: nothing crosses it either
  // way (queued, then delivered in order once it is back).
  const after = (ms) => Math.max(clock + ms, p.stallUntil);
  const back = (s, frame) => {
    timers.push({ at: after(s.rtt != null ? s.rtt : p.delay), id: ++tid, f: () => {
      if (s.lose === true || s.closed || !s.onmessage) return;
      p.lastIn = clock;
      s.onmessage({ data: JSON.stringify(frame) });
    } });
  };
  const reach = (s, raw) => {
    if (clock < p.stallUntil) { timers.push({ at: p.stallUntil, id: ++tid, f: () => { if (!s.closed) reach(s, raw); } }); return; }
    const f = JSON.parse(raw);
    if (s.lose && (s.lose === true || s.lose(f))) return;
    if (f.type === 'ping') { back(s, { type: 'pong' }); return; }
    if (f.type === 'data') {
      const before = m.program.length;
      m.take(f.stream, f.seq || 0, text(f.data));
      // What it typed comes back as output, on the socket the key came on;
      // none on the relay while the direct channel carries the output (the
      // machine sends the relay nothing then: runSender).
      const out = m.program.slice(before);
      if (out && (!p.rtcCarries || clock < p.rtcStallUntil)) back(s, { type: 'sealed', inner: 'data', seq: ++outSeq, payload: 'sealed:' + btoa(out) });
    }
    if (f.type === 'term_ack') answer(() => ctx.onTermAck(f.stream, m.ack(f.stream), m.epoch, 0, []));
    if (f.type === 'term_link') {
      const from = JSON.parse(text(f.data)).from;
      const ok = m.link(f.stream, from);
      answer(() => ctx.onTermLinkAnswer(sealed({ stream: f.stream, from, ok, e: m.epoch })));
    }
  };
  function WebSocketStandIn() {
    const s = { name: 'sock' + (socks.length + 1), at: clock, readyState: 0, sent: [], closed: false, lose: null, rtt: p.rtt, queue: [],
      send(raw) { s.sent.push(JSON.parse(raw)); reach(s, raw); },
      close() { if (s.closed) return; s.closed = true; s.readyState = 3; } };
    socks.push(s);
    // A dial answered: the socket opens and its handshake completes after a
    // round trip (p.autoHandshake), as a live relay and machine would.
    // On a stalled link, only a round trip after it is back.
    if (p.autoHandshake) timers.push({ at: Math.max(clock + (p.dialMs || p.delay), p.stallUntil + p.delay + 50), id: ++tid, f: () => { if (ctx.ws === s && !s.closed) p.handshake(); } });
    return s;
  }
  // The direct channel (WebRTC term channel), when p.useRtc: the machine
  // types what comes on it (by number, once) and echoes on it.
  const rtcTerm = { readyState: 'open', send(raw) {
    const o = JSON.parse(raw);
    const go = () => {
      const before = m.program.length;
      m.take(o.s, o.n, text(o.data));
      const out = m.program.slice(before);
      if (out) timers.push({ at: Math.max(after(p.delay), p.rtcStallUntil), id: ++tid, f: () => { p.rtcIn(out); } });
    };
    // The direct channel stalls with the link (p.stallUntil) or alone (p.rtcStallUntil).
    const until = Math.max(p.stallUntil, p.rtcStallUntil);
    if (clock < until) timers.push({ at: until, id: ++tid, f: go }); else go();
  } };
  WebSocketStandIn.OPEN = 1; WebSocketStandIn.CONNECTING = 0; WebSocketStandIn.CLOSED = 3;
  ctx.WebSocket = WebSocketStandIn;

  let glue = 'var termCapable, termAcking, termRunResendable;\n' + LINK_CONSTS + '\n';
  for (const n of ['termCapable', 'termAcking', 'termRunResendable']) glue += line(n).replace(/^const /, '') + '\n';
  for (const n of PAGE) glue += need(n) + '\n';
  for (const n of TERM) glue += need(n) + '\n';
  for (const n of OPTIONAL) glue += fnSrc(app, n) + '\n';
  vm.createContext(ctx);
  vm.runInContext(glue, ctx);

  const settle = async () => { for (let i = 0; i < 12; i++) { await ctx.sendChain; await new Promise((r) => setImmediate(r)); } };
  const p = {
    ctx, m, socks, drawn, delay: 300, rtt: null, autoHandshake: false, dialMs: 0, lastIn: 0, settle, now: () => clock,
    stallUntil: 0, rtcStallUntil: 0, rtcCarries: false,
    // Something on the direct channel: as the page's term channel handler.
    rtcIn(out) {
      ctx.termInAt = clock;
      if (typeof ctx.noteDirectInbound === 'function') ctx.noteDirectInbound();
      drawn.push(out);
    },
    useRtc() { ctx.rtcTerm = rtcTerm; ctx.rtcPc = { connectionState: 'connected' }; p.rtcCarries = true; ctx.termInAt = clock; },
    // A busy session (a spinner): output on the page's socket every 100 ms.
    spin() {
      const s = ctx.ws;
      if (s && s.readyState === 1 && !p.rtcCarries) back(s, { type: 'sealed', inner: 'data', seq: ++outSeq, payload: 'sealed:' + btoa('.') });
      timers.push({ at: clock + 100, id: ++tid, f: () => p.spin() });
    },
    // The page's housekeeping tick (viewerTick), every second: the idle
    // heartbeat rides it.
    tick() { if (typeof ctx.idleBeat === 'function') ctx.idleBeat(); timers.push({ at: clock + 1000, id: ++tid, f: () => p.tick() }); },
    async advance(ms) {
      const end = clock + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at || a.id - b.id);
        const t = timers[0];
        if (!t || t.at > end) break;
        timers.shift(); clock = Math.max(clock, t.at); t.f();
        await settle();
      }
      clock = end;
      await settle();
    },
    async handshake() {
      const s = ctx.ws;
      s.readyState = 1; if (s.onopen) s.onopen();
      const stream = ++m.nextStream;
      ctx.sealState = { stream, numbers: true, inAt: 0, inLast: 0, agentAt: 0, kid: 'k' + stream, outCtr: 0 };
      ctx.cryptoKey = 'K' + stream; ctx.keyExID = 'x' + stream; ctx.authed = true; ctx.agentLive = true;
      ctx.termOnHandshake(ctx.sealState);
      ctx.startSessionFlow();
      p.lastIn = clock; ctx.noteInbound(s); // its handshake's answer came in on it
      await settle();
      return stream;
    },
    offer() { ctx.termCapsSeen({ termLink: true, termAck: true, termEpoch: m.epoch, termFrom: [] }); },
    ackNow(s) { ctx.onTermAck(s, m.ack(s), m.epoch, 0, []); },
    // Typed one key at a time, the clock running (and its timers) between them.
    async type(str, gap = 50) { for (const c of str) { ctx.deliverInput(c, 0); await settle(); await p.advance(gap); } },
    keysOn(s) { return s.sent.filter((f) => f.type === 'data' && f.seq).map((f) => [f.stream, f.seq, text(f.data)]); },
    held() { return ctx.heldInput.map((h) => h.data).join(''); },
    dials() { return socks.slice(1).map((s) => s.at); },
  };
  return p;
}

// Joined: a handshake on stream 1, the machine's offer (it links and acks),
// 'ab' typed, echoed and acked: the link's round trip (300 ms) learnt.
async function joined(opts = {}) {
  const p = page();
  p.ctx.openSocket();
  await p.handshake();
  p.offer();
  await p.advance(p.delay + 10);
  await p.type('ab');
  await p.advance(1000);
  p.ackNow(1);
  assert.equal(p.m.program, 'ab');
  assert.equal(p.socks.length, 1, 'no redial while joining');
  p.autoHandshake = true;
  Object.assign(p, opts); // from here on (new sockets)
  return p;
}
const typedOnce = (p, str) => {
  assert.equal(p.m.program, str, 'every key reached the machine once, in order');
  assert.deepEqual(p.m.typed, [...str].map((_, i) => '1:' + (i + 1)), 'one count, every number once');
};

test('1. keys typed into a silently dead socket: a new one is dialled within ~1 s, and every key is typed once, in order', async () => {
  const p = await joined();
  const [old] = p.socks;
  old.lose = true; // a 5G handover: it takes what is sent, and nothing ever comes back
  const t0 = p.now();
  await p.type('cdef', 150);
  await p.advance(1500 - (p.now() - t0));
  assert.equal(p.socks.length, 2, 'a new socket dialled within 1.5 s of the first unanswered key (dials: ' + p.dials().map((d) => d - t0) + ')');
  const dialAt = p.dials()[0] - t0;
  assert.ok(dialAt >= 900 && dialAt <= 1500, 'dialled ' + dialAt + ' ms after the first unanswered key');
  assert.ok(!old.closed, 'the old socket kept while the new one is made');
  assert.deepEqual({ ...p.socks[1].sent[0] }, { type: 'auth', why: 'no echo' }, 'the new socket says why it was dialled, in its first message');
  await p.type('gh', 150);
  await p.advance(20000);
  typedOnce(p, 'abcdefgh');
  const cAt = p.m.at.find((x) => x[0] === 'c')[1] - t0;
  assert.ok(cAt <= 2000 + p.delay, 'the first key after the socket died reached the machine ' + cAt + ' ms after it was typed');
  assert.equal(p.socks.length, 2, 'one new socket, no more');
  assert.deepEqual([...p.ctx.typedLedger().undelivered], [], 'nothing left undelivered');
});

// The three traces (a released viewer on a phone's link: 412 Android, 4x CPU, a
// busy spinner session, netem and stalls). Every drop was the page's own
// no-echo judge killing a link that was already back, or that the direct
// channel was carrying; and a "may not have reached" note while every echo
// came back. Now the judge never closes a socket: it hedges (a new one
// alongside, the old kept); if the old answers first it stays the page's and
// the new is dropped. A working link is never closed and nothing is said lost.
const noToast = (p) => assert.deepEqual([...p.ctx.notes].filter((n) => /may not have reached/.test(n)), [], 'a false "may not have reached": ' + JSON.stringify(p.ctx.notes));

test('T1. no direct channel, a busy session, a 4.5 s stall: the old link, back, is kept; nothing said lost; every key once', async () => {
  const p = await joined();
  const [old] = p.socks;
  p.spin();
  await p.type('cdefghijkl', 300); // busy output: every key "answered" at once
  const t0 = p.now();
  p.stallUntil = t0 + 5027;        // the link stalls; back 4527 ms after the next key
  await p.advance(500);            // what was on its way before the stall is in
  await p.type('mn', 200);
  await p.advance(15000);
  assert.ok(!old.closed, 'the link, back at 4527 ms, was closed');
  assert.equal(p.ctx.ws, old, 'the old socket, answering first, is still the page\'s');
  noToast(p);
  typedOnce(p, 'abcdefghijklmn');
});

test('T2. the direct channel alive, a 5 s stall of both: the old link is kept; nothing said lost; every key once', async () => {
  const p = await joined();
  const [old] = p.socks;
  p.useRtc();
  await p.type('cdef', 300);           // carried and echoed on the direct channel
  await p.advance(2000);
  p.ctx.linkRtts = Array(10).fill(80); // a link shown steady (the judge's short floor)
  const t0 = p.now();
  p.stallUntil = t0 + 5300;            // everything stalls; back at ~5 s
  await p.advance(500);                // what was on its way before the stall is in
  await p.type('g', 100);
  await p.advance(20000);
  assert.ok(!old.closed, 'the link, back at 5 s, was closed');
  noToast(p);
  typedOnce(p, 'abcdefg');
});

test('T3. the direct channel carries keys and echoes, the relay socket silent for 30 s: never given up; nothing said lost', async () => {
  const p = await joined();
  const [old] = p.socks;
  p.useRtc();
  p.stallUntil = p.now() + 1500;  // a 1.5 s stall
  old.lose = true;                // and the relay socket brings nothing back after it
  let typed = 'ab';
  for (let i = 0; i < 20; i++) { const c = String.fromCharCode(99 + i); typed += c; await p.type(c, 2000); } // 40 s of typing
  await p.advance(5000);
  assert.ok(!old.closed, 'the relay socket was given up while the direct channel carried every key');
  noToast(p);
  typedOnce(p, typed);
});

test('control: a key really lost (the old socket dead, the new link unanswered) is still shown undelivered', async () => {
  const p = await joined();
  const [old] = p.socks;
  old.lose = true;
  p.dialMs = 200;
  const realWebSocket = p.ctx.WebSocket;
  p.ctx.WebSocket = function () { const s = realWebSocket(); s.lose = (f) => f.type === 'term_link' || f.type === 'term_ack'; return s; };
  Object.assign(p.ctx.WebSocket, realWebSocket);
  await p.type('c');
  await p.advance(15000);
  assert.deepEqual([...p.ctx.typedLedger().undelivered.map((x) => x.text)], ['c'], 'c, never typed, is shown as undelivered');
  assert.equal(p.m.program, 'ab');
});

// The idle heartbeat: shown, connected, nothing in for 10 s, a light ping
// (the relay answers it itself); unanswered within its deadline (2-3 s), a
// hedge, never a close. So a dead socket is found before anyone types.
test('heartbeat: idle, then the socket goes silently dead: a new one is dialled within ~10 + 3 s, the old never closed', async () => {
  const p = await joined();
  const [old] = p.socks;
  p.tick();
  await p.advance(15000);   // idle on a live socket: pings answered, no redial
  assert.equal(p.socks.length, 1, 'an idle live socket is not redialled');
  assert.ok(old.sent.some((f) => f.type === 'ping'), 'pinged while idle');
  old.lose = true;
  const dead = p.now(), lastIn = p.lastIn;
  await p.advance(20000);
  assert.ok(p.socks.length >= 2, 'a dead idle socket is found before anyone types');
  const at = p.dials()[0];
  assert.ok(at - lastIn <= 13500, 'dialled ' + (at - lastIn) + ' ms after the last thing came in (' + (at - dead) + ' ms after it died)');
  assert.deepEqual({ ...p.socks[1].sent[0] }, { type: 'auth', why: 'heartbeat' }, 'the new socket says why it was dialled');
  await p.type('c');
  await p.advance(5000);
  typedOnce(p, 'abc');
});

test('heartbeat: a slow pong (the link stalled, then back) hedges at most once and never closes the old link', async () => {
  const p = await joined();
  const [old] = p.socks;
  p.tick();
  await p.advance(12000);
  p.stallUntil = p.now() + 4000;  // the next ping's answer comes late
  await p.advance(20000);
  assert.ok(!old.closed, 'the old link, back, was closed');
  assert.ok(p.socks.length <= 2, 'at most one hedge: ' + p.socks.length);
  noToast(p);
});

// The relay's own heartbeat while the direct channel carries (a 5G soak of
// a released viewer): the relay socket died silently while the direct channel carried
// every key; nothing hedged while it carried, so the dead relay sat there
// ~105 s, and a 1.8 s direct-channel stall then had no live relay to fall
// back on (echoes 8-11 s). The heartbeat watches the relay socket's own
// inbound: ~10 s of relay silence, a light ping; a missed pong hedges the
// relay in the background while the direct channel keeps carrying.
async function rtcTyping(p, seconds) {
  let typed = '';
  for (let i = 0; i < seconds / 2; i++) { const c = String.fromCharCode(99 + (i % 24)); typed += c; await p.type(c, 2000); }
  return typed;
}

test('relay heartbeat: the direct channel carrying, the relay silently dead: hedged within ~13 s, nothing closed', async () => {
  const p = await joined();
  const [old] = p.socks;
  p.useRtc();
  p.tick();
  await p.advance(1000);
  old.lose = true;                 // the relay socket dies silently
  const dead = p.now(), lastIn = p.lastIn;
  const typed = await rtcTyping(p, 20); // the direct channel carries every key and echo
  assert.ok(p.socks.length >= 2, 'the dead relay was never renewed while the direct channel carried');
  const at = p.dials()[0];
  assert.ok(at - lastIn <= 13500, 'hedged ' + (at - lastIn) + ' ms after the relay last brought anything (' + (at - dead) + ' ms after it died)');
  assert.deepEqual({ ...p.socks[1].sent[0] }, { type: 'auth', why: 'heartbeat' });
  noToast(p);
  await p.advance(5000);
  typedOnce(p, 'ab' + typed);
});

test('relay heartbeat control: the direct channel carrying, the relay alive (pongs answered): no hedge', async () => {
  const p = await joined();
  p.useRtc();
  p.tick();
  const typed = await rtcTyping(p, 60);
  assert.equal(p.socks.length, 1, 'a live relay was hedged: ' + p.dials());
  assert.ok(p.socks[0].sent.some((f) => f.type === 'ping'), 'the relay was pinged while the direct channel carried');
  typedOnce(p, 'ab' + typed);
});

test('relay heartbeat: a direct-channel stall after the relay was renewed: keys and echoes go on the new relay within about a round trip', async () => {
  const p = await joined();
  const [old] = p.socks;
  p.useRtc();
  p.tick();
  await p.advance(1000);
  old.lose = true;
  let typed = await rtcTyping(p, 24);
  assert.ok(p.socks.length >= 2 && p.ctx.ws === p.socks.at(-1) && p.ctx.authed && p.ctx.cryptoKey, 'the relay renewed and live');
  await p.advance(5000);
  p.rtcStallUntil = p.now() + 1800; // the direct channel stalls 1.8 s
  const t0 = p.now(), before = p.drawn.length;
  await p.type('Z', 10);
  typed += 'Z';
  await p.advance(2 * p.delay + 100);
  const zAt = p.m.at.find((x) => x[0] === 'Z');
  assert.ok(zAt && zAt[1] - t0 <= p.delay + 50, 'the key reached the machine on the new relay at once: ' + (zAt && zAt[1] - t0));
  assert.ok(p.drawn.slice(before).includes('Z'), 'its echo came back on the new relay within about a round trip');
  await p.advance(5000);
  assert.equal(p.m.program, 'ab' + typed, 'every key once, in order');
  noToast(p);
});

test('heartbeat control: hidden, no ping and no dial', async () => {
  const p = await joined();
  const [old] = p.socks;
  p.ctx.document.visibilityState = 'hidden'; p.ctx.document.hidden = true;
  p.tick();
  const pings = old.sent.filter((f) => f.type === 'ping').length;
  await p.advance(60000);
  assert.equal(old.sent.filter((f) => f.type === 'ping').length, pings, 'no ping while hidden');
  assert.equal(p.socks.length, 1);
});

test('3. control: a slow but alive link (an answer at 1.8 s) gets at most one hedge; its late answer is drawn; nothing lost or doubled', async () => {
  const p = await joined();
  const [old] = p.socks;
  old.rtt = 1800;
  p.dialMs = 1500; // the new socket live only at 2.5 s, on the same slow link
  const t0 = p.now();
  await p.type('c');
  await p.advance(1900 - (p.now() - t0)); // the old socket's answer at 1.8 s, the new one not live yet
  assert.ok(p.socks.length <= 2, 'at most one hedge');
  assert.ok(p.drawn.includes('c'), 'the old socket\'s late answer is drawn: ' + JSON.stringify(p.drawn));
  await p.type('d', 600);
  await p.advance(20000);
  assert.ok(p.socks.length <= 2, 'at most one hedge, all told: ' + p.socks.length);
  typedOnce(p, 'abcd');
  assert.equal(p.drawn.filter((x) => x === 'c').length, 1, 'c drawn once: ' + JSON.stringify(p.drawn));
});

test('4. control: no hedge storm on a link that stalls again and again (at most one per backoff)', async () => {
  const p = await joined({ rtt: 4000 }); // every socket from here on answers after 4 s: stalls, never dead
  p.socks[0].rtt = 4000;
  const t0 = p.now();
  let typed = 'ab';
  for (let i = 0; i < 20; i++) { const c = String.fromCharCode(99 + i); typed += c; await p.type(c, 5000); } // a key, its 4 s stall, a pause: again and again
  await p.advance(30000);
  const dials = p.dials();
  assert.ok(dials.length >= 2, 'the stalls were hedged (not a vacuous control): ' + dials.length);
  for (let i = 1; i < dials.length; i++) assert.ok(dials[i] - dials[i - 1] >= HEDGE_BACKOFF_MS, 'hedges ' + (dials[i] - dials[i - 1]) + ' ms apart');
  assert.ok(dials.length <= Math.ceil((p.now() - t0) / HEDGE_BACKOFF_MS), dials.length + ' dials in ' + (p.now() - t0) + ' ms');
  assert.equal(p.m.program, typed, 'every key once, in order');
});

test('4. control: a page keyed by PIN spends few of the machine\'s PIN handshakes on hedges', async () => {
  const p = await joined({ rtt: 4000 });
  p.socks[0].rtt = 4000;
  p.ctx.keyByPin = true;
  const orig = p.handshake;
  p.handshake = async () => { const r = await orig(); p.ctx.keyByPin = true; return r; };
  for (let i = 0; i < 60; i++) await p.type(String.fromCharCode(99 + (i % 20)), 5000); // five minutes of a stalling link
  assert.ok(p.dials().length >= 1, 'hedged at all (not a vacuous control)');
  assert.ok(p.dials().length <= optNum('HEDGE_PIN_MAX', 3), p.dials().length + ' hedges by PIN in five minutes');
});
