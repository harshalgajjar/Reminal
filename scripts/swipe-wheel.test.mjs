// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A one-finger swipe on a phone, in a terminal whose full-screen program has
// mouse reporting on (a full-screen agent CLI, vim with mouse=a, htop, less
// --mouse), is that program's wheel: one wheel report per three rows the
// finger travels, at the cell under the finger, in the encoding the program
// asked for (SGR, ?1006, or the legacy X10/normal one), so the program
// scrolls its own view. With mouse reporting off, the swipe scrolls the
// terminal's scrollback as it always has, and nothing is sent.
//
// The page's touch handlers run here, lifted from app.js, against a real
// xterm.js core (the page's vendored build, loaded with no DOM): xterm's own
// mouse service encodes the reports, and the page's own wiring
// (wireTermInput) carries them to the session. Only the screen geometry is a
// stand-in: a 40x40 grid of 10x20 px cells at the page's origin.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const xterm = readFileSync(new URL('../internal/client/web/vendor/xterm-5.5.0.min.js', import.meta.url), 'utf8');

function fnSrc(src, name) {
  const start = src.indexOf('function ' + name + '(');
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
// The touch gesture block: from the long-press constants to the listeners'
// binding (its handlers, the scroll router, the wheel pacing, the glide).
function touchBlock() {
  const from = app.indexOf('const LP_MS = 650');
  const to = app.indexOf('// Bind to the wrapper so we catch touches');
  assert.ok(from > 0 && to > from, 'the touch gesture block is in app.js');
  return app.slice(from, to);
}

// The page's main-screen pointer guard (it keeps a program on the main
// screen from taking the pointer, and gives a full-screen one its mouse
// reporting back), as the page runs it on its terminal.
function pointerGuard() {
  const from = app.indexOf('(function mainScreenPointerGuard()');
  const to = app.indexOf('})();', from);
  assert.ok(from > 0 && to > from, 'the pointer guard is in app.js');
  return app.slice(from, to + 5);
}

const W = 10, H = 20, COLS = 40, ROWS = 40;

// One page: a real xterm (no DOM), the page's touch handlers and its input
// wiring; sent[] is what reaches the session, scrolled[] the scrollback moves.
function page() {
  const sent = [], scrolled = [], replies = [];
  const ctx = {
    console, Math, Date, JSON, Promise, setTimeout, clearTimeout, setInterval, clearInterval, queueMicrotask,
    navigator: { userAgent: 'node', platform: 'Linux' },
    performance: { now: () => Date.now() },
    requestAnimationFrame: () => 1, cancelAnimationFrame() {}, // the glide never runs here
    Element: class {}, WheelEvent: class { constructor(type, init) { Object.assign(this, init, { type }); } },
    document: { querySelector: () => null, getElementById: () => null },
    // Around the gestures, not under test.
    active: false, suppressFocusClick: false, dragWhich: null, lastDragClient: null,
    SoftKeyboard: { dropHidden() {} }, enterSelection() {}, clearSelection() {}, stopAutoScroll() {},
    startAutoScroll() {}, edgeDir: () => 0, updateDragTo() {}, layout() {}, reminalLinks: { linksInRows: () => [] },
    cellDims: () => ({ w: W, h: H }),
    pointToCell: (x, y) => ({ col: Math.round(x / W), row: Math.floor(y / H) }),
    sendInput: (d) => { sent.push(d); }, sendTermReply: (d) => { replies.push(d); },
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  ctx.window.open = () => {};
  vm.createContext(ctx);
  vm.runInContext(xterm, ctx);
  vm.runInContext(`var term = new Terminal({ cols: ${COLS}, rows: ${ROWS}, allowProposedApi: true });`, ctx);
  const term = ctx.term;
  // The screen's geometry, as xterm's mouse service maps a point on it to a
  // cell when it is open in a page: the stand-in for its DOM.
  const screen = { dispatchEvent() { return true; }, getBoundingClientRect: () => ({ left: 0, top: 0, width: COLS * W, height: ROWS * H }) };
  term._core.screenElement = screen;
  term._core._mouseService = {
    getMouseReportCoords(e) {
      const x = Math.min(Math.max(e.clientX, 0), COLS * W - 1), y = Math.min(Math.max(e.clientY, 0), ROWS * H - 1);
      return { col: Math.floor(x / W), row: Math.floor(y / H), x: Math.floor(x), y: Math.floor(y) };
    },
  };
  const real = term.scrollLines.bind(term);
  term.scrollLines = (n) => { scrolled.push(n); try { real(n); } catch (_) {} };
  ctx.wrap = {};
  const lifted = fnSrc(app, 'wireTermInput');
  assert.ok(lifted, 'wireTermInput is in app.js');
  const h = vm.runInContext(`(function () {\n${pointerGuard()}\n${touchBlock()}\n${lifted}\nwireTermInput(term);\nreturn { onTouchStart, onTouchMove, onTouchEnd };\n})()`, ctx);
  const write = (s) => new Promise((res) => term.write(s, res));
  return { ctx, term, h, sent, scrolled, replies, write };
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const touchEv = (x, y, lifted) => {
  const t = { identifier: 7, clientX: x, clientY: y };
  return { target: null, touches: lifted ? [] : [t], changedTouches: [t], preventDefault() { this.prevented = true; } };
};
// A finger at column x from y0 to y1 in steps of `step` px, `gap` ms apart
// (slow enough that the wheel pacing never drops a notch), then lifted and
// the queue left to drain. Returns the rows the finger was over.
async function swipe(p, x, y0, y1, step = 30, gap = 55) {
  const rows = new Set();
  p.h.onTouchStart(touchEv(x, y0));
  const dir = y1 > y0 ? 1 : -1;
  for (let y = y0 + dir * step; dir > 0 ? y <= y1 : y >= y1; y += dir * step) {
    await sleep(gap);
    p.h.onTouchMove(touchEv(x, y));
    rows.add(Math.floor(y / H) + 1);
  }
  await sleep(gap);
  p.h.onTouchEnd(touchEv(x, y1, true));
  await sleep(400);
  return rows;
}
const fill = (n) => { let s = ''; for (let i = 0; i < n; i++) s += 'line ' + i + '\r\n'; return s; };

// What the program asked for: the alternate screen, and its mouse modes.
const PI_MODES = '\x1b[?1049h\x1b[?1000h\x1b[?1002h\x1b[?1004h\x1b[?1006h'; // a full-screen agent CLI's
const LEGACY_MODES = '\x1b[?1049h\x1b[?1000h'; // normal tracking, X10 encoding (ncurses on xterm-256color)

test('mouse reporting on, SGR (?1006): a swipe up is wheel-down reports at the finger, one per three rows; no scrollback scroll', async () => {
  const p = page();
  await p.write(fill(100) + PI_MODES + fill(60));
  // 360 px up = 18 rows = 6 notches of three rows.
  const rows = await swipe(p, 125, 700, 340);
  const wheel = p.replies.filter((d) => d.startsWith('\x1b[<'));
  assert.equal(wheel.length, 6, 'six wheel reports for 18 rows of travel, sent live: ' + JSON.stringify(p.replies));
  assert.deepEqual(p.sent, [], 'never as typing (held, numbered, said undelivered)');
  for (const d of wheel) {
    const m = /^\x1b\[<(\d+);(\d+);(\d+)M$/.exec(d);
    assert.ok(m, 'an SGR report: ' + JSON.stringify(d));
    assert.equal(m[1], '65', 'finger up is wheel down (toward newer)');
    assert.equal(m[2], String(Math.floor(125 / W) + 1), 'at the finger\'s column');
    assert.ok(rows.has(Number(m[3])), 'at a row the finger was over: ' + m[3]);
  }
  assert.deepEqual(p.scrolled, [], 'the terminal\'s own scrollback is not scrolled');
});

test('mouse reporting on, SGR: a swipe down is wheel-up reports (64)', async () => {
  const p = page();
  await p.write(fill(100) + PI_MODES + fill(60));
  await swipe(p, 55, 200, 560);
  const wheel = p.replies.filter((d) => d.startsWith('\x1b[<'));
  assert.equal(wheel.length, 6, 'sent live: ' + JSON.stringify(p.replies));
  assert.deepEqual(p.sent, []);
  for (const d of wheel) assert.match(d, /^\x1b\[<64;6;\d+M$/);
  assert.deepEqual(p.scrolled, []);
});

test('mouse reporting on, legacy encoding (?1000 without ?1006): the same swipe sends X10-encoded wheel reports', async () => {
  const p = page();
  await p.write(fill(100) + LEGACY_MODES + fill(60));
  const rows = await swipe(p, 125, 700, 340);
  const wheel = p.replies.filter((d) => d.startsWith('\x1b[M'));
  assert.equal(wheel.length, 6, 'six legacy wheel reports, sent live: ' + JSON.stringify(p.replies));
  assert.deepEqual(p.sent, [], 'never as typing');
  for (const d of wheel) {
    assert.equal(d.length, 6, 'ESC [ M and three bytes: ' + JSON.stringify(d));
    assert.equal(d.charCodeAt(3), 32 + 65, 'button byte: wheel down');
    assert.equal(d.charCodeAt(4), 32 + Math.floor(125 / W) + 1, 'column byte: the finger\'s column');
    assert.ok(rows.has(d.charCodeAt(5) - 32), 'row byte: a row the finger was over');
  }
  assert.deepEqual(p.scrolled, []);
  const down = page();
  await down.write(fill(100) + LEGACY_MODES + fill(60));
  await swipe(down, 125, 200, 560);
  assert.deepEqual(down.replies.map((d) => d.charCodeAt(3)), Array(6).fill(32 + 64), 'swipe down: wheel up');
});

test('mouse reporting off: a swipe scrolls the scrollback as before, one line per row of travel, and sends nothing', async () => {
  const p = page();
  await p.write(fill(200));
  await swipe(p, 125, 700, 340);
  assert.deepEqual(p.sent, [], 'nothing typed into the session');
  assert.deepEqual(p.replies, [], 'and no report');
  assert.equal(p.scrolled.reduce((a, b) => a + b, 0), 18, 'finger up 18 rows: 18 lines toward newer');
  const d = page();
  await d.write(fill(200));
  await swipe(d, 125, 200, 560);
  assert.deepEqual(d.sent, []);
  assert.deepEqual(d.replies, []);
  assert.equal(d.scrolled.reduce((a, b) => a + b, 0), -18, 'finger down 18 rows: 18 lines back');
});

test('mouse reporting from a program on the main screen (an inline CLI): the swipe stays the scrollback\'s', async () => {
  const p = page();
  await p.write(fill(200) + '\x1b[?1000h\x1b[?1006h');
  await swipe(p, 125, 700, 340);
  assert.deepEqual(p.sent, []);
  assert.deepEqual(p.replies, []);
  assert.equal(p.scrolled.reduce((a, b) => a + b, 0), 18);
});

// An inline CLI on the main screen turns mouse reporting on (the guard keeps
// it from the pointer) and off again; a full-screen program that never asks
// for the mouse (less, vim without mouse=a) starts after. Its swipe must not
// type wheel reports into it: it asked for none.
for (const [name, on, off] of [
  ['legacy', '\x1b[?1000h', '\x1b[?1000l'],
  ['SGR', '\x1b[?1000h\x1b[?1006h', '\x1b[?1006l\x1b[?1000l'],
  ['a reset (RIS)', '\x1b[?1002h\x1b[?1006h', '\x1bc'],
]) {
  test(`mouse reporting turned off on the main screen (${name}), then a full-screen program without it: the swipe sends nothing`, async () => {
    const p = page();
    await p.write(fill(100) + on);
    await p.write(off);
    await p.write('\x1b[?1049h' + fill(60));
    await swipe(p, 125, 700, 340);
    assert.deepEqual([...p.sent, ...p.replies], [], 'no wheel report sent to a program that asked for none');
    assert.equal(p.term._core.coreMouseService.activeProtocol, 'NONE', 'no mouse reporting the program did not ask for');
  });
}

test('mouse reporting turned on on the main screen and kept, then the full-screen view: the program gets its wheel', async () => {
  const p = page();
  await p.write(fill(100) + '\x1b[?1000h\x1b[?1006h');
  await p.write('\x1b[?1049h' + fill(60));
  await swipe(p, 125, 700, 340);
  assert.equal(p.replies.filter((d) => /^\x1b\[<65;13;\d+M$/.test(d)).length, 6, 'sent live: ' + JSON.stringify(p.replies));
  assert.deepEqual(p.sent, [], 'never as typing');
});

test('a tap (no travel) in a program with mouse reporting sends no wheel', async () => {
  const p = page();
  await p.write(fill(100) + PI_MODES + fill(60));
  p.h.onTouchStart(touchEv(125, 400));
  await sleep(60);
  p.h.onTouchEnd(touchEv(125, 400, true));
  await sleep(200);
  assert.deepEqual([...p.sent, ...p.replies].filter((d) => /^\x1b\[(<|M)/.test(d)), []);
  assert.deepEqual(p.scrolled, []);
});
