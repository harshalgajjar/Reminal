// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// An owner's redial spends none of the machine's PIN handshakes.
//
// An owner connects with own_init, which the relay passes on without
// counting. With a PIN in hand as well (a PIN link to a machine this browser
// owns), the page sent the PIN handshake alongside (racePinHandshake) once
// the owner answer was later than max(300 ms, two round trips): on a phone's
// slow link, on every redial. Each spent one of the relay's PIN handshakes
// for the address (10, then one a minute) and of the machine's (8, one back
// every 10 s); a page that redials more often (a hedged redial) would run
// them out. Now, on a session this page last keyed as its owner, the PIN
// waits for the owner's whole wait (ownerWaitMs) before it goes alongside.
// Controls: a session never keyed as an owner here races the PIN as before.
//
// The page's own functions run here (lifted from app.js) on a clock of the
// test's own.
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
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '{') depth++;
    else if (ch === '}' && --depth === 0) return src.slice(start, i + 1);
  }
  throw new Error(name + ': no end');
}
const need = (name) => { const s = fnSrc(app, name); assert.ok(s, name + ' is in app.js'); return s; };
const num = (name) => { const m = app.match(new RegExp('\\b' + name + ' = (\\d+)')); assert.ok(m, name + ' is in app.js'); return Number(m[1]); };

function page({ ownerBefore }) {
  let clock = 0, tid = 0;
  const timers = [];
  const pins = [];
  const sock = { readyState: 1, sent: [], send(t) { sock.sent.push(JSON.parse(t)); } };
  const noop = () => {};
  const ctx = {
    console, Math, JSON, Map, Set, Uint8Array, Array,
    Date: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f, id: ++tid }; timers.push(t); return t.id; },
    clearTimeout: (id) => { const i = timers.findIndex((t) => t.id === id); if (i >= 0) timers.splice(i, 1); },
    WebSocket: { OPEN: 1 },
    crypto: { getRandomValues: (a) => a.fill(7) },
    ws: sock, handshakeSock: sock, cryptoKey: null, kexInFlight: false, kexAttempts: new Map(), keyComing: null,
    ownerAttempts: new Map(), ownerTimer: 0, observedRTT: 400, pinValue: '123456', sessionId: 'S1',
    ownerKeyedSid: ownerBefore ? 'S1' : '',
    OWNER_RACE_MS: num('OWNER_RACE_MS'), OWNER_TIMEOUT_MS: num('OWNER_TIMEOUT_MS'), OWNER_ATTEMPTS_KEPT: num('OWNER_ATTEMPTS_KEPT'),
    loadDeviceKeyPair: async () => ({ pubRaw: new Uint8Array(32) }),
    newEphemeralX25519: async () => ({ pub: new Uint8Array(32) }),
    ownerInitSigs: async () => ({ device_sig: 's', frames_sig: 'f' }),
    u8ToBase64: () => 'AA', dbg: noop, sendEarlyResume: noop, ownerWaitEnd: noop,
    sendKexInit: async () => { pins.push(clock); },
  };
  vm.createContext(ctx);
  vm.runInContext(['sendOwnerInit', 'racePinHandshake', 'ownerWaitMs'].map(need).join('\n'), ctx);
  return {
    ctx, pins, sock,
    async advance(ms) {
      const end = clock + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at || a.id - b.id);
        const t = timers[0];
        if (!t || t.at > end) break;
        timers.shift(); clock = t.at; await t.f();
      }
      clock = end;
    },
  };
}

test('a redial of a session last keyed as its owner: no PIN handshake while the owner answer is on its way', async () => {
  const p = page({ ownerBefore: true });
  await p.ctx.sendOwnerInit();
  assert.equal(p.sock.sent[0].type, 'own_init');
  await p.advance(2500); // the owner answer late on a slow link (past 300 ms and two round trips)
  assert.deepEqual(p.pins, [], 'a PIN handshake spent on an owner\'s redial');
  await p.advance(10000);
  assert.ok(p.pins.length <= 1, 'at most once, and only after the owner\'s whole wait');
  if (p.pins.length) assert.ok(p.pins[0] >= p.ctx.ownerWaitMs(), 'the PIN only once the owner\'s wait is over: ' + p.pins[0]);
});

test('control: a session never keyed as an owner here races the PIN as before', async () => {
  const p = page({ ownerBefore: false });
  await p.ctx.sendOwnerInit();
  await p.advance(2500);
  assert.equal(p.pins.length, 1, 'the PIN handshake alongside');
  assert.ok(p.pins[0] <= Math.max(p.ctx.OWNER_RACE_MS, 2 * 400 + 100), 'at the race\'s time: ' + p.pins[0]);
});

test('an owner\'s handshake marks the session as keyed by its owner; a PIN\'s clears it', () => {
  const own = app.indexOf("dbg('✓ owner handshake complete");
  const pin = app.indexOf("dbg('✓ handshake complete");
  assert.ok(own > 0 && pin > 0);
  assert.match(app.slice(own, own + 4000), /ownerKeyedSid = sessionId/, 'set on an owner\'s key');
  assert.match(app.slice(pin, pin + 2000), /ownerKeyedSid = ''/, 'cleared on a PIN\'s key');
});
