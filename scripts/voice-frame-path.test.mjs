// The Voice box (voiceui.js) opens its frame, voice/voice.html, beside the
// page: at /voice/voice.html for a page at /, and under the base of a page
// served under one (/a/b/index.html: /a/b/voice/voice.html), where a
// root path would not be found.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';

const web = join(dirname(fileURLToPath(import.meta.url)), '..', 'internal', 'client', 'web');
const SRC = readFileSync(join(web, 'voiceui.js'), 'utf8');

// Just enough of a DOM for voiceui.js to load and open its panel.
class El {
  constructor(tag) { this.tagName = String(tag).toUpperCase(); this.children = []; this.style = {}; this.listeners = {}; this.attrs = {}; this.hidden = false; const c = new Set(); this.classList = { add: (...a) => a.forEach((x) => c.add(x)), remove: (...a) => a.forEach((x) => c.delete(x)), toggle: (x, on) => ((on ?? !c.has(x)) ? c.add(x) : c.delete(x)), contains: (x) => c.has(x) }; }
  appendChild(e) { this.children.push(e); return e; }
  append(...e) { this.children.push(...e); }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  addEventListener(t, f) { (this.listeners[t] ||= []).push(f); }
  removeEventListener() {}
  getBoundingClientRect() { return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 }; }
}

function openFrame(baseURI) {
  const desk = new El('button');
  const body = new El('body');
  const document = {
    baseURI,
    body,
    getElementById: (id) => (id === 'voice-btn-desk' ? desk : null),
    createElement: (t) => new El(t),
    addEventListener() {}, removeEventListener() {},
  };
  const u = new URL(baseURI);
  const window = { addEventListener() {}, innerHeight: 800, innerWidth: 1280 };
  const ctx = { window, document, location: { origin: u.origin, href: u.href }, URL, setTimeout: () => 0, clearTimeout() {}, console };
  vm.runInNewContext(SRC, ctx);
  for (const f of desk.listeners.click) f({ timeStamp: 1000 });
  const panel = body.children.find((e) => e.id === 'voice-panel');
  assert.ok(panel, 'the Voice box did not open');
  const frame = panel.children.find((e) => e.tagName === 'IFRAME');
  assert.ok(frame, 'the Voice box has no frame');
  return new URL(frame.src, baseURI).href;
}

test('the Voice box opens its frame beside a page served under a base path', () => {
  assert.equal(openFrame('https://x/a/b/index.html'), 'https://x/a/b/voice/voice.html');
  assert.equal(openFrame('https://x/a/b/'), 'https://x/a/b/voice/voice.html');
});

test('the Voice box opens its frame at /voice/ for the page at /', () => {
  assert.equal(openFrame('https://x/'), 'https://x/voice/voice.html');
  assert.equal(openFrame('https://x/?s=ABC'), 'https://x/voice/voice.html');
});
