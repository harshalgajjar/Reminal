// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A turn that answered something said out loud ends with the agent's final
// text sent to the page as a turn_text message {text, spoke}, unspoken.
// app.js hands it to voice (reminalVoice.turnText), which passes it to an
// add-on (window.reminalVoiceAddOn.turnText) when one is there, and says
// nothing of it on this device: what the agent says comes by speech. These
// run the page's own code (the turn_text case lifted from app.js, voiceui.js
// whole) against stand-ins.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const voiceui = readFileSync(new URL('../internal/client/web/voiceui.js', import.meta.url), 'utf8');

// One `case '<type>': { ... }` of app.js's message switch, by type.
function caseSrc(type) {
  const start = app.indexOf("case '" + type + "': {");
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
  throw new Error(type + ': no end');
}

// voiceui.js in a vm against a stand-in page, its panel and frame open, and
// the message switch's turn_text and speech cases beside it.
function page({ addOn } = {}) {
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
  const btn = el('button'), desk = el('button'), body = el('body'), winListeners = {};
  const ctx = {
    document: { baseURI: 'https://viewer.test/', getElementById: (id) => ({ 'voice-btn': btn, 'voice-btn-desk': desk })[id] || null, createElement: el, body, addEventListener() {}, removeEventListener() {} },
    location: { origin: 'https://viewer.test' }, innerWidth: 800, innerHeight: 600, console, URL, TextDecoder, TextEncoder,
    setTimeout: () => 0, clearTimeout() {},
    addEventListener(t, f) { (winListeners[t] ||= []).push(f); },
    sessionId: 'S1', lastHostInfo: null, loadHistory: () => [], sendWin() {},
    // The session key and its decrypt: here the "ciphertext" is the JSON.
    cryptoKey: {}, decrypt: async (_k, data) => new TextEncoder().encode(data),
  };
  ctx.window = ctx;
  if (addOn) ctx.reminalVoiceAddOn = addOn;
  vm.createContext(ctx);
  vm.runInContext(voiceui, ctx);
  const V = ctx.reminalVoice;
  V.hostInfo({ voice: true });
  btn.listeners.click.forEach((f) => f({ timeStamp: 100000 })); // the panel and its frame
  const frame = body.children.find((c) => c.id === 'voice-panel').children[0];
  winListeners.message.forEach((h) => h({ source: frame.contentWindow, origin: 'https://viewer.test', data: { src: 'reminal-voice', t: 'ready' } }));
  const turn = caseSrc('turn_text');
  assert.ok(turn, "app.js has a case 'turn_text'");
  const onMessage = vm.runInContext('(async (msg) => { switch (msg.type) { ' + turn + ' ' + caseSrc('speech') + ' } })', ctx);
  const spoken = () => frame.contentWindow.posted.filter((m) => m.t === 'speak').map((m) => m.text);
  return { V, onMessage, spoken, posted: () => frame.contentWindow.posted.length };
}

test('a turn_text message reaches an add-on, with its text and spoke', async () => {
  const got = [];
  const p = page({ addOn: { turnText: (text, spoke) => got.push([text, spoke]) } });
  await p.onMessage({ type: 'turn_text', data: JSON.stringify({ text: 'It is **noon**.', spoke: false }) });
  await p.onMessage({ type: 'turn_text', data: JSON.stringify({ text: 'Said already.', spoke: true }) });
  assert.deepEqual(got, [['It is **noon**.', false], ['Said already.', true]]);
});

test('voice on this device says nothing of a turn_text', async () => {
  const p = page();
  // Control: a speech message is said.
  await p.onMessage({ type: 'speech', data: JSON.stringify({ text: 'Hello.' }) });
  assert.deepEqual(p.spoken(), ['Hello.']);
  const n = p.posted();
  await p.onMessage({ type: 'turn_text', data: JSON.stringify({ text: 'It is noon.', spoke: false }) });
  assert.equal(p.posted(), n, 'nothing went to the voice frame for a turn_text');
  assert.deepEqual(p.spoken(), ['Hello.']);
});

test('an add-on without turnText, or one that throws, changes nothing', async () => {
  const p = page({ addOn: {} });
  await p.onMessage({ type: 'turn_text', data: JSON.stringify({ text: 'x', spoke: false }) });
  const q = page({ addOn: { turnText() { throw new Error('boom'); } } });
  await q.onMessage({ type: 'turn_text', data: JSON.stringify({ text: 'x', spoke: false }) });
  assert.deepEqual(q.spoken(), []);
});
