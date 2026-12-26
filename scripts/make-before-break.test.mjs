// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A redial makes the new connection before it breaks the old one.
//
// When the page gives up a socket that may still be alive (a key got
// nothing back and the link judged it dead, a probe went unanswered, the
// network changed), it used to close that socket first and then dial a new
// one, which must authenticate, run its key handshake and get the screen:
// meanwhile there was no connection at all. Now the old socket is kept while
// the new one is made: what it still brings is drawn, and it is closed once
// the new one has its key and its machine (or after a few seconds). Keys
// typed meanwhile go on the kept socket, numbered on its count, when its
// handshake numbers input for a machine that links streams (the owner's
// ruling: never held for a round trip; swap-keys-flow.test.mjs). Here no
// handshake numbers input (no sealing state): they wait, as they did, and go
// once, in order, on the new one.
// Output from both sockets is drawn once, in order (a resume's replay hold).
// Given up as offline (socketDead 'offline'), or a socket already closed, there is nothing to keep:
// dialled as before.
//
// The page's own functions run here (lifted from app.js) on a clock of the
// test's own, against stand-in sockets.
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
// handleMessage has regular expressions in it, which fnSrc does not read: it
// ends at the first closing brace at its own indent.
function handlerSrc() {
  const start = app.indexOf('    async function handleMessage(msg) {');
  assert.ok(start >= 0, 'handleMessage is in app.js');
  const end = app.indexOf('\n    }\n', start);
  assert.ok(end > start, 'handleMessage ends');
  return app.slice(start, end + 6);
}
const constOf = (name) => (app.match(new RegExp(name + ' = (\\d+)')) || [])[1] || '0';

// The page's own: the connection's life, its data, its keys.
const PAGE = ['socketDead', 'openSocket', 'wireSocket', 'startSessionFlow', 'linkOffline', 'linkNewNetwork',
  'sendResume', 'sendEarlyResume', 'snapPartsOK', 'frameSeqRestart', 'relayCopyDrawn', 'hasWipeSignature',
  'resumeHoldStart', 'resumeHoldEnd', 'resumeHoldTake', 'resumeHoldRelease', 'drawEntry',
  'sendInput', 'inputLive', 'holdInput', 'dropHeldInput', 'flushHeldInput', 'deliverInput', 'send', 'reholdRetry', 'cancelDial'];
// The make-before-break part (absent from a page without it).
const MBB = ['mbbKeep', 'mbbDrop', 'mbbOnMessage', 'mbbLive', 'mbbKeysGo', 'mbbTypeKey', 'mbbLinkAnswered', 'mbbCanRevert', 'mbbRevert'];

const enc = new TextEncoder(), dec = new TextDecoder();

function page({ last = 10 } = {}) {
  let clock = 1_000_000, tid = 0;
  const timers = [];
  const log = [];     // what happened to the sockets, in order
  const drawn = [];
  const said = [];    // what the page put in front of the person: its notes, its status chip, its overlay
  const socks = [];
  const flush = async () => { for (let i = 0; i < 20; i++) await new Promise((r) => setImmediate(r)); };
  // A stand-in socket: what the page sends on it, and whether it was closed.
  function mkSock(name, state) {
    const s = {
      name, readyState: state, sent: [], closed: false,
      send(t) { s.sent.push(JSON.parse(t)); },
      close() { if (s.closed) return; s.closed = true; s.readyState = 3; log.push('close ' + name); },
    };
    socks.push(s);
    return s;
  }
  const old = mkSock('old', 1);
  let dialN = 0;
  function WebSocketStandIn() { const s = mkSock('new' + (++dialN), 0); log.push('dial ' + s.name); return s; }
  WebSocketStandIn.OPEN = 1; WebSocketStandIn.CONNECTING = 0; WebSocketStandIn.CLOSED = 3;
  const noop = () => {};
  const ctx = {
    console, Uint8Array, Promise, Math, JSON, Map, Set, Array, Number, String, Object, TextEncoder, TextDecoder,
    Date: { now: () => clock },
    performance: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f, id: ++tid }; timers.push(t); return t.id; },
    clearTimeout: (id) => { const i = timers.findIndex((t) => t.id === id || t === id); if (i >= 0) timers.splice(i, 1); },
    atob: (s) => Buffer.from(s, 'base64').toString('binary'),
    btoa: (s) => Buffer.from(s, 'binary').toString('base64'),
    WebSocket: WebSocketStandIn,
    window: {}, DEBUG: false, ownsTerminal: true, viewerId: 'v1', snapPartsOff: false,
    // The connection: live, keyed, its machine there.
    ws: old, authed: true, agentLive: true, cryptoKey: 'K1', sealState: null, keyComing: null, sealKept: null, typeDiag: null,
    handshakeSock: old, earlyResume: null, droppedBeforeKey: null, keyExID: 'x1', unparkProbe: null,
    kexAttempts: new Set(), kexExID: '', kexInFlight: false, ownerAttempts: new Set(), ownerTimer: 0,
    keyByPin: false, connMachineKey: '', iOwnThisMachine: false, rtcRetryAt: 0, pakeBusyTries: 0,
    sessionId: 'S1', switchingTo: '', manualClose: false, fatal: false, helloShown: true, fatalWords: '',
    reconnectMessagePending: false, winStreamsNeedRestart: false, backoffMs: 1000, reconnectTimer: null, dialTimer: null,
    DIAL_TIMEOUT_MS: 10000, lastDialMs: 0, observedRTT: 0, lastPingAt: 0, staleScreen: false, redialNow: false,
    probe: null, echoWatch: 0, unechoed: 0, silence: null, nextDialWhy: '', hedgeSince: 0, lastInAt: 0, setBtnDisconnect: () => {}, typedLedgerChanged: () => {},
    lastSeq: last, termSeq: 0, wsDataStarted: 0, awaitingSnapshotUntil: 0, snapAsm: null, snapLive: null, bytesReceived: 0,
    // Keys.
    inputSerial: 0, heldInput: [], heldBytes: 0, heldSince: 0, heldOverflow: false, heldLateTimer: 0,
    heldWake: '', wakeFrameFor: '', wakeSeen: null, wakeGated: [], wakeAwaitPrompt: false,
    sleepWake: null, sleepWakeAsked: '', sleepAskedFor: '', sleepAskTyped: false,
    INPUT_HOLD_MS: 30000, INPUT_HOLD_BYTES: 65536, liveOrphans: [], sendChain: Promise.resolve(), bytesSent: 0,
    reholdTries: 0, reholdTimer: 0, REHOLD_TRIES: 7,
    lastSendInputData: '', lastSendInputAt: 0, inputEventSerial: 0, lastSendInputSerial: 0,
    suppressMultiCharUntil: 0, suppressNextDataChunk: null, realBackspacesPending: 0, APPLE_MOBILE: false, MOBILE_IME: false, mobileComposing: false, imeCommitting: false, imeField: '',
    lastNonMirrorSend: '', lastNonMirrorSendAt: 0, termHs: { sid: '', kid: '' }, termLastSt: null, termLastSid: '',
    // Where the page's stand-ins draw and what they ignore.
    enqueueData: (b) => drawn.push(dec.decode(b)),
    snapshotPaint: (b) => b, keepForSnapshot: noop,
    rttSync: noop, // the Host menu's round trips (host-latency.test.mjs)
    // An entry is opened only under the key it was sealed for.
    decrypt: async (k, d) => { if (typeof d !== 'string' || !d.startsWith(k + ':')) throw new Error('not under ' + k); return enc.encode(d.slice(k.length + 1)); },
    encrypt: async (_k, b) => (typeof b === 'string' ? b : dec.decode(b)),
    sealable: () => true, viewOnly: () => false, termNumber: () => ({ n: 0 }), wakeHolds: () => false,
    dbg: noop, diag: noop, liveLost: noop, viewerNote: (t) => { said.push('note: ' + t); }, cancelReconnect() { ctx.reconnectTimer = null; },
    orgAwaySyncWatch: noop, keyAskReset: noop, holdOwnWarning: noop, isOwnedMachine: () => Promise.resolve(false),
    termKeepPeer: () => false, teardownWebRTC: noop, setStatus: (t) => { said.push('status: ' + t); }, showOverlay: (t) => { said.push('overlay: ' + t); }, hideOverlay: noop, setBtnBusy: noop,
    setBtnConnect: noop, connectBtn: { classList: { add: noop } }, moveOwnCheckOn: noop, relayURL: () => 'wss://relay',
    sessionSend: (raw, t) => raw(t), sessionSealer: { send: (raw, t) => raw(t) }, startHandshake: async () => {},
    noteInbound: noop, forgetCachedScreen: noop, resetPredictionsHard: noop, orgHoldRelease: noop, hideSleepWakeScreen: noop,
    scheduleReconnect() { ctx.openSocket(); },
    settleUploadWaiters: noop, orgSetupOnHost: null, ownNoteKind: '', ownNoteUnread: false, holdOwnWarningUntil: noop,
    upgradeState: null, publishSize: noop, agentBehind: () => true, restartWinStreams: noop, pendingRestore: false,
    sendWin: noop, refreshOpenApps: noop, ensureWebRTC: noop,
    reminalMoments: null, autoWakeTyped: noop, predictLocalEcho: noop, updateHeldChip: noop, heldWaitSettle: noop, busyWaitEnd: noop, busyWait: null, sleepWaitsAgent: () => false,
    undeliveredWaitsHere: () => false, termLinkHold: () => false, termProcWaiting: () => false, noteKeySent: noop,
    liveOrphansFlush: noop, keepHeldFor: noop,
    makeSealer: () => ({ open: async () => null, send: noop }), // no sealed frames on these stand-ins
    SoftKeyboard: { restoreTerminal: noop }, wakeHolding: () => false,
  };
  ctx.window.__demoMode = false;
  let glue = 'var RESUME_HOLD_MS = ' + constOf('RESUME_HOLD_MS') + ';\nvar MBB_KEEP_MS = ' + constOf('MBB_KEEP_MS') + ';\nvar resumeHold = null, mbbPrev = null;\n';
  glue += handlerSrc() + '\n';
  for (const n of PAGE) glue += need(n) + '\n';
  for (const n of MBB) glue += fnSrc(app, n) + '\n';
  // The relay's welcome on a new socket, as the page's own handler takes it,
  // ends in the handshake (startHandshake): stood in for by an early resume.
  ctx.startHandshake = async () => { if (ctx.ws) ctx.sendEarlyResume(ctx.ws, 'x2'); };
  vm.createContext(ctx);
  vm.runInContext(glue, ctx);
  const p = {
    ctx, log, drawn, said, socks, old, flush,
    sock: (name) => socks.find((s) => s.name === name),
    // The new socket opens (the page sends auth and its handshake).
    async open(name) { const s = p.sock(name); s.readyState = 1; s.onopen && s.onopen(); await flush(); },
    // Its handshake answered: the key installed, the machine there.
    async keyed() { ctx.cryptoKey = 'K2'; ctx.keyExID = 'x2'; ctx.authed = true; ctx.agentLive = true; ctx.startSessionFlow(); await flush(); },
    // An output entry on a socket, sealed for its key.
    async entry(s, seq, key) { if (s.onmessage) s.onmessage({ data: JSON.stringify({ type: 'data', seq, data: key + ':e' + seq + ' ' }) }); await flush(); },
    async type(ch) { ctx.sendInput(ch); clock += 10; await flush(); },
    keysOn(s) { return s.sent.filter((m) => m.type === 'data').map((m) => m.data).join(''); },
    advance(ms) {
      const end = clock + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at || a.id - b.id);
        const t = timers[0];
        if (!t || t.at > end) break;
        timers.shift(); clock = Math.max(clock, t.at); t.f();
      }
      clock = end;
    },
    text() { return drawn.join(''); },
  };
  return p;
}
const run = (from, to) => { let s = ''; for (let i = from; i <= to; i++) s += 'e' + i + ' '; return s; };
const keysOf = (s) => s; // the stand-in encrypt leaves what was typed as it was

for (const why of ['no echo', 'network changed', 'back']) {
  test(`(1) a redial from a live but silent socket (${why}) dials the new one before the old is closed, and closes the old only after the new one's handshake`, async () => {
    const p = page();
    p.ctx.socketDead(why, 9000);
    assert.equal(p.log[0], 'dial new1', 'the new socket dialled first: ' + JSON.stringify(p.log));
    assert.ok(!p.old.closed, 'the old socket is still open while the new one is made: ' + JSON.stringify(p.log));
    await p.open('new1');
    assert.ok(!p.old.closed, 'still open while the new one authenticates and runs its handshake');
    await p.keyed();
    assert.ok(p.old.closed, 'closed once the new one has its key and its machine');
    assert.deepEqual(p.log, ['dial new1', 'close old']);
    assert.equal(p.ctx.ws, p.sock('new1'), 'the new socket is the page\'s');
  });
}

test('(1) a new socket that never gets its key: the old one is closed after the cap', async () => {
  const p = page();
  p.ctx.socketDead('no echo', 9000);
  await p.open('new1');
  assert.ok(!p.old.closed, 'kept while the new one is made');
  const cap = Number(constOf('MBB_KEEP_MS'));
  assert.ok(cap >= 2000 && cap <= 10000, 'a cap of a few seconds: ' + cap);
  p.advance(cap + 1);
  assert.ok(p.old.closed, 'closed after the cap');
  assert.deepEqual(p.log, ['dial new1', 'close old']);
});

// The new ruling (keys flow on the kept socket during a swap) needs a
// handshake that numbers input on a machine that links streams; this page has
// neither, so here the keys are still held: the fallback, as before.
test('(2) without numbered input, keys typed during the switch are held and arrive once, in order, on exactly one socket', async () => {
  const p = page();
  await p.type('a');
  assert.equal(keysOf(p.keysOn(p.old)), 'a', 'typed while live: on the old socket');
  p.ctx.socketDead('no echo', 9000);
  await p.type('b');
  await p.open('new1');
  await p.type('c');
  assert.ok(!p.old.closed, 'the switch overlaps: the old socket was still open while they were typed');
  assert.equal(keysOf(p.keysOn(p.old)), 'a', 'nothing typed during the switch went on the socket given up');
  await p.keyed();
  await p.type('d');
  const n1 = p.sock('new1');
  assert.equal(keysOf(p.keysOn(n1)), 'bcd', 'on the new socket, once, in order');
  assert.equal(keysOf(p.keysOn(p.old)) + keysOf(p.keysOn(n1)), 'abcd');
});

// (3) The old socket answering before the new one has its key (the owner's
// rule: the judge never closes a working link): the old connection is the
// page's again and the new one is dropped; its output drawn once, in order.
test('(3) the old socket answers first: it stays the page\'s, the new one is dropped, its output drawn in order', async () => {
  const p = page({ last: 10 });
  p.ctx.socketDead('no echo', 9000);
  await p.open('new1');
  const n1 = p.sock('new1');
  const resume = n1.sent.find((m) => m.type === 'resume');
  assert.equal(resume && resume.from_seq, 10, 'the new socket resumes from the last entry drawn');
  await p.entry(p.old, 11, 'K1');
  assert.equal(p.ctx.ws, p.old, 'the old socket is the page\'s again');
  assert.ok(n1.closed, 'the new one dropped');
  assert.ok(!p.old.closed, 'the old one never closed');
  assert.equal(p.ctx.cryptoKey, 'K1', 'with its own key');
  await p.entry(p.old, 12, 'K1');
  await p.entry(p.old, 13, 'K1');
  assert.equal(p.text(), run(11, 13), 'every entry once, in order (drawn: ' + JSON.stringify(p.text()) + ')');
});

test('(3) the new socket live first: the old one is let go, as make before break does', async () => {
  const p = page({ last: 10 });
  p.ctx.socketDead('no echo', 9000);
  await p.open('new1');
  await p.keyed();
  const n1 = p.sock('new1');
  assert.ok(p.old.closed, 'the old one let go once the new one is live');
  assert.equal(p.ctx.ws, n1);
  for (let s = 11; s <= 13; s++) await p.entry(n1, s, 'K2');
  assert.equal(p.text(), run(11, 13), 'drawn: ' + JSON.stringify(p.text()));
});

test('(4) control: given up as offline, the socket is closed first and dialled as before', async () => {
  const p = page();
  p.ctx.socketDead('offline', 0); // the browser's 'offline' only probes now (link-stall-no-redial.test.mjs)
  assert.deepEqual(p.log, ['close old', 'dial new1']);
});

test('(4) control: a socket that has already closed is dialled again as before', async () => {
  const p = page();
  p.old.readyState = 3;
  p.ctx.wireSocket(p.old);
  p.old.onclose({ code: 1006 });
  assert.deepEqual(p.log, ['dial new1']);
  // Nothing more comes from it.
  await p.entry(p.old, 11, 'K1');
  assert.equal(p.text(), '');
});

// (5) What the person is told: a swap they never
// saw break (the kept socket carried the screen until the new one had its
// key) is silent, no "Reconnecting", no overlay, no "Reconnected"; a break
// they did see (given up as offline, or the kept socket let go before the new one came)
// still ends in "Reconnected".
const breakWords = (said) => said.filter((s) => /Reconnect|Connecting/.test(s));

test('(5) a seamless swap says nothing: no Reconnecting, no overlay, no Reconnected', async () => {
  const p = page();
  p.ctx.socketDead('no echo', 9000);
  await p.open('new1');
  await p.keyed();
  assert.ok(p.old.closed, 'the swap happened');
  assert.deepEqual(breakWords(p.said), [], 'told of a break nobody saw: ' + JSON.stringify(p.said));
});

test('(5) control: given up as offline, a break seen, ends in Reconnected', async () => {
  const p = page();
  p.ctx.socketDead('offline', 0);
  await p.open('new1');
  await p.keyed();
  assert.ok(p.said.some((s) => /^status: Reconnecting/.test(s)) && p.said.some((s) => /^overlay: Reconnecting/.test(s)), 'the break shown: ' + JSON.stringify(p.said));
  assert.ok(p.said.includes('note: Reconnected to S1'), 'and its end said: ' + JSON.stringify(p.said));
});

test('(5) a kept socket let go before the new one came (the cap): the break is shown, and its end said', async () => {
  const p = page();
  p.ctx.socketDead('no echo', 9000);
  await p.open('new1');
  p.advance(Number(constOf('MBB_KEEP_MS')) + 1);
  assert.ok(p.said.some((s) => /^overlay: Reconnecting/.test(s)), 'the break shown once the kept socket went: ' + JSON.stringify(p.said));
  await p.keyed();
  assert.ok(p.said.includes('note: Reconnected to S1'), 'and its end said: ' + JSON.stringify(p.said));
});

// (6) Why it redialled, said in the new socket's first message (auth, an
// optional field the relay keeps): the relay tells the machine with the old
// socket's close, so its log says why viewers' sockets go (viewerCloseLine).
for (const why of ['no echo', 'back', 'offline']) {
  test(`(6) a socket given up (${why}): the new one's first message says why`, async () => {
    const p = page();
    p.ctx.socketDead(why, 9000);
    await p.open('new1');
    const first = p.sock('new1').sent[0];
    assert.deepEqual({ ...first }, { type: 'auth', why }, 'its first message: ' + JSON.stringify(first));
  });
}

test('(6) control: a dial for no reason given (a first connect) sends auth as before, and a reason is said once', async () => {
  const p = page();
  p.ctx.socketDead('no echo', 9000);
  await p.open('new1');
  p.ctx.openSocket(); // another dial, by the page's other paths
  await p.open('new2');
  assert.deepEqual({ ...p.sock('new2').sent[0] }, { type: 'auth' }, 'no reason carried over to a later dial');
});
