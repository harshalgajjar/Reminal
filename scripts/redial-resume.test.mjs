// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A page that dials again resumes from the last entry it drew, and what
// came in between is drawn: never skipped.
//
// A socket given up on a slow link (socketDead) is replaced by a new one,
// which asks the machine to resume from the page's last seq. The machine has
// one stream to the relay for every viewer: output it sent before the resume
// reached it (to the socket given up, which the relay may not yet know is
// gone, or to another viewer) comes on the new socket too, AHEAD of the
// replay. Drawn as it came, it moved the page's last seq past the replay,
// and every replayed entry was then dropped as already drawn: the output in
// between never reached the screen.
//
// The page's own data handler runs here (handleMessage and sendResume,
// lifted from app.js) on a stand-in socket and a stand-in key.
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
// handleMessage is long and has regular expressions in it, which fnSrc does
// not read: it ends at the first closing brace at its own indent.
function handlerSrc() {
  const start = app.indexOf('    async function handleMessage(msg) {');
  assert.ok(start >= 0, 'handleMessage is in app.js');
  const end = app.indexOf('\n    }\n', start);
  assert.ok(end > start, 'handleMessage ends');
  return app.slice(start, end + 6);
}

const WIPE = '\x1b[2J\x1b[3J';
const enc = new TextEncoder(), dec = new TextDecoder();

function page(last) {
  let clock = 1_000_000;
  const timers = [];
  const drawn = [];
  const sent = [];
  const sock = { readyState: 1, send: (t) => sent.push(JSON.parse(t)) };
  const ctx = {
    console, Uint8Array, Promise, Math, JSON, Map, Set, Array, Number, String, Object,
    Date: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f }; timers.push(t); return t; },
    clearTimeout: (t) => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); },
    WebSocket: { OPEN: 1 },
    DecompressionStream: undefined,
    DEBUG: false, ownsTerminal: true, viewerId: 'v1', snapPartsOff: false,
    ws: sock, cryptoKey: 'K', keyComing: null, sealKept: null, sealState: null, typeDiag: null,
    lastSeq: last, termSeq: 0, wsDataStarted: 0, awaitingSnapshotUntil: 0,
    snapAsm: null, snapLive: null, bytesReceived: 0,
    sealable: () => true, dbg() {}, keepForSnapshot() {},
    snapshotPaint: (b) => b,
    enqueueData: (b) => drawn.push(dec.decode(b)),
    decrypt: async (_k, d) => { if (!d) throw new Error('nothing to open'); return enc.encode(d); },
  };
  let glue = 'var RESUME_HOLD_MS = ' + ((app.match(/RESUME_HOLD_MS = (\d+)/) || [])[1] || 0) + ';\nvar resumeHold = null;\n';
  glue += handlerSrc() + '\n';
  for (const n of ['sendResume','snapPartsOK', 'frameSeqRestart', 'relayCopyDrawn', 'hasWipeSignature']) glue += need(n) + '\n';
  // What a page with the fix has (absent from one without it).
  for (const n of ['resumeHoldStart', 'resumeHoldEnd', 'resumeHoldTake', 'resumeHoldRelease', 'drawEntry']) glue += fnSrc(app, n) + '\n';
  vm.runInNewContext(glue, ctx);
  return {
    ctx, drawn, sent,
    // An output entry as the relay brings it: text, or none (a resize the
    // machine records in its output carries nothing to draw).
    async entry(seq, text) { await ctx.handleMessage(text == null ? { type: 'data', seq } : { type: 'data', seq, data: text }); },
    async entries(from, to) { for (let s = from; s <= to; s++) await this.entry(s, 'e' + s + ' '); },
    advance(ms) {
      const end = clock + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at);
        const t = timers[0];
        if (!t || t.at > end) break;
        timers.shift(); clock = Math.max(clock, t.at); t.f();
      }
      clock = end;
    },
    text() { return drawn.join(''); },
  };
}
const run = (from, to) => { let s = ''; for (let i = from; i <= to; i++) s += 'e' + i + ' '; return s; };

test('the recorded case: output that overtook the replay does not make the page skip what came in between', async () => {
  // The page drew through 10; the machine sent 11..15 to the socket given
  // up, and 16..17 come on the new one before the replay of 11..17.
  const p = page(10);
  p.ctx.sendResume();
  assert.equal(p.sent[0].type, 'resume');
  assert.equal(p.sent[0].from_seq, 10, 'resumed from the last seq drawn');
  await p.entries(16, 17);
  await p.entries(11, 17);
  await p.entry(18, 'e18 ');
  assert.equal(p.text(), run(11, 18), 'every entry after 10 drawn once, in order (drawn: ' + JSON.stringify(p.text()) + ')');
  assert.equal(p.ctx.lastSeq, 18);
});

test('an entry with nothing to draw in the replay holds nothing up', async () => {
  const p = page(10);
  p.ctx.sendResume();
  await p.entries(16, 17);
  await p.entries(11, 12);
  await p.entry(13, null);
  await p.entries(14, 17);
  await p.entry(18, 'e18 ');
  assert.equal(p.text(), run(11, 12) + run(14, 18));
});

test('control: a replay that comes first is drawn in order, and the output after it', async () => {
  const p = page(10);
  p.ctx.sendResume();
  await p.entries(11, 15);
  await p.entries(16, 18);
  assert.equal(p.text(), run(11, 18));
});

test('control: a resume answered with the whole screen (the entries were gone): the screen, then what follows it', async () => {
  const p = page(10);
  p.ctx.sendResume();
  await p.entries(16, 17);
  await p.entry(40, WIPE + 'screen ');
  await p.entry(41, 'e41 ');
  assert.ok(p.text().endsWith(WIPE + 'screen e41 '), 'the screen, then 41 (drawn: ' + JSON.stringify(p.text()) + ')');
  assert.equal(p.ctx.lastSeq, 41);
});

test('control: a resume never answered leaves the output drawn as it came, in time', async () => {
  const p = page(10);
  p.ctx.sendResume();
  await p.entries(16, 17);
  p.advance(10_000);
  await p.entry(18, 'e18 ');
  assert.equal(p.text(), run(16, 18));
});

test('control: a page that has drawn nothing is not held (the whole screen comes)', async () => {
  const p = page(0);
  p.ctx.sendResume();
  assert.equal(p.sent[0].from_seq, 0);
  await p.entry(5, 'e5 ');
  assert.equal(p.text(), 'e5 ');
});
