// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The browser's 'online' event asks the open socket before it gives it up.
//
// A phone fires 'online' often (its network blinks, a tower hands over),
// while its session socket stays up. The page took every 'online' as a new
// network (linkNewNetwork) and gave the open socket up at once: a swap, with
// keys held while the new one was made, several times an hour for nothing.
// Now 'online' probes an open socket (probeSocket 'back', as fastReconnect
// does): one that answers is kept, with no swap and no dial; one silent past
// the probe's deadline is given up as before. With no socket open, it dials
// at once, as before. Only another kind of network (navigator.connection's
// type changing: wifi to cell) still swaps at once.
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
const constOf = (name) => (app.match(new RegExp(name + ' = (\\d+)')) || [])[1] || '0';

// What the session's link does on 'online': the handler bound next to its 'offline' one.
const onlineM = app.match(/window\.addEventListener\('online', (\w+)\);\s*\n\s*window\.addEventListener\('offline', linkOffline\);/);
// What it does on a change of network kind (navigator.connection's 'change').
const changeM = app.match(/nc\.addEventListener\('change', (\(\) => (?:\{[\s\S]*?\n\s*\}|[^\n]*?))\);/);

const PAGE = ['relayPing', 'socketDead', 'openSocket', 'wireSocket', 'linkOffline', 'linkNewNetwork', 'linkTypeChanged', 'fastReconnect', 'probeSocket',
  'probeDeadline', 'directCarries', 'noteInbound', 'linkNote', 'cancelDial'];
// Helpers some builds of the page have and others do not: lifted when there.
const OPTIONAL_PAGE = ['silenceOver'];
const MBB = ['mbbKeep', 'mbbDrop', 'mbbOnMessage', 'mbbCanRevert', 'mbbRevert'];

function page() {
  let clock = 1_000_000, tid = 0;
  const timers = [];
  const log = [];
  const socks = [];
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
    console, Uint8Array, Promise, Math, JSON, Map, Set, Array, Number, String, Object,
    Date: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f, id: ++tid }; timers.push(t); return t.id; },
    clearTimeout: (id) => { const i = timers.findIndex((t) => t.id === id || t === id); if (i >= 0) timers.splice(i, 1); },
    WebSocket: WebSocketStandIn,
    window: {}, ws: old, authed: true, agentLive: true, cryptoKey: 'K1', sealState: null, sealKept: null,
    kexAttempts: new Set(), kexExID: '', kexInFlight: false, ownerAttempts: new Set(), ownerTimer: 0,
    keyByPin: false, connMachineKey: '', iOwnThisMachine: false, rtcRetryAt: 0, pakeBusyTries: 0,
    sessionId: 'S1', switchingTo: '', manualClose: false, fatal: false, helloShown: true,
    reconnectMessagePending: false, winStreamsNeedRestart: false, backoffMs: 1000, reconnectTimer: null, dialTimer: null,
    DIAL_TIMEOUT_MS: 1e9, lastDialMs: 0, observedRTT: 0, lastPingAt: 0,
    probe: null, echoWatch: 0, unechoed: 0, silence: null, nextDialWhy: '', hedgeSince: 0, lastInAt: 0, setBtnDisconnect: () => {}, keyExID: '', liveOrphans: [], typedLedgerChanged: () => {}, wsRtt: 0, rtcTerm: null, termInAt: 0,
    linkRtts: [], linkStalls: [], notShownTimer: 0, linkType: 'wifi',
    lastSeq: 10, snapAsm: null, snapLive: null, snapPartsOff: false, mbbPrev: null, resumeHold: null,
    dbg: noop, diag: noop, liveLost: noop, busyWaitEnd: noop, busyWait: null, viewerNote: noop, cancelReconnect() { ctx.reconnectTimer = null; },
    orgAwaySyncWatch: noop, keyAskReset: noop, holdOwnWarning: noop, isOwnedMachine: () => Promise.resolve(false),
    termKeepPeer: () => false, teardownWebRTC: noop, setStatus: noop, showOverlay: noop, hideOverlay: noop, setBtnBusy: noop,
    setBtnConnect: noop, connectBtn: { classList: { add: noop } }, moveOwnCheckOn: noop, relayURL: () => 'wss://relay',
    sessionSend: (raw, t) => raw(t), sessionSealer: { send: (raw, t) => raw(t) }, startHandshake: async () => {},
    handleMessage: async () => {}, resumeHoldEnd: noop, chipRefreshThrottled: noop, linkDeadAfter: () => 8000,
    scheduleReconnect() { ctx.openSocket(); },
    makeSealer: () => ({ open: async () => null, send: noop }),
  };
  let glue = 'var RELAY_SILENT_MAX = ' + constOf('RELAY_SILENT_MAX') + ', LINK_SAMPLES = ' + constOf('LINK_SAMPLES') +
    ', LINK_SAMPLE_CAP_MS = ' + constOf('LINK_SAMPLE_CAP_MS') + ', MBB_KEEP_MS = ' + constOf('MBB_KEEP_MS') + ';\n';
  for (const n of PAGE) glue += need(n) + '\n';
  for (const n of MBB) glue += fnSrc(app, n) + '\n';
  for (const n of OPTIONAL_PAGE) glue += fnSrc(app, n) + '\n';
  for (const n of ['mbbLive', 'mbbKeysGo', 'mbbTypeKey', 'mbbLinkAnswered']) glue += fnSrc(app, n) + '\n';
  assert.ok(onlineM, "the session link's 'online' handler is in app.js");
  assert.ok(changeM, "the session link's network-kind change handler is in app.js");
  glue += 'var onOnline = ' + onlineM[1] + ';\nvar nc = { type: "wifi" };\nvar onKindChange = ' + changeM[1] + ';\n';
  vm.createContext(ctx);
  vm.runInContext(glue, ctx);
  const p = {
    ctx, log, old,
    pings: (s) => s.sent.filter((m) => m.type === 'ping').length,
    // Something comes back on a socket (its onmessage: noteInbound first).
    answer(s) { ctx.noteInbound(s); },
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
  };
  return p;
}

test("'online' with an open socket that answers: no swap, no dial", async () => {
  const p = page();
  p.ctx.onOnline();
  assert.equal(p.pings(p.old), 1, 'the open socket is asked (a ping)');
  assert.deepEqual(p.log, [], 'nothing dialled, nothing closed at once: ' + JSON.stringify(p.log));
  p.advance(200);
  p.answer(p.old);
  p.advance(60000);
  assert.deepEqual(p.log, [], 'an answering socket is kept: ' + JSON.stringify(p.log));
  assert.equal(p.ctx.ws, p.old, 'still the page\'s socket');
});

test("control: 'online' with an open socket that stays silent: given up after the probe's deadline", async () => {
  const p = page();
  p.ctx.onOnline();
  assert.deepEqual(p.log, [], 'not at once');
  const deadline = p.ctx.probeDeadline(true);
  p.advance(deadline - 1);
  assert.deepEqual(p.log, [], 'not before the deadline');
  p.advance(2);
  assert.equal(p.log[0], 'dial new1', 'given up and dialled again: ' + JSON.stringify(p.log));
  assert.notEqual(p.ctx.ws, p.old);
});

test("control: 'online' with no socket open dials at once", async () => {
  const p = page();
  p.old.readyState = 3;
  p.ctx.ws = null;
  p.ctx.onOnline();
  assert.deepEqual(p.log, ['dial new1']);
});

// Another kind of network (wifi to cell; on Android a type flap, cellular,
// none, cellular) is asked first too: it swapped at once, once per flap,
// while the socket lived on (the owner's ruling: as 3.2.66, which swapped on
// none of these words; the probe still finds a socket really gone).
test('another kind of network (wifi to cell): asked first; an answering socket is kept', async () => {
  const p = page();
  p.ctx.nc.type = 'cellular';
  p.ctx.onKindChange();
  assert.equal(p.ctx.linkType, 'cellular');
  assert.equal(p.pings(p.old), 1, 'asked');
  assert.deepEqual(p.log, [], 'not swapped at once: ' + JSON.stringify(p.log));
  p.advance(200);
  p.answer(p.old);
  p.advance(60000);
  assert.deepEqual(p.log, [], 'kept: ' + JSON.stringify(p.log));
});

test('control: another kind of network, the socket silent: given up after the probe\'s deadline', async () => {
  const p = page();
  p.ctx.nc.type = 'cellular';
  p.ctx.onKindChange();
  p.advance(p.ctx.probeDeadline(true) + 1);
  assert.equal(p.log[0], 'dial new1', 'given up and dialled again: ' + JSON.stringify(p.log));
});
