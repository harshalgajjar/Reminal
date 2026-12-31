// The voice frame's panel (internal/client/web/voice/panel.js): the rows it
// keeps of the conversation with whom voice talks to now (keptTurns), read
// back by an add-on as earlier turns of this session.
// panel.js on a small fake DOM; its imports stand-ins.
// Run: node --test voice/assets/panel.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { frame, frameDir } from './testkit.mjs';

// Just enough of a DOM: elements with a class name, dataset, children, a
// text, and querySelector by one class.
class El {
  constructor(tag) { this.tagName = tag; this.className = ''; this.dataset = {}; this.children = []; this.text = ''; this.listeners = {}; }
  appendChild(e) { if (e.parent) e.remove(); e.parent = this; this.children.push(e); return e; }
  after(e) { if (e.parent) e.remove(); const p = this.parent; e.parent = p; p.children.splice(p.children.indexOf(this) + 1, 0, e); }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter((c) => c !== this); this.parent = null; }
  get parentNode() { return this.parent || null; }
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
globalThis.document = {
  getElementById: (id) => (els[id] ||= new El('div')), createElement: (t) => new El(t),
  createTextNode: (s) => { const e = new El('#text'); e.text = String(s); return e; },
};
globalThis.MutationObserver = class { observe() {} };
Object.defineProperty(globalThis, 'navigator', { value: {}, configurable: true, writable: true });

const { copy, put, load } = frameDir('panel');
copy('panel.js');
put('engine.mjs', 'export const isPhone = () => false;\nexport const naturalChosen = () => false;\n');
put('stored.mjs', 'export const keptKey = () => "";\nexport const isKept = async () => false;\n');
const panel = await load('panel.mjs');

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

// ---------- one box per speaker ----------
// Entries in a row from the same speaker join into one box: the box already
// on screen takes the new words, so it grows in place and nothing above it
// moves. Each entry keeps its own words, note and tag inside the box.
const boxes = () => els.log.children.filter((c) => /\bturn (you|agent)\b/.test(c.className));
// A box's lines' words (its notes left out), and every note shown in it.
const boxText = (b) => b.querySelector('.lines').children.filter((c) => c.className === 'seg').map((c) => c.textContent).join('');
const notesIn = (b) => [...b.children, ...b.querySelector('.lines').children].filter((c) => c.className === 't');
const fresh = () => { els.log.children = []; panel.addDivider('Now talking to Lead', 'session'); };

test('Lead then Lead is one box with both lines', () => {
  fresh();
  const a = panel.addRow('agent', 'Lead', 'voice'); panel.setRowText(a, 'One winter evening.');
  const b = panel.addRow('agent', 'Lead'); panel.setRowText(b, 'The door swung open.');
  assert.equal(boxes().length, 1);
  assert.equal(boxes()[0].querySelector('.who').textContent, 'Lead');
  assert.equal(boxText(boxes()[0]), 'One winter evening. The door swung open.');
  // Kept turns still say each entry, with its own tag.
  assert.deepEqual(panel.keptTurns(), [
    { kind: 'agent', text: 'One winter evening.', tag: 'voice' },
    { kind: 'agent', text: 'The door swung open.', tag: '' },
  ]);
});

test('You then You is one box', () => {
  fresh();
  panel.setRowText(panel.addRow('you'), 'I see.');
  panel.setRowText(panel.addRow('you'), 'Tell me another.');
  assert.equal(boxes().length, 1);
  assert.equal(boxes()[0].querySelector('.who').textContent, 'You');
  assert.equal(boxText(boxes()[0]), 'I see. Tell me another.');
});

test('Lead, You, Lead is three boxes; another name, or a divider, starts a box too', () => {
  fresh();
  panel.setRowText(panel.addRow('agent', 'Lead'), 'Hello.');
  panel.setRowText(panel.addRow('you'), 'Hi.');
  panel.setRowText(panel.addRow('agent', 'Lead'), 'How can I help?');
  assert.equal(boxes().length, 3);
  assert.deepEqual(boxes().map(boxText), ['Hello.', 'Hi.', 'How can I help?']);
  panel.setRowText(panel.addRow('agent', 'Bo'), 'Bo here.');
  assert.equal(boxes().length, 4, 'another name is another speaker');
  panel.addDivider('Using on-device voice.');
  panel.setRowText(panel.addRow('agent', 'Bo'), 'Still Bo.');
  assert.equal(boxes().length, 5, 'a divider between them');
});

test('a streaming partial and then its final, inside a joined box, is one line, not two', () => {
  fresh();
  panel.setRowText(panel.addRow('you'), 'I see.');
  const p = panel.pendingRow();
  assert.equal(boxes().length, 1);
  assert.equal(boxText(boxes()[0]), 'I see. (hearing)');
  panel.setRowText(p, 'Tell me', 'partial');
  panel.setRowText(p, 'Tell me another', 'partial');
  assert.deepEqual(panel.keptTurns(), [{ kind: 'you', text: 'I see.', tag: '' }], 'a partial is not kept');
  panel.setRowText(p, 'Tell me another story.');
  assert.equal(boxes().length, 1);
  assert.equal(boxText(boxes()[0]), 'I see. Tell me another story.');
  assert.equal(boxes()[0].querySelector('.lines').children.length, 2, 'two lines, no notes');
  // An agent line streaming in, then cut off after the next joined: the cut
  // line ends its box, the next line moves to a box of its own after it.
  const a = panel.addRow('agent', 'Lead'); panel.setRowText(a, 'Once');
  const b = panel.addRow('agent', 'Lead'); panel.setRowText(b, 'upon');
  panel.setRowText(b, 'upon a time');
  panel.setRowCut(a, 'Once');
  panel.setRowNote(a, 'cut off');
  assert.equal(boxes().length, 3);
  assert.equal(boxText(boxes()[1]), 'Once (you cut it off here)');
  assert.equal(boxes()[1].querySelector('.t').textContent, 'cut off', "the note is the first entry's");
  assert.equal(boxText(boxes()[2]).trim(), 'upon a time');
  assert.equal(boxes()[2].querySelector('.who').textContent, 'Lead');
});

// ---------- a cut-off line ends its box; a note sits after its own line ----------
const linesOf = (b) => b.querySelector('.lines').children;
test('a cut-off line, then the same speaker: two boxes, nothing after the cut marker', () => {
  fresh();
  const a = panel.addRow('agent', 'Lead'); panel.setRowText(a, 'The door swung open');
  panel.setRowCut(a, 'The door swung');
  const b = panel.addRow('agent', 'Lead'); panel.setRowText(b, 'Sorry, go on.');
  assert.equal(boxes().length, 2);
  assert.equal(boxText(boxes()[0]), 'The door swung (you cut it off here)');
  assert.equal(boxText(boxes()[1]), 'Sorry, go on.');
});

test('a noted line, then the same speaker: one box, the note right after the first line and before the second', () => {
  fresh();
  const a = panel.addRow('you'); panel.setRowText(a, 'Is it green?'); panel.setRowNote(a, 'sent while you were still talking');
  const b = panel.addRow('you'); panel.setRowText(b, 'The build.');
  assert.equal(boxes().length, 1, 'a note never ends a box');
  const l = [...linesOf(boxes()[0])];
  assert.deepEqual(l.map((c) => c.className), ['seg', 't', 'seg']);
  assert.equal(l[0], a); assert.equal(l[2], b);
  assert.equal(l[1].textContent, 'sent while you were still talking');
  assert.equal(boxText(boxes()[0]), 'Is it green? The build.');
  assert.deepEqual(notesIn(boxes()[0]).map((t) => t.textContent), ['sent while you were still talking'], 'only that note, none at the end of the box');
  // A note taken back to nothing shows nothing.
  panel.setRowNote(a, '');
  assert.deepEqual(notesIn(boxes()[0]), []);
});

test('a note arriving late on an earlier joined line sits right under that line, in the same box', () => {
  fresh();
  const a = panel.addRow('agent', 'Lead'); panel.setRowText(a, 'First.');
  const b = panel.addRow('agent', 'Lead'); panel.setRowText(b, 'Second.');
  const c = panel.addRow('agent', 'Lead'); panel.setRowText(c, 'Third.');
  const box = boxes()[0], firstTxt = a.querySelector('.txt'), bTxt = b.querySelector('.txt'), cTxt = c.querySelector('.txt');
  panel.setRowNote(b, 'it spoke up');
  assert.equal(boxes().length, 1, 'still one box');
  assert.equal(boxes()[0], box, 'the same box node');
  assert.equal(a.querySelector('.txt'), firstTxt); assert.equal(b.querySelector('.txt'), bTxt); assert.equal(c.querySelector('.txt'), cTxt);
  const l = [...linesOf(box)];
  assert.deepEqual(l.map((x) => x === a ? 'a' : x === b ? 'b' : x === c ? 'c' : x.textContent), ['a', 'b', 'it spoke up', 'c']);
  panel.setRowNote(b, 'it spoke up, 300 ms');
  assert.equal(notesIn(box).length, 1, 'a changed note is the same note, not another');
  // keptTurns reads the lines, not the notes; a row leaves with its note.
  assert.deepEqual(panel.keptTurns().map((t) => t.text), ['First.', 'Second.', 'Third.']);
  panel.removeRow(b);
  assert.deepEqual([...linesOf(box)], [a, c], 'its note went with it');
});

test('a late cut on an earlier joined line splits the box: the same nodes, its own note with each line', () => {
  fresh();
  const a = panel.addRow('agent', 'Lead'); panel.setRowText(a, 'Once upon');
  const b = panel.addRow('agent', 'Lead'); panel.setRowText(b, 'a time.'); panel.setRowNote(b, 'it spoke up');
  const box = boxes()[0], bTxt = b.querySelector('.txt');
  panel.setRowCut(a, 'Once');
  assert.equal(boxes().length, 2);
  assert.equal(boxes()[0], box, 'the box on screen is kept');
  assert.equal(boxText(boxes()[0]), 'Once (you cut it off here)');
  assert.deepEqual(notesIn(boxes()[0]), []);
  assert.equal(boxText(boxes()[1]).trim(), 'a time.');
  assert.equal(b.querySelector('.txt'), bTxt, 'moved, not redrawn');
  assert.deepEqual([...linesOf(boxes()[1])].map((x) => x === b ? 'b' : x.textContent), ['b', 'it spoke up'], 'its note moved with it');
  assert.equal(boxes()[1].querySelector('.who').textContent, 'Lead');
  // The cut line still ends its box for the next line too.
  panel.setRowText(panel.addRow('agent', 'Lead'), 'Go on.');
  assert.equal(boxes().length, 2, 'joins the box after the cut, not the cut one');
});

test('a join keeps the box already on screen: the same nodes, only added to', () => {
  fresh();
  const a = panel.addRow('agent', 'Lead'); panel.setRowText(a, 'First.');
  const box = boxes()[0], who = box.querySelector('.who'), first = box.querySelector('.txt');
  const b = panel.addRow('agent', 'Lead'); panel.setRowText(b, 'Second.');
  assert.equal(boxes().length, 1);
  assert.equal(boxes()[0], box, 'the same box');
  assert.equal(box.querySelector('.who'), who, 'the same name line');
  assert.equal(box.querySelector('.txt'), first, "the same first line's text");
  assert.equal(first.textContent, 'First.');
});

test('a dropped entry leaves the rest of its box; its last entry takes the box with it', () => {
  fresh();
  panel.setRowText(panel.addRow('you'), 'Yes.');
  const p = panel.pendingRow();
  panel.removeRow(p);
  assert.equal(boxes().length, 1);
  assert.equal(boxText(boxes()[0]).trim(), 'Yes.');
  const q = panel.addRow('agent', 'Lead'); panel.setRowNote(q, 'it spoke up');
  panel.removeRow(q);
  assert.equal(boxes().length, 1, 'its box is gone');
});

const notes = notesIn;
test('a held row read out (removeRow) leaves no note and no empty box; a live row taken off mid-box leaves no stray note', () => {
  fresh();
  panel.setRowText(panel.addRow('you'), 'Wait.');
  const held = panel.addRow('agent'); panel.setRowNote(held, 'not read out: you were talking'); panel.setRowText(held, 'The build passed.', 'unsaid');
  panel.removeRow(held);
  assert.equal(boxes().length, 1, 'no empty box left');
  const said = panel.addRow('agent'); panel.setRowText(said, 'The build passed.');
  assert.equal(boxes().length, 2);
  assert.deepEqual(notes(boxes()[1]).map((t) => t.textContent), [], 'the read-out line has no "not read out" note under it');
  const live = panel.addRow('you'); panel.setRowText(live, 'deployment finished', 'partial');
  assert.equal(boxes().length, 3);
  panel.setRowText(panel.addRow('you'), 'Thanks.');
  const live2 = panel.addRow('you'); panel.setRowText(live2, 'and', 'partial');
  panel.removeRow(live);
  panel.removeRow(live2);
  assert.equal(boxText(boxes()[2]).trim(), 'Thanks.');
  assert.equal(notes(boxes()[2]).length, 0, 'no stray note');
});

test('removeRow twice, or on a row it never drew, does nothing', () => {
  fresh();
  const a = panel.addRow('agent', 'Lead'); panel.setRowText(a, 'Hi.');
  panel.removeRow(a);
  assert.doesNotThrow(() => panel.removeRow(a));
  assert.doesNotThrow(() => panel.removeRow(document.createElement('span')));
  assert.equal(boxes().length, 0);
});
