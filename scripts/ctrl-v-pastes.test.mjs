// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Ctrl+V on a Windows or Linux desktop typed a lone ^V (0x16) into the session
// instead of pasting. The page's key handler (term.attachCustomKeyEventHandler)
// takes Cmd/Ctrl+F and lets every other key through to xterm.js, which turns
// Ctrl+V into ^V, sends it, and cancels the keydown: the browser's own paste
// never happens, so nothing pasted reaches the session (a 50-line block came
// out as one ^V). On a Mac, Cmd+V pastes and Ctrl+V stays ^V.
//
// The handler the page passes to xterm runs here, lifted from app.js, on
// keydowns as a browser on each platform makes them.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');

// The argument of term.attachCustomKeyEventHandler(...), up to its matching parenthesis.
function handlerSrc() {
  const at = app.indexOf('term.attachCustomKeyEventHandler(');
  assert.ok(at >= 0, 'the page attaches a key handler to the terminal');
  let i = at + 'term.attachCustomKeyEventHandler('.length, depth = 1, q = '';
  const start = i;
  for (; i < app.length; i++) {
    const ch = app[i];
    if (q) { if (ch === '\\') i++; else if (ch === q) q = ''; continue; }
    if (ch === '/' && app[i + 1] === '/') { i = app.indexOf('\n', i); continue; }
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '(') depth++;
    else if (ch === ')' && --depth === 0) return app.slice(start, i);
  }
  throw new Error('no end to the handler');
}

function handler(platform) {
  const ctx = { navigator: { platform, userAgent: '' }, finds: 0 };
  ctx.openFind = () => { ctx.finds++; };
  const fn = vm.runInNewContext('(' + handlerSrc() + ')', ctx);
  return { fn, ctx };
}
function key(k, mods = {}) {
  const ev = { type: 'keydown', key: k, ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, ...mods, prevented: false };
  ev.preventDefault = () => { ev.prevented = true; };
  return ev;
}

for (const platform of ['Linux x86_64', 'Win32']) {
  test(`${platform}: Ctrl+V pastes (the browser's paste goes ahead), never a ^V typed`, () => {
    const { fn } = handler(platform);
    const ev = key('v', { ctrlKey: true });
    assert.equal(fn(ev), false, 'xterm must not take Ctrl+V: it types ^V and cancels the paste');
    assert.equal(ev.prevented, false, 'the browser\'s own paste must go ahead (its paste event carries the text to the terminal)');
    const up = key('V', { ctrlKey: true }); // with Caps Lock, or the key read upper case
    assert.equal(fn(up), false);
    assert.equal(up.prevented, false);
  });
}

test('control: on a Mac, Ctrl+V stays ^V for the program (Cmd+V is the paste there), and Cmd+V goes to the browser as before', () => {
  const { fn } = handler('MacIntel');
  const ev = key('v', { ctrlKey: true });
  assert.equal(fn(ev), true);
  assert.equal(ev.prevented, false);
  const cmd = key('v', { metaKey: true });
  assert.equal(fn(cmd), true);
  assert.equal(cmd.prevented, false);
});

test('control: other keys are as they were', () => {
  for (const platform of ['Linux x86_64', 'MacIntel']) {
    const { fn, ctx } = handler(platform);
    const f = key('f', { ctrlKey: true });
    assert.equal(fn(f), false, 'Ctrl+F opens find');
    assert.equal(f.prevented, true);
    assert.equal(ctx.finds, 1);
    for (const ev of [key('v'), key('c', { ctrlKey: true }), key('v', { ctrlKey: true, altKey: true })]) {
      assert.equal(fn(ev), true, platform + ': ' + JSON.stringify({ key: ev.key, ctrl: ev.ctrlKey, alt: ev.altKey }) + ' goes to xterm as before');
      assert.equal(ev.prevented, false);
    }
  }
});
