// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// What the terminal says by itself is not typing. xterm hands the page
// (onData) a person's keys and pastes, and also its own answers: a focus
// report (ESC [ I, ESC [ O) when the page gains or loses focus with a program
// that asked for them (?1004h, as Claude Code does), and its answers to a
// program's questions (DA1, a cursor position). Taken as typed, those were
// numbered and kept, and a lost socket with a machine that came back as
// another process (a machine woken) said them in the chip: "16 characters
// may not have been delivered", Send and Discard, on a terminal nobody
// typed in, and Send would have typed stale answers into the program.
//
// The page's own functions run here (lifted from app.js), wired to a stand-in
// xterm the way the page wires the real one: xterm fires onUserInput just
// before onData for a person's key or paste, never for its own answers.
// fixtures/phantom-unsent.json is the case recorded end to end
// (a Playwright rig: the bytes xterm emitted,
// the steps, the chip they made).
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const fixture = JSON.parse(readFileSync(new URL('./fixtures/phantom-unsent.json', import.meta.url), 'utf8'));
// Values from the page's realm (vm) compared as plain data.
const plain = (x) => JSON.parse(JSON.stringify(x));
const unhex = (h) => new TextDecoder().decode(Uint8Array.from(h.match(/../g).map((x) => parseInt(x, 16))));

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

// One page: the session sid, its socket open and live, a handshake (stream 1)
// whose machine numbers input. xterm is a stand-in: key() is a person's key
// (onUserInput, then onData), says() is the terminal's own answer (onData only).
function page(sid = 'AAAA1111') {
  const frames = [];
  const ctx = {
    console, TextEncoder, TextDecoder, Uint8Array, Promise, Date, Math, JSON, btoa, atob, setTimeout, clearTimeout,
    performance: { now: () => Date.now() },
    document: { dispatchEvent() {}, getElementById() { return null; } },
    window: {}, WebSocket: { OPEN: 1 }, Event: class {},
    // The page's state, as declared in app.js.
    sessionId: sid, heldInput: [], heldBytes: 0, heldSince: 0, heldOverflow: false, heldLateTimer: 0,
    heldWake: '', wakeFrameFor: '', wakeSeen: null, wakeGated: [], wakeAwaitPrompt: false, sleepWake: null,
    sleepWakeAsked: '', sleepAskedFor: '', sleepAskTyped: false, inputSerial: 0, liveOrphans: [],
    sendChain: Promise.resolve(), lastSendInputData: null, lastSendInputAt: 0, lastSendInputSerial: 0,
    inputEventSerial: 0, suppressMultiCharUntil: 0, suppressNextDataChunk: null, realBackspacesPending: 0,
    APPLE_MOBILE: false, MOBILE_IME: false, mobileComposing: false, imeCommitting: false, imeField: '', helperTA: null, lastNonMirrorSend: '', lastNonMirrorSendAt: 0,
    typeDiag: null, reholdTries: 0, reholdTimer: 0, bytesSent: 0, termLive: false, termStream: 0, termN: 0,
    termHs: { sid: '', kid: '' }, termLastSt: null, termLastSid: '', rtcTerm: null, viewerId: 'v1', authed: true, cryptoKey: 'K',
    sealState: { stream: 1, numbers: true, inAt: 0 },
    ws: { readyState: 1, send: (s) => frames.push(JSON.parse(s)) },
    INPUT_HOLD_MS: 30000, INPUT_HOLD_BYTES: 65536, TERM_RESEND_MS: 15000, TERM_RESEND_MAX: 256,
    live: true, notes: [],
    // Around the input path, not under test.
    viewOnly: () => false, askIntervene() {}, updateHeldChip() {}, heldWaitSettle() {}, busyWaitEnd() {}, predictLocalEcho() {}, noteKeySent() {},
    termLinkHold: () => false, termProcWaiting: () => false, reholdRetry() {}, sleepWaitsAgent: () => false,
    viewerNote: (s) => ctx.notes.push(s), dbg() {}, liveOrphansFlush() {}, termMergedPieces: () => new Set(),
    encrypt: async (_k, u8) => 'sealed:' + ctx.u8ToBase64(u8),
  };
  let glue = 'function inputLive() { return live; }\nfunction wakeHolds() { return false; }\n';
  for (const n of ['u8ToBase64', 'base64ToU8', 'sendInput', 'holdInput', 'dropHeldInput', 'keepHeldFor', 'flushHeldInput',
    'deliverInput', 'send', 'termNumber', 'termRemember', 'liveLost', 'undeliveredHere', 'typedLedger',
    'typedLedgerTake', 'typedLedgerChanged', 'undeliveredChars', 'undeliveredHasReturn', 'undeliveredWaitsHere', 'queueBehindUndelivered']) glue += need(n) + '\n';
  // Helpers some builds of the page have and others do not (heldIsText: the
  // wake path's): lifted when there.
  for (const n of ['heldIsText']) glue += fnSrc(app, n) + '\n';
  // The page's own wiring of xterm to its input path, whatever it is named:
  // its function if it has one (wireTermInput), else the term.onData line.
  const wire = fnSrc(app, 'wireTermInput');
  if (wire) {
    glue += wire + '\n' + (fnSrc(app, 'sendTermReply') || '') + '\nwireTermInput(term);\n';
  } else {
    const m = app.match(/\n\s*term\.onData\(([A-Za-z_$][\w$]*)\);/);
    assert.ok(m, 'app.js wires term.onData');
    glue += 'term.onData(' + m[1] + ');\n';
  }
  // A swap's kept socket (make before break): none here.
  glue += 'var mbbPrev = null;\n';
  for (const n of ['mbbKeysGo', 'mbbTypeKey', 'mbbLinkAnswered']) glue += fnSrc(app, n) + '\n';
  glue += 'this.lostRestarted = () => liveLost(sealState, true);\n';
  for (const n of ['typedLedger', 'typedLedgerTake', 'undeliveredChars', 'keepHeldFor', 'flushHeldInput']) glue += 'this.' + n + ' = ' + n + ';\n';
  let onData = null, onUser = null;
  // xterm's mouse service, as xterm 5.5 has it: a click, a drag or a wheel
  // turn becomes a report (the cell it was on), handed on as user input
  // (triggerDataEvent(report, true): onUserInput, then onData).
  const coreService = { onUserInput: (f) => { onUser = f; } };
  const coreMouseService = { triggerMouseEvent(report) { if (onUser) onUser(); onData(report); return true; } };
  ctx.term = {
    onData: (f) => { onData = f; }, onBinary() {}, // xterm's legacy mouse reports: not this test's
    _core: { coreService, coreMouseService },
    focus() {}, buffer: { active: { getLine: () => null, baseY: 0, cursorY: 0 } }, rows: 24,
  };
  vm.runInNewContext(glue, ctx);
  ctx.frames = frames;
  ctx.key = (d) => { if (onUser) onUser(); return onData(d); };
  ctx.says = (d) => onData(d);
  ctx.mouse = (report) => ctx.term._core.coreMouseService.triggerMouseEvent(report);
  ctx.settle = async () => { for (let i = 0; i < 5; i++) { await ctx.sendChain; await new Promise((r) => setTimeout(r, 0)); } };
  return ctx;
}
// Bytes as the machine would type them, from the frames the page put on its socket.
const typedOnWire = (p) => plain(p.frames).filter((f) => f.type === 'data').map((f) => {
  assert.match(f.data, /^sealed:/, 'every frame of input is sealed under the session key');
  return new TextDecoder().decode(p.base64ToU8(f.data.slice(7)));
});

test('the recorded case: the terminal\'s own answers, lost with a restarted machine, are never undelivered', async () => {
  const p = page();
  for (const e of fixture.lost.emits) (e.user ? p.key : p.says)(unhex(e.hex));
  await p.settle();
  // The program still gets them while the page is live (it asked; Claude
  // Code waits on DA1), but none is numbered or kept.
  assert.deepEqual(typedOnWire(p), fixture.lost.emits.map((e) => unhex(e.hex)), 'every answer went to the program, once');
  assert.ok(p.frames.every((f) => !f.seq), 'no answer numbered (none kept to send again)');
  p.lostRestarted();
  assert.equal(p.undeliveredChars(), 0, 'no characters said undelivered (the chip said "' + fixture.lost.chip + '")');
  assert.deepEqual(plain(p.typedLedger().undelivered), []);
  assert.equal(p.typedLedgerTake(), '', 'Send has nothing to type');
});

test('answers made while not live are never held, kept or sent later (a late answer is a wrong one)', async () => {
  const p = page();
  p.live = false;
  for (const e of fixture.held.emits) (e.user ? p.key : p.says)(unhex(e.hex));
  await p.settle();
  assert.deepEqual(plain(p.heldInput), [], 'nothing held');
  p.heldSince = Date.now() - 31000; // as if held past INPUT_HOLD_MS
  p.live = true;
  p.flushHeldInput();
  await p.settle();
  assert.equal(p.undeliveredChars(), 0, 'nothing said undelivered (the chip said "' + fixture.held.chip + '")');
  assert.deepEqual(typedOnWire(p), [], 'nothing sent once live again');
});

test('real keys typed and lost with a restarted machine are still undelivered, with Send', async () => {
  const p = page();
  for (const c of 'zk1') p.key(c);
  p.says('\x1b[O'); p.says('\x1b[I'); // focus moved meanwhile
  p.key('\x1b[A'); // an arrow key is ESC [ A, and it is typing
  await p.settle();
  assert.deepEqual(typedOnWire(p), ['z', 'k', '1', '\x1b[O', '\x1b[I', '\x1b[A'], 'all of it reaches the program, sealed, in order');
  assert.deepEqual(plain(p.frames).filter((f) => f.seq).map((f) => f.seq), [1, 2, 3, 4], 'the keys numbered, the answers not');
  p.lostRestarted();
  assert.equal(p.undeliveredChars(), 6, 'z, k, 1 and the arrow (ESC [ A)');
  assert.deepEqual(plain(p.typedLedger().undelivered).map((u) => u.text), ['z', 'k', '1', '\x1b[A']);
  assert.equal(p.typedLedgerTake(), 'zk1\x1b[A', 'Send types the keys, and only them');
});

test('real keys typed while not connected are still held, and kept to send or discard when held too long', async () => {
  const p = page();
  p.live = false;
  p.key('q'); p.says('\x1b[I'); p.key('\x1b[D'); p.key('\r');
  await p.settle();
  assert.deepEqual(plain(p.heldInput).map((h) => h.data), ['q', '\x1b[D', '\r'], 'the keys held in order, not the answer');
  p.heldSince = Date.now() - 31000;
  p.live = true;
  p.flushHeldInput();
  assert.equal(p.typedLedgerTake(), 'q\x1b[D\r');
});

// A click, a drag or a wheel turn in a program that asked for the mouse
// (Claude Code's full screen does) is a report of a cell on the screen as it
// was drawn then: ESC [ < button ; column ; row M (or m on release). Kept as
// typed, a machine that came back as another process said them in the chip
// ("34 characters may not have been delivered" for one click; a scroll is
// dozens), and Send clicked or scrolled whatever was at that cell on the new
// screen. Recorded on a real machine restart mid-typing: a click into the
// terminal, then the keys; the chip counted the click's three reports as
// characters, ahead of the 115 typed.
const click = ['\x1b[<35;85;26M', '\x1b[<0;85;26M', '\x1b[<0;85;26m'];

test('a click lost with a restarted machine is never undelivered, and Send never clicks it again', async () => {
  const p = page();
  for (const r of click) p.mouse(r);
  for (const c of 'HUNT') p.key(c);
  await p.settle();
  assert.deepEqual(typedOnWire(p), [...click, 'H', 'U', 'N', 'T'], 'the click reached the program while live, once, then the keys');
  assert.deepEqual(plain(p.frames).filter((f) => f.seq).map((f) => f.seq), [1, 2, 3, 4], 'the keys numbered, the click not');
  p.lostRestarted();
  assert.equal(p.undeliveredChars(), 4, 'the four keys only (the chip counted the click as 34 characters)');
  assert.deepEqual(plain(p.typedLedger().undelivered).map((u) => u.text), ['H', 'U', 'N', 'T']);
  assert.equal(p.typedLedgerTake(), 'HUNT', 'Send types the keys, never the click');
});

test('a click or a scroll while not connected is never held or sent later', async () => {
  const p = page();
  p.live = false;
  p.mouse('\x1b[<64;40;10M'); p.mouse('\x1b[<64;40;10M'); // a wheel turn, two reports
  p.key('o'); p.key('k');
  p.mouse(click[1]);
  await p.settle();
  assert.deepEqual(plain(p.heldInput).map((h) => h.data), ['o', 'k'], 'the keys held, in order; no mouse report');
  p.live = true;
  p.flushHeldInput();
  await p.settle();
  assert.deepEqual(typedOnWire(p), ['o', 'k'], 'once live: the keys, never the scroll or the click on a screen since redrawn');
});

// In a view-only mode (where the page has one) a click goes the way a key
// goes (a page whose keys ask to take over asks for it too), never dropped
// unsaid as an answer is.
test('a click in a view-only mode goes the way a key does', async () => {
  const run = async (act) => {
    const p = page();
    let asked = 0;
    p.viewOnly = () => true;
    p.TERM_PANE = 'term';
    p.askIntervene = () => { asked++; };
    act(p);
    await p.settle();
    return { asked, sent: p.frames.filter((f) => f.type === 'data').length };
  };
  const byKey = await run((p) => p.key('x'));
  const byClick = await run((p) => p.mouse(click[1]));
  assert.deepEqual(byClick, byKey, 'a click: ' + JSON.stringify(byClick) + ', a key: ' + JSON.stringify(byKey));
});

test('a paste (bracketed) is typing', async () => {
  const p = page();
  p.key('\x1b[200~hello\x1b[201~');
  await p.settle();
  assert.equal(p.frames[0].seq, 1);
});

test('isolation: session A\'s undelivered keys never show, count or send on session B', async () => {
  const p = page('AAAA1111');
  for (const c of 'za7') p.key(c);
  await p.settle();
  p.lostRestarted();
  assert.equal(p.undeliveredChars(), 3, 'in A');
  p.sessionId = 'BBBB2222'; // the page switched to B (connectToSession)
  assert.equal(p.undeliveredChars(), 0, 'B counts none of A\'s');
  assert.deepEqual(plain(p.typedLedger().undelivered), [], 'B lists none of A\'s');
  assert.equal(p.typedLedgerTake(), '', 'Send on B types none of A\'s');
  p.sessionId = 'AAAA1111';
  assert.equal(p.undeliveredChars(), 3, 'A still has them');
  assert.equal(p.typedLedgerTake(), 'za7');
});

test('isolation: keys held for A when the page leaves it are kept for A, never sent on B', async () => {
  const p = page('AAAA1111');
  p.live = false;
  p.key('h'); p.key('i');
  p.keepHeldFor('AAAA1111');
  p.sessionId = 'BBBB2222';
  p.live = true;
  p.flushHeldInput();
  await p.settle();
  assert.deepEqual(typedOnWire(p), [], 'nothing typed on B');
  assert.equal(p.undeliveredChars(), 0);
  p.sessionId = 'AAAA1111';
  assert.equal(p.typedLedgerTake(), 'hi');
});
