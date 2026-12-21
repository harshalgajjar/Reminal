// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A key pressed in a window pane goes to the window as the chord it was:
// Shift held on a special key (Shift+Tab back through a form, Shift+arrows
// selecting text, Shift+End) used to be dropped, the viewer sending a bare
// "tab" or "left", so the window got the key without its Shift. Run from
// app.js's own winKeyChord.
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

// app.js's own WIN_SPECIAL_KEYS object, up to its closing "};", so the keys
// tested are the keys the page sends.
function specialKeysSrc() {
  const at = app.indexOf('const WIN_SPECIAL_KEYS = {');
  assert.ok(at >= 0, 'app.js has no WIN_SPECIAL_KEYS');
  return app.slice(at, app.indexOf('};', at) + 2).replace('const ', 'var ');
}

const ctx = {};
vm.createContext(ctx);
vm.runInContext(specialKeysSrc(), ctx);
vm.runInContext(fnSrc('winKeyChord'), ctx);
const key = (k, mods = {}) => ctx.winKeyChord({ key: k, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...mods });

test('Shift on a special key goes with it', () => {
  assert.equal(key('Tab', { shiftKey: true }), 'shift+tab');
  assert.equal(key('ArrowLeft', { shiftKey: true }), 'shift+left');
  assert.equal(key('End', { shiftKey: true }), 'shift+end');
  assert.equal(key('Enter', { shiftKey: true }), 'shift+return');
});

test('Shift on a character is just the character, typed as text', () => {
  assert.equal(key('A', { shiftKey: true }), '');
  assert.equal(key('?', { shiftKey: true }), '');
});

test('a plain special key or character is no chord', () => {
  assert.equal(key('Tab'), '');
  assert.equal(key('a'), '');
});

test('shortcuts are chords as before', () => {
  assert.equal(key('c', { ctrlKey: true }), 'ctrl+c');
  assert.equal(key('T', { ctrlKey: true, shiftKey: true }), 'ctrl+shift+t');
  assert.equal(key('ArrowLeft', { metaKey: true }), 'cmd+left');
  assert.equal(key('Tab', { altKey: true, shiftKey: true }), 'alt+shift+tab');
});

test('F-keys go to the window, plain or with modifiers', () => {
  for (let n = 1; n <= 12; n++) assert.equal(ctx.WIN_SPECIAL_KEYS['F' + n], 'f' + n);
  assert.equal(key('F5'), '');
  assert.equal(key('F5', { ctrlKey: true }), 'ctrl+f5');
  assert.equal(key('F10', { shiftKey: true }), 'shift+f10');
});
