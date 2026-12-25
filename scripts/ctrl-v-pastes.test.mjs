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
  // A desktop keyboard (the key handler keeps keyCode 229 from xterm only on a phone).
  const ctx = { navigator: { platform, userAgent: '' }, finds: 0, armed: 0, MOBILE_IME: false };
  ctx.openFind = () => { ctx.finds++; };
  ctx.ctrlVArm = () => { ctx.armed++; }; // its paste waited for (the tests below run the page's own)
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

// Ctrl+V and its paste, as the page wires them: the key handler, then the
// paste event the browser fires (the page's paste listener, when it has one),
// or none. What the terminal is given: term.input (a key: the literal ^V),
// term.paste (a paste, which xterm brackets and converts as its own does).
function fnSrc(name) {
  let start = app.indexOf('function ' + name + '(');
  if (start < 0) return '';
  let i = app.indexOf('{', start), depth = 0, q = '';
  for (; i < app.length; i++) {
    const ch = app[i];
    if (q) { if (ch === '\\') i++; else if (ch === q) q = ''; continue; }
    if (ch === '/' && app[i + 1] === '/') { i = app.indexOf('\n', i); continue; }
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '{') depth++;
    else if (ch === '}' && --depth === 0) return app.slice(start, i + 1);
  }
  return '';
}
function pastePage(platform = 'Linux x86_64') {
  let clock = 0;
  const timers = [];
  const ctx = {
    navigator: { platform, userAgent: '' }, finds: 0, Array, MOBILE_IME: false,
    typed: [], pasted: [], sent: [],
    setTimeout: (f, ms) => { const t = { at: clock + ms, f }; timers.push(t); return t; },
    clearTimeout: (t) => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); },
  };
  ctx.openFind = () => { ctx.finds++; };
  ctx.term = { input: (d, user) => ctx.typed.push({ d, user }), paste: (d) => ctx.pasted.push(d), focus() {} };
  const m = app.match(/\n\s*(const CTRL_V_FALLBACK_MS = \d+;)/);
  let glue = (m ? m[1].replace(/^const /, 'var ') : '') + '\nvar ctrlVPaste = null;\n';
  for (const n of ['ctrlVLiteral', 'ctrlVArm', 'ctrlVPasteSeen']) glue += fnSrc(n) + '\n';
  glue += 'var keyHandler = (' + handlerSrc() + ');\n';
  vm.runInNewContext(glue, ctx);
  const p = {
    ctx,
    ctrlV() { const ev = key('v', { ctrlKey: true }); ctx.keyHandler(ev); return ev; },
    // The browser's paste event: clipboard text and items as given.
    paste(text, items = []) {
      const ev = { clipboardData: { getData: (t) => (t === 'text/plain' ? text : ''), items }, prevented: false, stopped: false };
      ev.preventDefault = () => { ev.prevented = true; };
      ev.stopImmediatePropagation = () => { ev.stopped = true; };
      if (typeof ctx.ctrlVPasteSeen === 'function') ctx.ctrlVPasteSeen(ev);
      // Not stopped: it reaches xterm's own paste (text) or the image upload.
      if (!ev.stopped && text) ctx.term.paste(text);
      return ev;
    },
    advance(ms) { clock += ms; for (const t of timers.splice(0).sort((a, b) => a.at - b.at)) { if (t.at <= clock) t.f(); else timers.push(t); } },
    literal: () => ctx.typed.filter((x) => x.d === '\x16').length,
  };
  return p;
}

test('Ctrl+V with text in the clipboard: the text is pasted, and no ^V is typed', () => {
  const p = pastePage();
  p.ctrlV();
  const ev = p.paste('ls -la\n');
  p.advance(5000);
  assert.deepEqual(p.ctx.pasted, ['ls -la\n'], 'the text goes to xterm\'s own paste');
  assert.equal(p.literal(), 0, 'no ^V with it');
  assert.equal(ev.prevented, false);
});

test('Ctrl+V with an empty clipboard: exactly one ^V is typed (vim\'s block select still works)', () => {
  const p = pastePage();
  p.ctrlV();
  const ev = p.paste('');
  p.advance(5000);
  assert.equal(p.literal(), 1, 'one ^V');
  assert.equal(p.ctx.typed[0] && p.ctx.typed[0].user, true, 'typed as a key the person pressed');
  assert.deepEqual(p.ctx.pasted, [], 'nothing pasted');
  assert.equal(ev.prevented, true, 'the empty paste goes no further');
});

test('Ctrl+V with a clipboard holding no text (a non-text kind): exactly one ^V', () => {
  const p = pastePage();
  p.ctrlV();
  p.paste('', [{ kind: 'string', type: 'text/html' }]);
  p.advance(5000);
  assert.equal(p.literal(), 1);
  assert.deepEqual(p.ctx.pasted, []);
});

test('Ctrl+V and no paste event at all: exactly one ^V, once its wait is over', () => {
  const p = pastePage();
  p.ctrlV();
  assert.equal(p.literal(), 0, 'not before the browser had its chance to paste');
  p.advance(5000);
  assert.equal(p.literal(), 1);
  p.advance(5000);
  assert.equal(p.literal(), 1, 'once');
});

test('Ctrl+V with an image: it goes to the upload as before, no ^V', () => {
  const p = pastePage();
  p.ctrlV();
  const ev = p.paste('', [{ kind: 'file', type: 'image/png' }]);
  p.advance(5000);
  assert.equal(p.literal(), 0);
  assert.equal(ev.prevented, false, 'the image paste goes on to the upload');
});

test('a paste not asked by Ctrl+V (the browser\'s menu): never a ^V, whatever it carries', () => {
  const p = pastePage();
  p.paste('');
  p.paste('x');
  p.advance(5000);
  assert.equal(p.literal(), 0);
  assert.deepEqual(p.ctx.pasted, ['x']);
});

test('control: on a Mac, Ctrl+V types its ^V by xterm, and nothing waits on a paste', () => {
  const p = pastePage('MacIntel');
  p.ctrlV();
  p.advance(5000);
  assert.equal(p.literal(), 0, 'the page itself types none: xterm does (the handler lets it through)');
});

// The Paste button: what it reads goes to the terminal exactly as a Ctrl+V's
// paste does (xterm's paste: its line breaks as Enter, bracketed when the
// program asked), never as raw typed text.
function constSrc(name) {
  const at = app.indexOf('const ' + name + ' = async () => {');
  if (at < 0) return '';
  let i = app.indexOf('{', at), depth = 0;
  for (; i < app.length; i++) { if (app[i] === '{') depth++; else if (app[i] === '}' && --depth === 0) return app.slice(at, i + 1); }
  return '';
}
test('the Paste button pastes as Ctrl+V does (term.paste), not as raw typed text', async () => {
  const src = constSrc('doPaste');
  assert.ok(src, 'the Paste button\'s handler is in app.js');
  const ctx = { pasted: [], sent: [], focused: '', notes: [] };
  ctx.navigator = { clipboard: { readText: async () => 'echo one\necho two\n' } };
  ctx.term = { paste: (d) => ctx.pasted.push(d), focus: () => { ctx.focused = 'term'; } };
  ctx.wkey = { focus: () => { ctx.focused = 'window'; } };
  ctx.winKbdActive = () => false;
  ctx.sendInput = (d) => ctx.sent.push(d);
  ctx.typeToTarget = (t) => { ctx.sent.push(t); return false; };
  ctx.winType = () => {};
  ctx.viewerNote = (s) => ctx.notes.push(s);
  vm.runInNewContext(src.replace(/^const doPaste = /, 'var doPaste = ') + ';', ctx);
  await ctx.doPaste();
  assert.deepEqual(ctx.sent, [], 'not sent as raw text (its \\n would reach the program as \\n, unbracketed)');
  assert.deepEqual(ctx.pasted, ['echo one\necho two\n'], 'through xterm\'s paste, as Ctrl+V');
  assert.equal(ctx.focused, 'term');
});

test('control: the Paste button with a window\'s keyboard up types into the window, as before', async () => {
  const src = constSrc('doPaste');
  const ctx = { pasted: [], sent: [], focused: '' };
  ctx.navigator = { clipboard: { readText: async () => 'hello' } };
  ctx.term = { paste: (d) => ctx.pasted.push(d), focus: () => { ctx.focused = 'term'; } };
  ctx.wkey = { focus: () => { ctx.focused = 'window'; } };
  ctx.winKbdActive = () => true;
  ctx.typeToTarget = (t) => { ctx.sent.push('window:' + t); return true; };
  ctx.viewerNote = () => {};
  vm.runInNewContext(src.replace(/^const doPaste = /, 'var doPaste = ') + ';', ctx);
  await ctx.doPaste();
  assert.deepEqual(ctx.sent, ['window:hello']);
  assert.deepEqual(ctx.pasted, []);
  assert.equal(ctx.focused, 'window');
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
