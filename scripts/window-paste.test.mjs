// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Paste in a window pane. Ctrl+V or Cmd+V pastes the viewer's own clipboard:
// the keys are no chord sent to the window, so the browser pastes into the
// pane's input and its text is typed into the window. The key bar's paste
// button, there while a window pane has the keyboard, pastes the host's own
// clipboard instead, by pressing that host's paste chord
// (window-paste-keybar.test.mjs). Run from app.js's own functions.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');

// The source of app.js's function name, up to its matching brace.
function fnSrc(name) {
  const at = app.indexOf('function ' + name + '(');
  assert.ok(at >= 0, 'app.js has no ' + name);
  let i = app.indexOf('{', at), depth = 0, q = '';
  for (; i < app.length; i++) {
    const ch = app[i];
    if (q) { if (ch === '\\') i++; else if (ch === q) q = ''; continue; }
    if (ch === '/' && app[i + 1] === '/') { i = app.indexOf('\n', i); continue; }
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '{') depth++;
    else if (ch === '}' && --depth === 0) return app.slice(at, i + 1);
  }
  throw new Error('no end to ' + name);
}

function specialKeysSrc() {
  const at = app.indexOf('const WIN_SPECIAL_KEYS = {');
  assert.ok(at >= 0, 'app.js has no WIN_SPECIAL_KEYS');
  return app.slice(at, app.indexOf('};', at) + 2).replace('const ', 'var ');
}

function page() {
  const ctx = { typed: [], sent: [], focusedPaneId: 'w1', lastHostInfo: null };
  ctx.winType = (id, text) => ctx.typed.push([id, text]);
  ctx.sendWin = (type, obj) => ctx.sent.push([type, obj]);
  vm.createContext(ctx);
  vm.runInContext(specialKeysSrc(), ctx);
  for (const f of ['winKeyChord', 'winPasteEvent', 'winPasteChord', 'winPasteRemote']) vm.runInContext(fnSrc(f), ctx);
  return ctx;
}

const key = (ctx, k, mods = {}) => ctx.winKeyChord({ key: k, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...mods });

test('Ctrl+V and Cmd+V are no chord, so the browser pastes', () => {
  const ctx = page();
  assert.equal(key(ctx, 'v', { ctrlKey: true }), '');
  assert.equal(key(ctx, 'v', { metaKey: true }), '');
  assert.equal(key(ctx, 'V', { ctrlKey: true }), '');
});

test('other chords with V still reach the window', () => {
  const ctx = page();
  assert.equal(key(ctx, 'V', { ctrlKey: true, shiftKey: true }), 'ctrl+shift+v');
  assert.equal(key(ctx, 'v', { ctrlKey: true, altKey: true }), 'ctrl+alt+v');
  assert.equal(key(ctx, 'c', { ctrlKey: true }), 'ctrl+c');
});

function pasteEvent(text) {
  const e = { prevented: false, clipboardData: { getData: (t) => (t === 'text/plain' ? text : '') } };
  e.preventDefault = () => { e.prevented = true; };
  return e;
}

test('a paste in a window pane types its text into the focused window', () => {
  const ctx = page();
  const e = pasteEvent('héllo\r\nworld');
  ctx.winPasteEvent(e);
  assert.deepEqual(ctx.typed, [['w1', 'héllo\nworld']]);
  assert.ok(e.prevented, 'the text is typed once, not also put in the input');
});

test('a paste with no text, or with no pane focused, types nothing', () => {
  const ctx = page();
  const empty = pasteEvent('');
  ctx.winPasteEvent(empty);
  assert.equal(ctx.typed.length, 0);
  assert.equal(empty.prevented, false, 'an image paste is left to the upload');
  ctx.focusedPaneId = null;
  ctx.winPasteEvent(pasteEvent('x'));
  assert.equal(ctx.typed.length, 0);
});

test('the key bar\'s paste button presses the host\'s own paste chord', () => {
  for (const [os, chord] of [['macOS', 'cmd+v'], ['Linux', 'ctrl+v'], ['Windows', 'ctrl+v']]) {
    const ctx = page();
    ctx.lastHostInfo = { os };
    ctx.winPasteRemote('w2');
    assert.deepEqual(JSON.parse(JSON.stringify(ctx.sent)), [['window_input', { id: 'w2', kind: 'key', special: chord }]], os);
  }
});
