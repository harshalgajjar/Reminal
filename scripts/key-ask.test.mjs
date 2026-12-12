// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// An agent can ask the person for a key (secret_ask): an owner device shows a
// sheet, the person types the key there, and it goes to the machine encrypted
// to a one-time key only the session process holds. Nothing typed in that
// sheet may ever reach the terminal or what voice types in. These run the
// page's own code (lifted from app.js and voiceui.js) against stand-ins.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const voiceui = readFileSync(new URL('../internal/client/web/voiceui.js', import.meta.url), 'utf8');
const plain = (x) => JSON.parse(JSON.stringify(x));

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
// A top-level const of app.js (an object or array literal), by name.
function constSrc(name) {
  const start = app.indexOf('const ' + name + ' =');
  assert.ok(start >= 0, name + ' is in app.js');
  let i = app.indexOf('=', start) + 1, depth = 0, q = '';
  for (; i < app.length; i++) {
    const ch = app[i];
    if (q) { if (ch === '\\') i++; else if (ch === q) q = ''; continue; }
    if (ch === '/' && app[i + 1] === '/') { i = app.indexOf('\n', i); continue; }
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '{' || ch === '[' || ch === '(') depth++;
    else if (ch === '}' || ch === ']' || ch === ')') depth--;
    else if (ch === ';' && depth === 0) return app.slice(start, i + 1);
  }
  throw new Error(name + ': no end');
}

// ------------------------------------------------------------------ voice
// voiceui.js in a vm, against a stand-in page (as cloudflare/voiceui_test.go).
function voicePage() {
  function classes() {
    const s = new Set();
    return { add: (...c) => c.forEach((x) => s.add(x)), remove: (...c) => c.forEach((x) => s.delete(x)),
      toggle(c, on) { if (on === undefined) on = !s.has(c); on ? s.add(c) : s.delete(c); return on; }, contains: (c) => s.has(c) };
  }
  function el(tag) {
    const e = { tagName: tag, children: [], style: {}, hidden: false, title: '', textContent: '', className: '', id: '', listeners: {},
      classList: classes(), setAttribute() {}, setPointerCapture() {},
      appendChild(c) { e.children.push(c); return c; }, append(...c) { c.forEach((x) => e.appendChild(x)); },
      addEventListener(t, f) { (e.listeners[t] ||= []).push(f); },
      getBoundingClientRect: () => ({ left: 0, top: 0, right: 10, bottom: 10, width: 10, height: 10 }) };
    Object.defineProperty(e, 'innerHTML', { set() { e.children = []; }, get: () => '' });
    if (tag === 'iframe') e.contentWindow = { posted: [], postMessage(m) { this.posted.push(m); } };
    return e;
  }
  const btn = el('button'), desk = el('button'), body = el('body'), sent = [], winListeners = {};
  const ctx = {
    document: { getElementById: (id) => ({ 'voice-btn': btn, 'voice-btn-desk': desk })[id] || null, createElement: el, body, addEventListener() {}, removeEventListener() {} },
    location: { origin: 'https://viewer.test' }, innerWidth: 800, innerHeight: 600, console,
    setTimeout: () => 0, clearTimeout() {},
    addEventListener(t, f) { (winListeners[t] ||= []).push(f); },
    sessionId: 'S1', lastHostInfo: null, loadHistory: () => [], sendWin: (...a) => sent.push(a),
  };
  ctx.window = ctx;
  vm.createContext(ctx);
  vm.runInContext(voiceui, ctx);
  const V = ctx.reminalVoice;
  V.hostInfo({ voice: true });
  btn.listeners.click.forEach((f) => f({ timeStamp: 100000 })); // the panel and its frame
  const frame = body.children.find((c) => c.id === 'voice-panel').children[0];
  const fromFrame = (data) => winListeners.message.forEach((h) => h({ source: frame.contentWindow, origin: 'https://viewer.test', data: { src: 'reminal-voice', ...data } }));
  fromFrame({ t: 'ready' });
  const cmds = () => frame.contentWindow.posted.filter((m) => m.t === 'cmd').map((m) => m.c);
  const typed = () => plain(sent).filter((a) => a[0] === 'speech_in' && ['said', 'part', 'cut'].includes(a[1].kind)).map((a) => a[1].text);
  return { V, fromFrame, cmds, typed };
}

test('voice: what is said while a key ask is open is never typed in, and listening is muted', () => {
  const p = voicePage();
  p.fromFrame({ t: 'state', running: true, muted: false, cls: 'hear', text: '' });
  // Control: voice running, what is said is typed in.
  p.fromFrame({ t: 'said', text: 'before the ask' });
  assert.deepEqual(p.typed(), ['before the ask']);

  assert.equal(typeof p.V.hush, 'function', 'voiceui has hush()');
  p.V.hush(true);
  assert.equal(p.V.hushed(), true);
  assert.deepEqual(p.cmds(), ['mute'], 'listening is muted while the sheet is open');
  p.fromFrame({ t: 'state', running: true, muted: true, cls: 'on', text: '' });
  // Even a line the frame had in flight, or a frame that did not mute:
  p.fromFrame({ t: 'said', text: 'sk-live-0123456789' });
  p.fromFrame({ t: 'part', text: 'sk-live-0123' });
  p.fromFrame({ t: 'cut', text: 'sk-live' });
  assert.deepEqual(p.typed(), ['before the ask'], 'nothing said while hushed is typed in');

  p.V.hush(false);
  assert.deepEqual(p.cmds(), ['mute', 'mute'], 'unmuted again: it was muted for the sheet, not by the person');
  p.fromFrame({ t: 'state', running: true, muted: false, cls: 'hear', text: '' });
  p.fromFrame({ t: 'said', text: 'after the ask' });
  assert.deepEqual(p.typed(), ['before the ask', 'after the ask']);
});

test('voice: a person who had muted it stays muted after the sheet closes', () => {
  const p = voicePage();
  p.fromFrame({ t: 'state', running: true, muted: true, cls: 'on', text: '' });
  p.V.hush(true);
  assert.deepEqual(p.cmds(), [], 'already muted: no toggle');
  p.V.hush(false);
  assert.deepEqual(p.cmds(), [], 'still the person\'s mute');
});

test('voice: voice started while the sheet is open is muted at once', () => {
  const p = voicePage();
  p.V.hush(true);
  assert.deepEqual(p.cmds(), []);
  p.fromFrame({ t: 'state', running: true, muted: false, cls: 'hear', text: '' });
  assert.deepEqual(p.cmds(), ['mute']);
  p.fromFrame({ t: 'said', text: 'sk-live-0123456789' });
  assert.deepEqual(p.typed(), []);
});
