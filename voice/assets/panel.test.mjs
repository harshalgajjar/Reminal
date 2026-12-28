// The voice frame's panel (internal/client/web/voice/panel.js): the rows it
// keeps of the conversation with whom voice talks to now (keptTurns), read
// back by an add-on as earlier turns of this session.
// panel.js on a small fake DOM; its imports stand-ins.
// Run: node --test voice/assets/panel.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const frame = process.env.VOICE_FRAME || path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'internal', 'client', 'web', 'voice');

// Just enough of a DOM: elements with a class name, dataset, children, a
// text, and querySelector by one class.
class El {
  constructor(tag) { this.tagName = tag; this.className = ''; this.dataset = {}; this.children = []; this.text = ''; this.listeners = {}; }
  appendChild(e) { e.parent = this; this.children.push(e); return e; }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter((c) => c !== this); }
  addEventListener(t, f) { (this.listeners[t] ||= []).push(f); }
  get textContent() { return this.children.length ? this.children.map((c) => c.textContent).join('') : this.text; }
  set textContent(v) { this.children = []; this.text = String(v); }
  // The markup panel.js writes: elements with a class, in order.
  set innerHTML(h) {
    this.children = [];
    for (const m of String(h).matchAll(/<(div|span) class="([^"]*)">([^<]*)<\/\1>|( )/g)) {
      if (m[4]) { const s = new El('#text'); s.text = ' '; this.appendChild(s); continue; }
      const e = new El(m[1]); e.className = m[2]; e.text = m[3]; this.appendChild(e);
    }
  }
  querySelector(sel) {
    if (sel.startsWith(':scope > .')) return this.children.find((c) => c.className.split(' ').includes(sel.slice(10))) || null;
    const cls = sel.slice(1);
    for (const c of this.children) {
      if (c.className.split(' ').includes(cls)) return c;
      const d = c.querySelector(sel);
      if (d) return d;
    }
    return null;
  }
}
const els = { log: new El('div') };
const note = new El('div'); note.className = 'note'; els.log.appendChild(note);
globalThis.document = { getElementById: (id) => (els[id] ||= new El('div')), createElement: (t) => new El(t) };
globalThis.MutationObserver = class { observe() {} };
Object.defineProperty(globalThis, 'navigator', { value: {}, configurable: true, writable: true });

const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'voice-panel-'));
fs.writeFileSync(path.join(tmp, 'panel.mjs'), fs.readFileSync(path.join(frame, 'panel.js'), 'utf8').replace(/from '\.\/([\w-]+)\.js'/g, "from './$1.mjs'"));
fs.writeFileSync(path.join(tmp, 'engine.mjs'), 'export const isPhone = () => false;\nexport const naturalChosen = () => false;\n');
fs.writeFileSync(path.join(tmp, 'stored.mjs'), 'export const keptKey = () => "";\nexport const isKept = async () => false;\n');
const panel = await import(pathToFileURL(path.join(tmp, 'panel.mjs')));

test("keptTurns: this session's rows since its last session divider, oldest first, with their tags; nothing partial or empty; a cut reply as far as it was said", () => {
  assert.deepEqual(panel.keptTurns(), [], 'nothing yet');
  const a = panel.addRow('you'); panel.setRowText(a, 'Before the switch.');
  panel.addDivider('Now talking to Lead', 'session');
  const y = panel.addRow('you'); panel.setRowText(y, 'Is the build green?');
  const v = panel.addRow('agent', 'Lead', 'voice'); panel.setRowText(v, 'Let me look.');
  panel.addDivider('Using on-device voice.');
  const g = panel.addRow('agent'); panel.setRowCut(g, 'It is green');
  const h = panel.addRow('agent', 'Lead', 'skip'); panel.setRowText(h, 'Sending to Bo', 'partial');
  panel.pendingRow();
  const e = panel.addRow('you'); panel.setRowText(e, '   ');
  const w = panel.addRow('agent'); panel.setRowHeard(w, 'All 40 ', 'tests pass.');
  assert.deepEqual(panel.keptTurns(), [
    { kind: 'you', text: 'Is the build green?', tag: '' },
    { kind: 'agent', text: 'Let me look.', tag: 'voice' },
    { kind: 'agent', text: 'It is green', tag: '' },
    { kind: 'agent', text: 'All 40 tests pass.', tag: '' },
  ]);
});

test("a session switch (conversation.js sessionSwitched) draws a 'session' divider, where keptTurns stops", () => {
  const src = fs.readFileSync(path.join(frame, 'conversation.js'), 'utf8');
  const fn = src.slice(src.indexOf('export function sessionSwitched('));
  assert.match(fn.slice(0, fn.indexOf('\n}\n')), /panel\.addDivider\(`Now talking to [^\n]*`, 'session'\)/);
});
