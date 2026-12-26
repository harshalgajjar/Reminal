// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Keys keep flowing through a make-before-break swap.
//
// A phone on a mobile network has its session socket given up several times
// an hour (socketDead), often while it is still alive. The page keeps that
// socket while it makes the new one (mbbKeep). Keys typed meanwhile used to be
// held: while the new socket connected (inputLive false), then while its
// stream's link to the old count was unanswered (termLinkHold). Every swap
// stalled typing for one to several round trips, and the chip said
// "N typed, not sent yet".
//
// Now, while the kept socket is open and its handshake numbers input on a
// machine that links streams, a key goes on the KEPT socket at once, sealed
// and numbered on the old stream's count, as it would have gone before the
// swap, and is kept with that count's pieces (the very state object the link
// reads as the stream before it). Once the link is answered, keys go on the
// new stream, and the old count's unacked pieces (these among them) go again
// on it with their numbers. The machine types each number once and in order
// (termchannel.go termOrder: a number at or under the last typed is dropped,
// one past a gap is held until the gap fills), so a key the kept socket
// delivered is typed at once, and one it lost is typed after the link.
//
// Controls: an offline swap, or a kept socket that is already closed, holds
// the keys as before, and they go once, in order, after the link.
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

// The connection's life and the keys' way out.
const PAGE = ['u8ToBase64', 'base64ToU8', 'socketDead', 'openSocket', 'wireSocket', 'startSessionFlow', 'linkOffline',
  'inputLive', 'send', 'deliverInput', 'holdInput', 'dropHeldInput', 'keepHeldFor', 'flushHeldInput', 'reholdRetry',
  'mbbKeep', 'mbbDrop', 'mbbOnMessage'];
// The numbering, its acks and the link (stage 2).
const TERM = ['termNumber', 'termRemember', 'termRekey', 'termResend', 'liveLost', 'liveSameProcess', 'liveOrphansFlush', 'undeliveredHere', 'typedLedger',
  'typedLedgerTake', 'typedLedgerChanged', 'undeliveredChars', 'termCapsSeen', 'termCapsForget', 'termRetag', 'termEpochOK', 'termSameProcess',
  'termAskAcks', 'termKeepPeer', 'termCountsFor', 'termAckQuick', 'onTermAck', 'termSendWanted', 'termOnHandshake', 'termLinkWatch', 'termLinkSend', 'termLinkOk',
  'termLinkFail', 'termLinkRelease', 'termContinue', 'termResendOld', 'termLinkHold', 'termLinkFlush', 'termProcGone', 'termProcWaiting',
  'termProcWaitStart', 'termProcTag', 'termProcWaitEnd', 'termAckCheck', 'termMergedPieces', 'termMergedDrop', 'termCapUndelivered',
  'onTermLinkAnswer'];
// Helpers some builds of the page have and others do not: lifted when there.
const OPTIONAL = ['undeliveredWaitsHere', 'queueBehindUndelivered', 'heldIsText', 'mbbKeysGo', 'mbbTypeKey', 'mbbLive', 'mbbLinkAnswered', 'mbbCanRevert', 'mbbRevert'];
const CONSTS = ['TERM_RESEND_MS', 'TERM_RESEND_MAX', 'LIVE_RESEND_MARGIN_MS', 'TERM_LINK_WAIT_MS', 'TERM_LINK_CAP_MS', 'TERM_LINK_DRAIN_MS',
  'TERM_UNACKED_MAX', 'TERM_PROC_WAIT_MS', 'TERM_ACK_STALE_MS', 'TERM_UNDELIVERED_GROUPS', 'INPUT_HOLD_MS', 'INPUT_HOLD_BYTES', 'REHOLD_TRIES',
  'MBB_KEEP_MS'];

// A stand-in machine (one process) with termOrder's rules: input numbered per
// count; a stream linked to another goes on with its count (only a stream
// that typed nothing of its own); a number at or under the last typed is
// dropped; one past a gap, on a count already typed on, is held until the gap
// fills. typed: each piece as it was typed, with its count and number.
class Machine {
  constructor() { this.epoch = 'e1'; this.last = new Map(); this.root = new Map(); this.typedOn = new Set(); this.held = new Map(); this.program = ''; this.typed = []; this.nextStream = 0; }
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
  type(c, n, text) { this.last.set(c, n); this.program += text; this.typed.push(c + ':' + n); }
  link(s, from) { if (this.typedOn.has(s) || this.root.has(s) || this.last.has(s)) return false; this.root.set(s, this.count(from)); return true; }
  ack(s) { return this.last.get(this.count(s)) || 0; }
}

function page() {
  const m = new Machine();
  let clock = 1_000_000, tid = 0;
  const timers = [];
  const socks = [];
  const noop = () => {};
  const ctx = {
    console, TextEncoder, TextDecoder, Uint8Array, Promise, Math, JSON, btoa, atob, Set, Map, Array, Number, String, Object, WeakSet,
    Date: { now: () => clock },
    performance: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f, id: ++tid }; timers.push(t); return t.id; },
    clearTimeout: (id) => { const i = timers.findIndex((t) => t.id === id || t === id); if (i >= 0) timers.splice(i, 1); },
    document: { dispatchEvent() {}, getElementById() { return null; } }, Event: class {},
    window: { __demoMode: false }, DEBUG: false, ownsTerminal: true, viewerId: 'v1', term: { cols: 80, rows: 24 },
    // The connection (made by openSocket below).
    ws: null, authed: false, agentLive: false, cryptoKey: null, sealState: null, keyComing: null, sealKept: null, typeDiag: null,
    earlyResume: null, droppedBeforeKey: null, keyExID: '', kexAttempts: new Set(), kexExID: '', kexInFlight: false,
    ownerAttempts: new Set(), ownerTimer: 0, keyByPin: false, connMachineKey: '', iOwnThisMachine: false, rtcRetryAt: 0, pakeBusyTries: 0,
    sessionId: 'AAAA1111', switchingTo: '', manualClose: false, fatal: false, helloShown: true, fatalWords: '', helloNoteEl: null,
    reconnectMessagePending: false, winStreamsNeedRestart: false, backoffMs: 1000, reconnectTimer: null, dialTimer: null,
    DIAL_TIMEOUT_MS: 1e9, lastDialMs: 0, observedRTT: 0, lastPingAt: 0, staleScreen: false,
    probe: null, echoWatch: 0, unechoed: 0, silence: null, nextDialWhy: '', hedgeSince: 0, lastInAt: 0, setBtnDisconnect: () => {},
    lastSeq: 10, termSeq: 0, wsDataStarted: 0, awaitingSnapshotUntil: 0, snapAsm: null, snapLive: null, snapPartsOff: false,
    resumeHold: null, mbbPrev: null,
    // Keys.
    heldInput: [], heldBytes: 0, heldSince: 0, heldOverflow: false, heldLateTimer: 0, reholdTries: 0, reholdTimer: 0,
    heldWake: '', wakeFrameFor: '', wakeSeen: null, wakeGated: [], wakeAwaitPrompt: false,
    sleepWake: null, sleepWakeAsked: '', sleepAskedFor: '',
    sendChain: Promise.resolve(), bytesSent: 0, termLive: false, termStream: 0, termN: 0,
    liveOrphans: [], termCaps: { sid: '', link: false, acks: false, epoch: '', from: [] }, termHs: { sid: '', kid: '' }, termLastSt: null, termLastSid: '',
    termProcWait: null, termProc: 1, termLastAckAt: 0, rtcTerm: null, rtcPc: null, termInAt: 0,
    notes: [],
    sleepWaitsAgent: () => false, updateHeldChip: noop, heldWaitSettle: noop, busyWaitEnd: noop, busyWait: null, viewerNote: (s) => ctx.notes.push(s), dbg: noop, diag: noop, noteKeySent: (n) => { ctx.keysNoted += n; }, keysNoted: 0,
    viewOnly: () => false,
    encrypt: async (_k, d) => 'sealed:' + (typeof d === 'string' ? btoa(d) : ctx.u8ToBase64(d)),
    decrypt: async (_k, d) => ctx.base64ToU8(String(d).slice(7)),
    // The rest of the page, stood in.
    cancelReconnect() { ctx.reconnectTimer = null; }, cancelDial: noop, scheduleReconnect() { ctx.openSocket(); },
    orgAwaySyncWatch: noop, keyAskReset: noop, holdOwnWarning: noop, isOwnedMachine: () => Promise.resolve(false),
    teardownWebRTC: noop, setStatus: noop, showOverlay: noop, hideOverlay: noop, setBtnBusy: noop, setBtnConnect: noop,
    connectBtn: { classList: { add: noop } }, moveOwnCheckOn: noop, relayURL: () => 'wss://relay', resumeHoldEnd: noop,
    startHandshake: async () => {}, noteInbound: noop, handleMessage: async () => {}, forgetCachedScreen: noop, resetPredictionsHard: noop,
    orgHoldRelease: noop, hideSleepWakeScreen: noop, settleUploadWaiters: noop, orgSetupOnHost: null, ownNoteKind: '', ownNoteUnread: false,
    holdOwnWarningUntil: noop, paintMachineNotice: noop, upgradeState: null, sendResume: noop, publishSize: noop, agentBehind: () => true,
    restartWinStreams: noop, pendingRestore: false, sendWin: noop, refreshOpenApps: noop, ensureWebRTC: noop, SoftKeyboard: { restoreTerminal: noop },
    drawEntry: noop, sealable: () => true, wakeHolding: () => false,
  };
  for (const c of CONSTS) ctx[c] = num(c);
  // Sealing, stood in: a frame says the stream it is sealed on (the handshake
  // state it was sealed for: the socket's current one, or the one named).
  const tag = (text, st) => { const f = JSON.parse(text); if (st && f.type !== 'auth' && f.type !== 'ping') f.stream = st.stream; return JSON.stringify(f); };
  ctx.sessionSend = (raw, text) => raw(tag(text, ctx.sealState));
  ctx.sessionSealer = { send: (raw, text, st) => raw(tag(text, st || ctx.sealState)) };
  // Opened: a stand-in sealed frame names its inner type and carries its payload.
  ctx.makeSealer = (getState) => ({ open: async (f) => (f && f.inner ? { type: f.inner, data: f.payload } : null), send: (raw, text, st) => raw(tag(text, st || getState())) });

  const text = (data) => { try { return new TextDecoder().decode(ctx.base64ToU8(String(data).slice(7))); } catch (_) { return '?'; } };
  const sealed = (o) => ({ data: 'sealed:' + btoa(JSON.stringify(o)) });
  // An answer from the machine: it comes on the page's connection after
  // p.delay ms, while that connection is up.
  const answer = (f) => { timers.push({ at: clock + p.delay, id: ++tid, f: () => { if (ctx.ws && ctx.ws.readyState === 1 && ctx.authed) f(); } }); };
  // What reaches the machine from a socket: at once; s.lose: nothing (the
  // socket swallows it); s.late: queued until p.thaw(s).
  const reach = (s, raw) => {
    const f = JSON.parse(raw);
    if (s.lose && (s.lose === true || s.lose(f))) return;
    if (s.late) { s.queue.push(raw); return; }
    if (f.type === 'data') m.take(f.stream, f.seq || 0, text(f.data));
    if (f.type === 'term_ack') answer(() => ctx.onTermAck(f.stream, m.ack(f.stream), m.epoch, 0, []));
    if (f.type === 'term_link') {
      const from = JSON.parse(text(f.data)).from;
      const ok = m.link(f.stream, from);
      answer(() => ctx.onTermLinkAnswer(sealed({ stream: f.stream, from, ok, e: m.epoch })));
    }
  };
  function WebSocketStandIn() {
    const s = { name: 'sock' + (socks.length + 1), readyState: 0, sent: [], closed: false, lose: null, late: false, queue: [],
      send(raw) { s.sent.push(JSON.parse(raw)); reach(s, raw); },
      close() { if (s.closed) return; s.closed = true; s.readyState = 3; } };
    socks.push(s);
    return s;
  }
  WebSocketStandIn.OPEN = 1; WebSocketStandIn.CONNECTING = 0; WebSocketStandIn.CLOSED = 3;
  ctx.WebSocket = WebSocketStandIn;

  let glue = 'var termCapable, termAcking, termRunResendable;\n';
  for (const n of ['termCapable', 'termAcking', 'termRunResendable']) glue += line(n).replace(/^const /, '') + '\n';
  for (const n of PAGE) glue += need(n) + '\n';
  for (const n of TERM) glue += need(n) + '\n';
  for (const n of OPTIONAL) glue += fnSrc(app, n) + '\n';
  vm.createContext(ctx);
  vm.runInContext(glue, ctx);

  const settle = async () => { for (let i = 0; i < 12; i++) { await ctx.sendChain; await new Promise((r) => setImmediate(r)); } };
  const p = {
    ctx, m, socks, delay: 300, settle,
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
    // The page's socket opens and its handshake is answered: a new stream,
    // the key installed, the machine there (startSessionFlow).
    async handshake() {
      const s = ctx.ws;
      s.readyState = 1; if (s.onopen) s.onopen();
      const stream = ++m.nextStream;
      ctx.sealState = { stream, numbers: true, inAt: 0, inLast: 0, agentAt: 0, kid: 'k' + stream, outCtr: 0 };
      ctx.cryptoKey = 'K' + stream; ctx.keyExID = 'x' + stream; ctx.authed = true; ctx.agentLive = true;
      ctx.termOnHandshake(ctx.sealState);
      ctx.startSessionFlow();
      await settle();
      return stream;
    },
    offer() { ctx.termCapsSeen({ termLink: true, termAck: true, termEpoch: m.epoch, termFrom: [] }); },
    ackNow(s) { ctx.onTermAck(s, m.ack(s), m.epoch, 0, []); },
    async type(str) { for (const c of str) { ctx.deliverInput(c, 0); await settle(); clock += 50; } },
    thaw(s) { s.late = false; const q = s.queue; s.queue = []; for (const raw of q) reach(s, raw); },
    // The keys a socket carried: [stream, number, text].
    keysOn(s) { return s.sent.filter((f) => f.type === 'data' && f.seq).map((f) => [f.stream, f.seq, text(f.data)]); },
    held() { return ctx.heldInput.map((h) => h.data).join(''); },
  };
  return p;
}

// Joined: a handshake on stream 1, the machine's offer (it links and acks),
// 'ab' typed and acked. Then the socket is given up while it is still alive
// (no echo): the swap begins. The kept socket is socks[0], the new one socks[1].
async function joined() {
  const p = page();
  p.ctx.openSocket();
  await p.handshake();
  p.offer();
  await p.advance(p.delay + 10); // its ack request answered
  await p.type('ab');
  p.ackNow(1);
  assert.equal(p.m.program, 'ab');
  return p;
}
async function swapped() {
  const p = await joined();
  p.ctx.socketDead('no echo', 9000);
  await p.settle();
  assert.equal(p.socks.length, 2, 'the new socket dialled');
  assert.ok(!p.socks[0].closed, 'the old one kept (make before break)');
  return p;
}

test('(a) a key typed during a swap goes on the OLD socket at once, next on the old count, nothing held, no chip', async () => {
  const p = await swapped();
  const [old, nu] = p.socks;
  await p.type('c');
  assert.deepEqual(p.keysOn(old).slice(2), [[1, 3, 'c']], 'typed while the new socket connects: on the kept socket, stream 1, number 3');
  assert.equal(p.held(), '', 'nothing held');
  // The chip ("N typed, not sent yet") counts what is held and what is undelivered.
  const ledger = p.ctx.typedLedger();
  assert.equal(ledger.held.length + ledger.undelivered.length, 0, 'no chip');
  assert.equal(p.m.program, 'abc', 'the machine typed it at once');
  // The new socket's handshake is done; its link to stream 1 not answered yet.
  await p.handshake();
  assert.ok(p.ctx.sealState.linkPending, 'the link is out, unanswered');
  await p.type('d');
  assert.deepEqual(p.keysOn(old).slice(2), [[1, 3, 'c'], [1, 4, 'd']], 'typed while the link is unanswered: still on the kept socket, number 4');
  assert.equal(p.keysOn(nu).length, 0, 'none on the new stream before its link');
  assert.equal(p.held(), '', 'nothing held');
  assert.equal(p.m.program, 'abcd', 'typed at once');
  // Kept with the count the link reads as the stream before (one source of truth).
  const prev = p.ctx.sealState.linkPending.prev;
  assert.deepEqual([...prev.termSent.filter((x) => !x.acked).map((x) => x.n)], [3, 4], 'kept unacked on the old count');
  assert.equal(prev.termN, 4, 'the old count is at 4');
});

test('(b) once the new stream links, the old count\'s unacked keys go again on it with the same numbers; then keys go on the new stream', async () => {
  const p = await swapped();
  const [old, nu] = p.socks;
  await p.type('c');
  await p.handshake();
  await p.type('d');
  assert.deepEqual(p.keysOn(old).slice(2).map((k) => k[1]), [3, 4], 'sent first on the kept socket, numbers 3 and 4');
  await p.advance(p.delay + 10); // the link answered: ok
  assert.equal(p.ctx.sealState.linkPending, null, 'linked');
  assert.deepEqual(p.keysOn(nu), [[2, 3, 'c'], [2, 4, 'd']], 'sent again on the new stream, numbers 3 and 4');
  assert.ok(old.closed, 'the kept socket let go once the link is answered');
  await p.type('e');
  assert.deepEqual(p.keysOn(nu).at(-1), [2, 5, 'e'], 'the next key on the new stream, number 5');
  assert.equal(p.keysOn(old).length, 4, 'nothing more on the old socket');
  assert.equal(p.m.program, 'abcde', 'each typed once, in order');
  assert.deepEqual(p.m.typed, ['1:1', '1:2', '1:3', '1:4', '1:5'], 'one count, every number once');
});

// (c) The machine's rules, whatever the kept socket does with the keys.
const fates = {
  'delivers them': () => {},
  'loses them all': (old) => { old.lose = (f) => f.type === 'data' && f.seq > 2; },
  'loses the first, delivers the second (held past the gap)': (old) => { old.lose = (f) => f.type === 'data' && f.seq === 3; },
  'delivers them late, after the link': (old) => { old.late = true; },
};
for (const [fate, set] of Object.entries(fates)) {
  test(`(c) the kept socket ${fate}: every key typed exactly once, in order, never held`, async () => {
    const p = await swapped();
    const [old] = p.socks;
    set(old);
    await p.type('c');
    assert.equal(p.held(), '', 'not held while the new socket connects');
    await p.handshake();
    await p.type('d');
    assert.equal(p.held(), '', 'not held while the link is unanswered');
    if (fate === 'delivers them') assert.equal(p.m.program, 'abcd', 'typed at once');
    await p.advance(p.delay + 10);
    await p.type('ef');
    if (old.late) p.thaw(old); // what it took reaches the machine only now
    await p.advance(1000);
    assert.equal(p.m.program, 'abcdef', 'every key once, in order');
    assert.deepEqual(p.m.typed, ['1:1', '1:2', '1:3', '1:4', '1:5', '1:6']);
    assert.equal(p.ctx.typedLedger().undelivered.length, 0, 'nothing said undelivered');
  });
}

// (d) Controls: nothing usable to keep, keys held as before.
test('(d) control: an offline swap holds the keys as before, and they go once, in order, after the link', async () => {
  const p = await joined();
  p.ctx.socketDead('offline', 0); // given up as offline (the browser's word alone only probes now)
  await p.settle();
  const [old] = p.socks;
  assert.ok(old.closed, 'offline: nothing kept');
  await p.type('c');
  assert.equal(p.held(), 'c', 'held');
  assert.equal(p.keysOn(old).length, 2, 'nothing on the old socket');
  await p.handshake();
  await p.advance(p.delay + 10);
  assert.equal(p.held(), '');
  assert.equal(p.m.program, 'abc');
});

test('(d) control: a kept socket already closed holds the keys as before', async () => {
  const p = await joined();
  const [old] = p.socks;
  old.readyState = 3; // closed under the page, not yet seen
  p.ctx.socketDead('no echo', 9000);
  await p.settle();
  await p.type('c');
  assert.equal(p.held(), 'c', 'held');
  assert.equal(p.keysOn(old).length, 2, 'nothing on the closed socket');
  await p.handshake();
  await p.advance(p.delay + 10);
  assert.equal(p.m.program, 'abc');
});

test('(d) control: a machine that does not link streams: the keys are held as before', async () => {
  const p = page();
  p.ctx.openSocket();
  await p.handshake();
  await p.type('ab'); // no offer: numbered, but no link
  p.ctx.socketDead('no echo', 9000);
  await p.settle();
  const [old] = p.socks;
  assert.ok(!old.closed, 'kept for its output');
  await p.type('c');
  assert.equal(p.held(), 'c', 'held: a key on the old stream could land after the new one\'s');
  assert.equal(p.keysOn(old).length, 2, 'nothing on the old socket');
});

test('(d) control: a switch to another session under way holds the keys', async () => {
  const p = await swapped();
  const [old] = p.socks;
  p.ctx.switchingTo = 'BBBB2222';
  await p.type('c');
  assert.equal(p.keysOn(old).length, 2, 'nothing on the old socket');
  assert.equal(p.held(), 'c');
});

// (e) The kept socket's acks. Keys typed during a swap go on the kept socket,
// and the machine acks them on the path they came on: the kept socket. Those
// acks were ignored there (only output was drawn), so the keys stayed unacked
// on the old count; when the new stream's link then failed (no answer within
// TERM_LINK_WAIT_MS on a stalled link), termContinue marked every one of them
// undelivered, and every later key queued behind them until the person
// pressed Send or Discard: every key slow.
// An ack on the kept socket, as the machine seals it (its payload under the
// kept connection's key).
const keptAck = (old, s, n, e = 'e1') => old.onmessage({ data: JSON.stringify({ type: 'sealed', inner: 'term_ack', payload: 'sealed:' + btoa(JSON.stringify({ s, n, e })) }) });
async function swapLinkFails() {
  const p = await swapped();
  const [old] = p.socks;
  await p.type('c');
  // The new socket's handshake; its ack request and its link never answered
  // (a stalled link), so the link fails after TERM_LINK_WAIT_MS.
  const nu = p.socks[1];
  nu.lose = (f) => f.type === 'term_link' || f.type === 'term_ack';
  await p.handshake();
  await p.type('d');
  return { p, old, nu };
}

test('(e) keys typed during a swap, acked on the kept socket, then the link fails: none undelivered, later keys not queued', async () => {
  const { p, old, nu } = await swapLinkFails();
  assert.equal(p.m.program, 'abcd', 'the kept socket delivered them');
  assert.equal(p.ctx.keysNoted, 4, 'a, b and the keys sent on the kept socket are counted as sent (noteKeySent): ' + p.ctx.keysNoted);
  keptAck(old, 1, 4); // the machine's ack, on the path they came on
  await p.settle();
  const prev = p.ctx.sealState.linkPending && p.ctx.sealState.linkPending.prev;
  assert.ok(prev, 'the link is still out');
  assert.deepEqual([...prev.termSent.filter((x) => !x.acked).map((x) => x.n)], [], 'the kept socket\'s ack applied to the old count');
  await p.advance(4000); // the link fails
  assert.equal(p.ctx.sealState.linkPending, null, 'the link given up');
  assert.deepEqual([...p.ctx.typedLedger().undelivered], [], 'nothing said undelivered');
  await p.type('e');
  assert.equal(p.held(), '', 'nothing held');
  assert.equal(p.ctx.undeliveredWaitsHere(), false, 'nothing for later keys to queue behind');
  assert.deepEqual(p.keysOn(nu).map((k) => k[2]), ['e'], 'the next key went out at once on the new socket');
  assert.equal(p.m.program, 'abcde');
});

test('(e) control: keys the kept socket lost, nothing acked, are marked undelivered when the link fails, as before', async () => {
  const p = await swapped();
  const [old] = p.socks;
  old.lose = (f) => f.type === 'data' && f.seq > 2;
  await p.type('c');
  p.socks[1].lose = (f) => f.type === 'term_link' || f.type === 'term_ack';
  await p.handshake();
  await p.type('d');
  await p.advance(4000);
  assert.deepEqual([...p.ctx.typedLedger().undelivered.map((x) => x.text)], ['c', 'd'], 'both undelivered, as before');
});

test('(e) a key the kept socket really lost (never acked) is still marked undelivered; the ones acked there are not', async () => {
  const p = await swapped();
  const [old] = p.socks;
  old.lose = (f) => f.type === 'data' && f.seq === 4;
  await p.type('c');
  const nu = p.socks[1];
  nu.lose = (f) => f.type === 'term_link' || f.type === 'term_ack';
  await p.handshake();
  await p.type('d');
  keptAck(old, 1, 3); // up to c only: d never arrived
  await p.settle();
  await p.advance(4000);
  assert.deepEqual([...p.ctx.typedLedger().undelivered.map((x) => x.text)], ['d'], 'd, never acked, is undelivered as before');
});
