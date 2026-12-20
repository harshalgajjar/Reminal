// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A page that connects as the machine's owner (no PIN) on a slow link must
// get its key once the relay's answers come, however late. On a new socket
// the page sends its owner handshake at once (ws.onopen) and waits
// OWNER_TIMEOUT_MS for the answer. When the relay's auth_ok and connected
// themselves come later than that, the wait ends with the agent not yet known
// to be there (agentLive false): the attempt is dropped, to be started again
// by agent_online. But the relay says connected, not agent_online, and a
// socket that already sent a handshake (handshakeSock) does not start
// another. The machine's answer then matches no attempt: no key, nothing
// armed to try again, and the page stays not live (its dot green) for good.
//
// The page's own functions run here (lifted from app.js): startHandshake,
// sendOwnerInit, retryOwnerInit, completeOwner, and its handling of connected
// and own_resp. completeOwnerChecked is a stand-in that keeps its first check
// (no attempt for this answer: nothing installed) and otherwise installs a
// key: the answer's cryptography is not what this is about.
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
const num = (name) => { const m = app.match(new RegExp('\\b' + name + ' = (\\d+)')); assert.ok(m, name + ' is in app.js'); return Number(m[1]); };
// A case of the page's message switch, as app.js has it: from its label to the next label given.
const caseSrc = (from, to) => {
  const a = app.indexOf(from), b = app.indexOf(to, a);
  assert.ok(a > 0 && b > a, from + ' is in app.js');
  return app.slice(a, b);
};
const OWNER_TIMEOUT_MS = num('OWNER_TIMEOUT_MS');

// One page on one socket, its clock and timers, and a relay whose answers
// come `late` ms after the page's handshake left (auth_ok and connected, then
// the machine's answer to each owner handshake, in order). opts: the PIN the
// page has (pin), and its device key read from the browser's store after
// keyMs (keyMs; none at all with noKey).
function page(late, opts = {}) {
  let clock = 1_000_000;
  const timers = [];
  const sent = [];
  const ctx = {
    console, JSON, Math, Number, String, Object, Array, Map, Set, Promise, Uint8Array,
    Date: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f }; timers.push(t); return t; },
    clearTimeout: (t) => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); },
    crypto: { getRandomValues: (a) => { for (let i = 0; i < a.length; i++) a[i] = Math.floor(Math.random() * 256); return a; } },
    WebSocket: { OPEN: 1 },
    sessionId: 'AAAA1111', pinValue: opts.pin || '', observedRTT: 0, cryptoKey: null, agentLive: false, kexInFlight: false,
    ownerAttempts: new Map(), kexAttempts: new Map(), kexExID: '', keyExID: '', ownerTimer: 0, kexTimer: 0,
    ownerSilentTries: 0, ownerBusyTries: 0, handshakeSock: null, ownerCheckingSock: null, keyComing: null, earlyResume: null,
    sealState: null, connMachineKey: '', winStreamsNeedRestart: false, connectedAt: 0, liveIn: '', notReadySince: 0, backoffMs: 1000,
    redialNow: false, fatal: false, flows: 0, wakeScreenFor: '',
    OWNER_TIMEOUT_MS, OWNER_RACE_MS: num('OWNER_RACE_MS'), OWNER_RETRY_MS: num('OWNER_RETRY_MS'), OWNER_SILENT_RETRIES: num('OWNER_SILENT_RETRIES'),
    OWNER_SILENT_WAITS: JSON.parse(app.match(/const OWNER_SILENT_WAITS = (\[[^\]]*\]);/)[1]),
    loadDeviceKeyPair: () => { const k = opts.noKey ? null : { pubRaw: new Uint8Array(32) }; return opts.keyMs ? new Promise((r) => ctx.setTimeout(() => r(k), opts.keyMs)) : Promise.resolve(k); },
    newEphemeralX25519: async () => ({ pub: new Uint8Array(32) }),
    ownerInitSigs: async () => ({ device_sig: 's', frames_sig: 'f' }),
    u8ToBase64: () => 'AA==', dbg() {}, sendEarlyResume() {}, racePinHandshake() {}, setStatus(s) { ctx.status = s; }, ownerPinAsk() {}, mayShowPro: () => false,
    // As the page's: one at a time, and kept until answered (or the socket goes).
    sendKexInit: async () => { if (ctx.cryptoKey || ctx.kexInFlight) return; sent.push('pake_init'); ctx.kexAttempts.set('k' + sent.length, {}); },
    hideSleepWakeScreen() {}, hideOverlay() {}, setBtnDisconnect() {}, renderRecents() {}, keyAskReset() {}, termProcWaitStart: () => false,
    liveLost() {}, termProcGone() {}, termCapsForget() {}, termKeepPeer: () => false, retryWebRTC() {}, orgAwayLook() {},
    startSessionFlow() { ctx.flows++; }, ownerAnswerNote: () => '', setOwnNote() {}, ownerAnswerKind() {}, ownerAnswerId() {}, renderHost() {},
    ownerConnectFailedText: () => 'failed', forgetCachedScreen() {}, recordFromOwnerAnswer: async () => {},
  };
  // The relay socket: an owner handshake is answered `late` ms later, after
  // the relay's own auth_ok and connected (sent when this socket opened).
  ctx.ws = {
    readyState: 1,
    send: (s) => {
      const m = JSON.parse(s);
      sent.push(m.type);
      if (m.type === 'own_init') timers.push({ at: clock + late, f: () => p.deliver({ type: 'own_resp', ex_id: m.ex_id }) });
    },
  };
  ctx.ownerGaveUp = (why) => { ctx.gaveUp = why; ctx.ownerAttempts.clear(); };
  let glue = '';
  for (const n of ['startHandshake', 'sendOwnerInit', 'retryOwnerInit', 'completeOwner']) glue += need(n) + '\n';
  // Helpers and constants some builds of the page have and others do not: lifted when there.
  for (const n of ['ownerWaitEnd', 'ownerWaitMs']) glue += fnSrc(app, n) + '\n';
  for (const n of ['OWNER_ATTEMPTS_KEPT', 'OWNER_SILENT_BACKOFF_MS']) { const m = app.match(new RegExp('\\b' + n + ' = (\\d+)')); if (m) ctx[n] = Number(m[1]); }
  // The stand-in: the first check as completeOwnerChecked has it, then a key.
  glue += 'async function completeOwnerChecked(msg) { const att = ownerAttempts.get(msg.ex_id); if (!att) return false; cryptoKey = "K"; return true; }\n';
  glue += 'async function onMessage(msg) { const msgSock = ws; switch (msg.type) {\n' +
    caseSrc("        case 'connected':", "        case 'unparked':") +
    caseSrc("        case 'own_resp': {", "        case 'pake_busy': {") + '} }\n';
  vm.runInNewContext(glue, ctx);
  const p = {
    ctx, sent,
    queue: Promise.resolve(),
    // Messages are handled one after the other, as the page's socket does.
    deliver(m) { p.queue = p.queue.then(() => ctx.onMessage(m)).catch((e) => { ctx.errs = (ctx.errs || []).concat(String(e)); }); },
    // (A message whose handling waits on a timer of this clock does not hold the clock.)
    async settle() { for (let i = 0; i < 6; i++) { await Promise.race([p.queue, new Promise((r) => setImmediate(r))]); await new Promise((r) => setImmediate(r)); } },
    async advance(ms) {
      const end = clock + ms;
      for (;;) {
        await p.settle();
        timers.sort((a, b) => a.at - b.at);
        const t = timers[0];
        if (!t || t.at > end) break;
        timers.shift(); clock = Math.max(clock, t.at); t.f();
      }
      clock = end;
      await p.settle();
    },
  };
  return p;
}

// The socket opens: its handshake leaves with auth (ws.onopen); the relay's
// connected comes `connectedAt` ms later, and the machine answers each owner
// handshake `late` ms after it left.
async function opened(late, connectedAt) {
  const p = page(late);
  p.ctx.handshakeSock = null;
  await p.ctx.startHandshake();
  p.ctx.setTimeout(() => p.deliver({ type: 'connected' }), connectedAt);
  await p.advance(90000);
  return p;
}

test('control: the machine answers within the owner wait (2 s): the page gets its key', async () => {
  const p = await opened(2000, 1999);
  assert.equal(p.ctx.cryptoKey, 'K', 'keyed');
  assert.equal(p.ctx.agentLive, true);
});

// As recorded end to end (one-way 1500 ms with 7 s holds, a 412-wide page):
// connected in 2.9 s, the machine's answers 4.2 to 14 s after each owner
// handshake. Each wait of OWNER_TIMEOUT_MS ended in a retry that dropped every
// earlier attempt (retryOwnerInit), so each answer came for an attempt already
// dropped; after the last retry the owner path gave up, the socket stayed up
// with no key, and nothing tried again.
test('slow link: the machine answers every owner handshake after the owner wait (6 s): the page still gets its key', async () => {
  const p = await opened(6000, 2900);
  assert.equal(p.ctx.agentLive, true, 'the relay said connected');
  assert.equal(p.ctx.cryptoKey, 'K', 'keyed once an answer comes (sent: ' + p.sent.join(', ') + (p.ctx.gaveUp ? '; gave up: ' + p.ctx.gaveUp : '') + ')');
});

test('slow link: connected itself comes after the owner wait (6 s): the page still gets its key', async () => {
  const p = await opened(6000, 5999);
  assert.equal(p.ctx.agentLive, true, 'the relay said connected');
  assert.equal(p.ctx.cryptoKey, 'K', 'keyed once the answers come (sent: ' + p.sent.join(', ') + ')');
});

test('control: a machine that never answers is never waited for in silence', async () => {
  const p = page(10 ** 9);
  await p.ctx.startHandshake();
  p.deliver({ type: 'connected' });
  await p.advance(120000);
  assert.equal(p.ctx.cryptoKey, null);
  assert.ok(p.ctx.gaveUp || /^Waiting for this machine to confirm this device\. To connect now, enter its PIN\.$/.test(p.ctx.status || ''), 'said: given up, or still waiting (' + p.ctx.status + ')');
});

test('a live socket with no PIN is never given up on: the owner handshake is asked again, less often', async () => {
  const p = page(10 ** 9);
  await p.ctx.startHandshake();
  p.deliver({ type: 'connected' });
  await p.advance(180000);
  const n = p.sent.filter((x) => x === 'own_init').length;
  assert.equal(p.ctx.gaveUp, undefined, 'not given up on while the socket is up');
  assert.ok(n >= 7 && n <= 12, 'asked again, backing off (' + n + ' asks in 3 minutes)');
  assert.ok(p.ctx.ownerAttempts.size <= (p.ctx.OWNER_ATTEMPTS_KEPT || 1), 'the attempts kept are bounded (' + p.ctx.ownerAttempts.size + ')');
});

// The handshake leaves with auth (ws.onopen), and its first step is reading
// this browser's device key from IndexedDB: a few ms. On a near link the
// relay's auth_ok and connected come back sooner than that, while nothing is
// registered yet (no attempt, nothing in flight). Taken for a socket with
// nothing outstanding, connected started a second handshake: two PIN
// handshakes for one connect, each spending one of the relay's per-address
// PIN allowance (10, one back a minute), so a few reloads left a person whose
// PIN had just changed with "This machine is busy" instead of its mismatch.
async function connectedWhileKeyLoads(opts) {
  const p = page(10 ** 9, { keyMs: 5, ...opts });
  p.ctx.handshakeSock = null;
  p.ctx.startHandshake().catch(() => {}); // as ws.onopen: not awaited
  p.ctx.setTimeout(() => p.deliver({ type: 'connected' }), 1);
  await p.advance(3000);
  return p;
}
test('connected while the device key is still read, no key (a PIN join): one PIN handshake', async () => {
  const p = await connectedWhileKeyLoads({ pin: '123456', noKey: true });
  assert.deepEqual(p.sent, ['pake_init'], 'sent: ' + p.sent.join(', '));
});
test('connected while the device key is still read, an owner key and a PIN: one owner handshake', async () => {
  const p = await connectedWhileKeyLoads({ pin: '123456' });
  assert.equal(p.sent.filter((x) => x === 'own_init').length, 1, 'sent: ' + p.sent.join(', '));
});
test('connected while the device key is still read, an owner with no PIN: one owner handshake, still keyed', async () => {
  const p = page(2000, { keyMs: 5 });
  p.ctx.handshakeSock = null;
  p.ctx.startHandshake().catch(() => {});
  p.ctx.setTimeout(() => p.deliver({ type: 'connected' }), 1);
  await p.advance(3000);
  assert.equal(p.sent.filter((x) => x === 'own_init').length, 1, 'sent: ' + p.sent.join(', '));
  assert.equal(p.ctx.cryptoKey, 'K');
});
