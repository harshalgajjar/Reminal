// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// An output entry that comes by both roads, the term channel (WebRTC) and
// the relay, is read once. The relay's copy is a sealed frame whose seq is
// in the clear (and bound into its encryption); when the channel has drawn
// that seq already, the relay's copy is dropped before it is decoded or
// decrypted. On a phone a busy session spent as long opening the relay's
// copies, only to drop them, as drawing the terminal.
//
// Never lost: a road that stalls leaves the other drawing every entry, in
// order, and the stalled road's late copies are dropped unread; a machine
// that restarts its count is drawn from its first entry on.
//
// The page's own code runs here (handleMessage, the sealer, onTermData,
// lifted from app.js) with the browser's real AES-GCM, on a stand-in socket
// and channel; decoding and decryption are counted.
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
// handleMessage has regular expressions in it, which fnSrc does not read:
// it ends at the first closing brace at its own indent.
function handlerSrc() {
  const start = app.indexOf('    async function handleMessage(msg) {');
  assert.ok(start >= 0, 'handleMessage is in app.js');
  const end = app.indexOf('\n    }\n', start);
  assert.ok(end > start, 'handleMessage ends');
  return app.slice(start, end + 6);
}
// A top-level const of app.js, as it is written there (up to its `;`).
function constSrc(name, required = true) {
  const start = app.indexOf('\n    const ' + name + ' = ');
  if (start < 0) { assert.ok(!required, name + ' is in app.js'); return ''; }
  const end = app.indexOf(';\n', start);
  return app.slice(start + 1, end + 1).replace(/^\s*const /, 'var ');
}

const enc = new TextEncoder(), dec = new TextDecoder();
const b64 = (u) => Buffer.from(u).toString('base64');

async function page() {
  const drawn = [];
  const count = { b64: 0, decrypt: 0 };
  const subtle = {
    decrypt: (...a) => { count.decrypt++; return crypto.subtle.decrypt(...a); },
    encrypt: (...a) => crypto.subtle.encrypt(...a),
  };
  const sock = { readyState: 1, send() {} };
  const ch = { readyState: 'open', send() {} };
  const a2v = await crypto.subtle.importKey('raw', crypto.getRandomValues(new Uint8Array(32)), { name: 'AES-GCM' }, false, ['encrypt', 'decrypt']);
  // The page's own Promise (the context's), not this file's: a promise from
  // another realm is awaited a few turns later than the page's own, which
  // is not the order a browser runs the page's frames in.
  const ctx = {
    console, Uint8Array, ArrayBuffer, DataView, Math, JSON, Map, Set, WeakSet, Array, Number, String, Object, BigInt, Error,
    TextEncoder, TextDecoder, atob, btoa,
    crypto: { subtle, getRandomValues: (u) => crypto.getRandomValues(u) },
    Date: { now: () => 1_000_000 },
    setTimeout: () => 0, clearTimeout() {},
    WebSocket: { OPEN: 1 },
    DEBUG: false, typeDiag: null, ws: sock, keyComing: null, sealKept: null, unparkProbe: null, resumeHold: null,
    cryptoKey: 'session key', sealState: { a2v, v2a: a2v, stream: 7, inLast: 0, outCtr: 0 },
    rtcTerm: ch, termCaps: { sid: 'S' }, sessionId: 'S',
    lastSeq: 10, termSeq: 0, wsDataStarted: 0, awaitingSnapshotUntil: 0,
    snapAsm: null, snapLive: null, bytesReceived: 0,
    dbg() {}, keepForSnapshot() {}, snapshotPaint: (b) => b, warmFailed() {},
    enqueueData: (b) => drawn.push(dec.decode(b)),
  };
  let glue = '';
  for (const n of ['utf8', 'openedFrames', 'UNSEALED', 'sealable']) glue += constSrc(n) + '\n';
  glue += constSrc('SEAL_SKIPPED', false) + '\n';
  for (const n of ['base64ToU8', 'concatBytes', 'u32be', 'u64be', 'frameAAD', 'openedFrame', 'decrypt', 'makeSealer',
    'frameSeqRestart', 'hasWipeSignature', 'drawEntry', 'resumeHoldTake', 'resumeHoldEnd', 'onTermData']) glue += need(n) + '\n';
  glue += fnSrc(app, 'relayCopyDrawn') + '\n'; // the fix's (absent from a page without it)
  for (const n of ['sessionSealer', 'unsealIn']) glue += constSrc(n) + '\n';
  glue += handlerSrc() + '\n';
  // A socket kept through a make-before-break swap, with its own sealer.
  glue += constSrc('MBB_KEEP_MS') + '\nvar mbbPrev = null, switchingTo = null;\n';
  // mbbKeep records the kept connection's handshake state into prev (so it can
  // be itself again if it answers first); these globals were added by the
  // swap/hedge work after this test was first written. Declare them so the
  // extracted mbbKeep can read them; their values do not affect what this test
  // checks (the kept frame is opened, not skipped; the new socket unmoved).
  glue += 'var keyByPin = false, iOwnThisMachine = false, connMachineKey = "", keyExID = "", hedgeSince = 0;\n';
  for (const n of ['mbbKeep', 'mbbDrop', 'mbbOnMessage', 'mbbLive', 'mbbKeysGo', 'mbbTypeKey', 'mbbLinkAnswered', 'mbbCanRevert', 'mbbRevert']) glue += need(n) + '\n';
  // Every decode counted.
  glue += 'var __b64 = base64ToU8; base64ToU8 = function (s) { __count.b64++; return __b64(s); };\n';
  ctx.__count = count;
  vm.runInNewContext(glue, ctx);

  // The machine: each entry goes to the relay sealed (internal/crypto/frames.go:
  // agent to viewer, its counter and seq in the clear and bound in) and on
  // the term channel as {seq, data}.
  let ctr = 0;
  const pending = [];
  const text = (seq) => 'e' + seq + ' ';
  async function sealed(seq) {
    const c = ++ctr;
    const nonce = crypto.getRandomValues(new Uint8Array(12));
    const aad = ctx.frameAAD(1, 'data', 0, c, seq);
    const ct = new Uint8Array(await crypto.subtle.encrypt({ name: 'AES-GCM', iv: nonce, additionalData: aad }, a2v,
      new Uint8Array([1, ...enc.encode(text(seq))])));
    return { type: 'sealed', inner: 'data', stream: 7, ctr: c, seq, data: b64(new Uint8Array([...nonce, ...ct])) };
  }
  return {
    ctx, drawn, count, ch,
    // Sealed ahead of time, so the count below is the page's alone.
    async seal(from, to) { const out = []; for (let s = from; s <= to; s++) out.push(await sealed(s)); return out; },
    // The relay socket's onmessage: each frame handled as it comes, not
    // waiting for the one before (wireSocket).
    relay(frames) { for (const f of frames) pending.push(ctx.handleMessage(f)); },
    rtc(from, to) { for (let s = from; s <= to; s++) ctx.onTermData({ seq: s, data: b64(enc.encode(text(s))) }, ch); },
    async settle() { while (pending.length) await pending.shift(); },
    text: () => drawn.join(''),
  };
}
const run = (from, to) => { let s = ''; for (let i = from; i <= to; i++) s += 'e' + i + ' '; return s; };

test('(1) an entry the channel brought first: the relay copy is neither decoded nor decrypted, and drawn once', async () => {
  const p = await page();
  const frames = await p.seal(11, 30);
  for (let s = 11; s <= 30; s++) { p.rtc(s, s); p.relay([frames[s - 11]]); }
  await p.settle();
  assert.equal(p.text(), run(11, 30), 'each entry drawn once, in order');
  assert.equal(p.count.decrypt, 0, 'no relay copy decrypted (decrypted ' + p.count.decrypt + ')');
  assert.equal(p.count.b64, 20, 'only the channel copies decoded (decoded ' + p.count.b64 + ')');
});

test('control: an entry the relay brought first is drawn once; the channel copy is not decoded', async () => {
  const p = await page();
  const frames = await p.seal(11, 30);
  for (let s = 11; s <= 30; s++) { p.relay([frames[s - 11]]); await p.settle(); p.rtc(s, s); }
  assert.equal(p.text(), run(11, 30));
  assert.equal(p.count.decrypt, 20, 'each relay copy opened once');
  assert.equal(p.count.b64, 20, 'no channel copy decoded');
});

test('(2) the channel stalls mid-stream: the relay draws on, the channel\'s late copies are dropped unread', async () => {
  const p = await page();
  const frames = await p.seal(11, 40);
  const at = (s) => frames[s - 11];
  for (let s = 11; s <= 15; s++) { p.rtc(s, s); p.relay([at(s)]); }
  await p.settle();
  p.relay(frames.slice(5, 15)); // 16..25 on the relay alone
  await p.settle();
  assert.equal(p.text(), run(11, 25), 'the relay carried on');
  const before = { ...p.count };
  p.rtc(16, 25); // the channel comes back with what it held
  assert.equal(p.count.b64, before.b64, 'its late copies were not decoded');
  for (let s = 26; s <= 40; s++) { p.rtc(s, s); p.relay([at(s)]); }
  await p.settle();
  assert.equal(p.text(), run(11, 40), 'every entry drawn exactly once, in order');
  assert.equal(p.count.decrypt, 10, 'only the entries the channel missed were decrypted (decrypted ' + p.count.decrypt + ')');
});

test('(3) the relay stalls: the channel draws on, the relay\'s late copies are dropped unopened', async () => {
  const p = await page();
  const frames = await p.seal(11, 40);
  const at = (s) => frames[s - 11];
  for (let s = 11; s <= 15; s++) { p.relay([at(s)]); await p.settle(); p.rtc(s, s); }
  p.rtc(16, 25); // the channel alone
  assert.equal(p.text(), run(11, 25), 'the channel carried on');
  const before = { ...p.count };
  p.relay(frames.slice(5, 15)); // the relay comes back with what it held
  await p.settle();
  assert.equal(p.count.decrypt, before.decrypt, 'its late copies were not decrypted');
  assert.equal(p.count.b64, before.b64, 'nor decoded');
  for (let s = 26; s <= 40; s++) { p.relay([at(s)]); await p.settle(); p.rtc(s, s); }
  assert.equal(p.text(), run(11, 40), 'every entry drawn exactly once, in order');
  assert.equal(p.count.decrypt, 20, 'only the entries the relay brought first were decrypted (decrypted ' + p.count.decrypt + ')');
});

test('(4) a machine that restarts its count: its new entries are all drawn, though they come before the first is opened', async () => {
  const p = await page();
  const old = await p.seal(11, 60);
  for (let s = 11; s <= 60; s++) { p.rtc(s, s); p.relay([old[s - 11]]); }
  await p.settle();
  assert.equal(p.ctx.termSeq, 60);
  // The machine restarts in place: its channel goes, and its entries count
  // from 1 again, every one under the channel's last. They come back to
  // back, each handled as it arrives.
  p.ctx.rtcTerm = null;
  const fresh = await p.seal(1, 12);
  p.relay(fresh);
  await p.settle();
  assert.equal(p.text(), run(11, 60) + run(1, 12), 'the new count drawn from its first entry, none dropped');
  assert.equal(p.ctx.termSeq, 0, 'the channel\'s count reset with it');
});

test('(4) a new handshake (its stream and counts new): entries under the old channel count are drawn', async () => {
  const p = await page();
  const old = await p.seal(11, 30);
  for (let s = 11; s <= 30; s++) { p.rtc(s, s); p.relay([old[s - 11]]); }
  await p.settle();
  // What a new handshake does to the counts (openSocket's reset), and its
  // own seal state; then its replay from the start.
  Object.assign(p.ctx, { lastSeq: 0, wsDataStarted: 0, termSeq: 0 });
  const st = p.ctx.sealState; p.ctx.sealState = { ...st, inLast: 0 };
  p.relay(await p.seal(1, 5));
  await p.settle();
  assert.equal(p.text(), run(11, 30) + run(1, 5));
});

test('a frame whose clear seq was changed is dropped either way, and holds nothing up', async () => {
  const p = await page();
  const frames = await p.seal(11, 20);
  p.rtc(11, 15);
  // Its seq made to look drawn: skipped unread (it would not have opened).
  p.relay([{ ...frames[5], seq: 12 }]); // entry 16, relabelled
  await p.settle();
  assert.equal(p.ctx.sealState.inLast, 0, 'a skipped frame moves no counter');
  p.relay(frames.slice(5)); // the genuine 16..20
  await p.settle();
  assert.equal(p.text(), run(11, 20));
});

test('a socket kept through a make-before-break swap opens with its own sealer, never skipped', async () => {
  const p = await page();
  const frames = await p.seal(11, 31);
  p.rtc(11, 30); // the channel drew to 30
  const kept = { readyState: 1, close() {} };
  p.ctx.mbbKeep(kept);
  const prev = p.ctx.mbbPrev;
  assert.ok(prev, 'the socket is kept');
  // An entry the channel drew: the new socket's rule would drop it unread,
  // but open skips only when it is given a skip, and prev.open gives none.
  const old = frames[25 - 11];
  assert.equal(p.ctx.relayCopyDrawn(old), true, 'the dedupe would call it drawn');
  const opened = await prev.open(old);
  assert.notEqual(opened, p.ctx.SEAL_SKIPPED, 'not skipped');
  assert.equal(opened && opened.type, 'data', 'opened');
  assert.equal(opened.seq, 25);
  assert.equal(p.count.decrypt, 1, 'decrypted under the kept socket\'s key');
  // The session's own sealer, asked with no skip, opens such a frame too.
  const direct = await p.ctx.sessionSealer.open(frames[26 - 11]);
  assert.equal(direct && direct.type, 'data', 'open without a skip opens');
  // The kept socket's counter is its own: what it opens is delivered and
  // moves nothing of the new socket's.
  const inLast = p.ctx.sealState.inLast;
  kept.onmessage({ data: JSON.stringify(frames[31 - 11]) });
  await prev.chain;
  assert.equal(p.text(), run(11, 31), 'its new entry delivered, once, in order');
  assert.equal(p.ctx.sealState.inLast, inLast, 'the new socket\'s counter unmoved');
  p.ctx.mbbDrop();
});

test('not on a socket just unparked: its frames are opened, the proof its key still works', async () => {
  const p = await page();
  const frames = await p.seal(11, 15);
  p.rtc(11, 15);
  p.ctx.unparkProbe = p.ctx.ws;
  p.relay([frames[0]]);
  await p.settle();
  assert.equal(p.count.decrypt, 1, 'opened');
  assert.equal(p.ctx.unparkProbe, null, 'the probe answered');
  assert.equal(p.text(), run(11, 15));
});
