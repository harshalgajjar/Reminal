// The panel: everything shown in voice.html, and nothing else. The
// conversation calls these; none of them decides anything.

import { isPhone as phoneHere, naturalChosen } from './engine.js';
import { keptKey, isKept } from './stored.js';

export const $ = (id) => document.getElementById(id);

// Read once, as the panel loads: a keyboard attached later counts from the next load.
const MOBILE = phoneHere(navigator, (q) => !!self.matchMedia && matchMedia(q).matches);
export const isPhone = MOBILE;

// ---------- status ----------
// cls is one of '', listen, hear, think, speak, duck; it colours the status
// and the viewer's mic button.
let onStatus = () => {};
export function onStatusChange(f) { onStatus = f; }
export function status(text, cls = '') {
  $('state').textContent = text;
  $('hero').dataset.s = cls;
  onStatus(text, cls);
}
export const statusClass = () => $('hero').dataset.s || '';

export function loadingNote(text) { $('load').textContent = text; }

// ---------- controls ----------
// Mode, the one setting shown, applies from the next Start: locked while a
// run runs.
const RUN_LOCKED = ['mode'];

export function startButton({ label, stop = false, disabled = false }) {
  $('go').textContent = label;
  $('go').className = stop ? 'stop' : '';
  $('go').disabled = disabled;
}

// This device's voice running: its Mute and Hold, and the line under Start
// on how to use them (voice.html words it; Mode's line says the rest).
export function showRunning(on) {
  $('mute').hidden = $('hold').hidden = $('hint').hidden = !on;
  RUN_LOCKED.forEach((id) => { $(id).disabled = on; });
  if (!on) { showMuted(false); showHolding(false); }
}
export function lockSettings(on) { RUN_LOCKED.forEach((id) => { $(id).disabled = on; }); }

export function showMuted(on) {
  $('mute').querySelector('span').textContent = on ? 'Unmute' : 'Mute';
  $('mute').classList.toggle('on', on);
}
export function showHolding(on) {
  $('hold').querySelector('span').textContent = on ? 'Holding' : 'Hold';
  $('hold').classList.toggle('stop', on);
}

// ---------- settings ----------
export function settings() {
  return {
    stt: $('stt').value, voice: $('voice').value, who: $('who').value, pace: +$('pace').value,
    gpu: $('gpu').checked, guard: $('guard').checked, nods: $('nod').checked,
  };
}

// Whether Auto picks the natural voice here: a phone makes it at a fraction
// of real time, so Auto uses the device's own voice there.
export function naturalVoiceChosen() {
  return naturalChosen(settings().voice, MOBILE);
}

// What a first start downloads, in MB, from the mirror's manifest: the
// runtimes, voice activity and turn models (50), the hearing model's files
// (4, plus its weights: 8-bit on the CPU, larger with the GPU), and the
// natural voice (93) when it is used. Rounded to the nearest 10.
const MB = { shared: 54, hearing: { base: [63, 154], tiny: [28, 76] }, natural: 93 };
// Settings whose files are all stored here already say so instead.
async function sizeNote() {
  const s = settings(), w = MB.hearing[s.stt.includes('base') ? 'base' : 'tiny'][s.gpu ? 1 : 0];
  const mb = Math.round((MB.shared + w + (naturalVoiceChosen() ? MB.natural : 0)) / 10) * 10;
  const kept = await isKept(localStorage, keptKey(s, naturalVoiceChosen()));
  loadingNote(kept ? 'Voice is stored on this device: nothing to download.' : `First start downloads about ${mb} MB (once; after that it is stored on this device).`);
}

// The GPU by default on a computer that has one (hearing is several times
// faster); not on a phone, where it is a far larger first download.
export async function initSettings() {
  try { if (!MOBILE && 'gpu' in navigator && await navigator.gpu.requestAdapter()) $('gpu').checked = true; } catch (_) {}
  sizeNote();
}

// ---------- the conversation ----------
let agentName = 'Agent';
export function setAgentName(name) { if (name && name.trim()) agentName = name.trim().slice(0, 60); }

function log() {
  const l = $('log');
  const empty = l.querySelector(':scope > .note');
  if (empty) empty.remove();
  return l;
}

// A turn's row: who, what was said, and a line about it. who: a name other
// than the agent's, for a row someone else said. tag: a word the caller
// reads back from keptTurns, if any.
// Rows in a row from the same speaker share one box: the box on screen
// takes the new row's words after a space, as a line already growing does,
// so it grows in place and nothing above it moves. A row is its own part of
// the box (its words, note and tag), so it is filled, cut or dropped alone.
// A row's note shows right after its own line, inside the box, and only
// while it says something. A row cut off ends its box: the speaker's next
// row starts a new one, so nothing follows the cut marker.
const noteOf = new WeakMap(); // a row: its note line, placed right after it while it has words
const segsOf = (lines) => [...lines.children].filter((c) => c.className === 'seg');
const ends = (row) => !!row.querySelector('.cut');
function newBox(kind, name) {
  const box = document.createElement('div');
  box.className = 'turn ' + kind;
  const w = document.createElement('div'), lines = document.createElement('div');
  w.className = 'who';
  w.textContent = name; // a name is text, never markup
  lines.className = 'lines';
  box.appendChild(w);
  box.appendChild(lines);
  return box;
}
export function addRow(kind, who, tag) {
  const name = kind === 'you' ? 'You' : (who && String(who).trim().slice(0, 60)) || agentName;
  const l = log(), last = l.children[l.children.length - 1];
  const rows = last && last.className === 'turn ' + kind && last.querySelector('.who').textContent === name ? segsOf(last.querySelector('.lines')) : null;
  let box = rows && rows.length && !ends(rows[rows.length - 1]) ? last : null;
  const row = document.createElement('span');
  row.className = 'seg';
  if (tag) row.dataset.tag = String(tag);
  if (box) row.appendChild(document.createTextNode(' '));
  const x = document.createElement('span');
  x.className = 'txt';
  row.appendChild(x);
  if (!box) l.appendChild(box = newBox(kind, name));
  box.querySelector('.lines').appendChild(row);
  const t = document.createElement('div');
  t.className = 't';
  noteOf.set(row, t);
  return row;
}
// A row for your words before they are in, so rows keep the order things
// were said even when a later turn's words come back first.
export function pendingRow() { const r = addRow('you'); setRowText(r, '(hearing)', 'partial'); return r; }
export function setRowText(row, text, style = '') { const x = row.querySelector('.txt'); x.textContent = text; x.className = 'txt' + (style ? ' ' + style : ''); }
export function setRowNote(row, text) {
  const t = noteOf.get(row);
  if (!t) return; // a row taken off has none
  t.textContent = text;
  if (!text) t.remove();
  else if (t.parentNode !== row.parentNode && row.parentNode) row.after(t);
}
// A row cut off after later rows joined it: those rows, the same nodes with
// their notes, move to a box of their own right after it. The box on screen
// and every row in it up to this one stay as they are.
function endBoxAt(row) {
  const lines = row.parentNode, box = lines && lines.parentNode;
  if (!box) return;
  const all = segsOf(lines), after = all.slice(all.indexOf(row) + 1);
  if (!after.length) return;
  const next = newBox(box.className.replace(/^turn /, ''), box.querySelector('.who').textContent);
  box.after(next);
  const to = next.querySelector('.lines');
  after.forEach((r) => { const t = noteOf.get(r), shown = t && t.parentNode === lines; to.appendChild(r); if (shown) to.appendChild(t); });
}
// A row's box goes with its last row. Rows leave only through here, so no
// note or empty box is left behind; a row gone already, or never drawn
// here, is nothing to do.
export function removeRow(row) {
  if (!row) return;
  const lines = row.parentNode, box = lines && lines.parentNode, note = noteOf.get(row);
  if (note) note.remove();
  noteOf.delete(row);
  row.remove();
  if (box && !segsOf(lines).length) box.remove();
}
// The agent's words, with what has been heard so far set apart.
export function setRowHeard(row, heard, rest) {
  const x = row.querySelector('.txt');
  x.className = 'txt';
  x.innerHTML = '<span class="said"></span><span class="unsaid"></span>';
  x.querySelector('.said').textContent = heard;
  x.querySelector('.unsaid').textContent = rest;
}
export function setRowCut(row, heard) {
  const x = row.querySelector('.txt');
  x.className = 'txt';
  x.innerHTML = '<span class="said"></span> <span class="cut">(you cut it off here)</span>';
  x.querySelector('.said').textContent = heard || '(nothing yet)';
  endBoxAt(row);
}
// kind 'session': voice talks to someone else from here (keptTurns stops there).
export function addDivider(text, kind) {
  const d = document.createElement('div');
  d.className = 'turn switch';
  if (kind) d.dataset.kind = String(kind);
  d.textContent = text;
  log().appendChild(d);
}

// The rows kept of the conversation with whom voice talks to now: those
// after the last 'session' divider, oldest first, each {kind: 'you' or
// 'agent', text, tag}. A row still being heard or written (partial) is left
// out; a reply cut off keeps what was said of it.
export function keptTurns() {
  const out = [];
  const kids = [...$('log').children];
  for (let i = kids.length - 1; i >= 0; i--) {
    const d = kids[i];
    if (/\bswitch\b/.test(d.className)) { if (d.dataset.kind === 'session') break; continue; }
    const m = /\bturn (you|agent)\b/.exec(d.className);
    const rows = m ? segsOf(d.querySelector('.lines')) : [];
    for (let j = rows.length - 1; j >= 0; j--) {
      const x = rows[j].querySelector('.txt');
      if (!x || /\bpartial\b/.test(x.className)) continue;
      const cut = x.querySelector('.cut') ? x.querySelector('.said') : null;
      const text = String((cut || x).textContent || '').trim();
      if (text) out.unshift({ kind: m[1], text, tag: rows[j].dataset.tag || '' });
    }
  }
  return out;
}

// The conversation follows its newest words (a reply fills in after its row
// is added), unless you have scrolled up to read.
{
  const l = $('log');
  let follow = true;
  l.addEventListener('scroll', () => { follow = l.scrollHeight - l.scrollTop - l.clientHeight < 40; });
  new MutationObserver(() => { if (follow) l.scrollTop = l.scrollHeight; }).observe(l, { childList: true, subtree: true, characterData: true });
}

// A time in a row's note ("started speaking 420 ms after you stopped").
export const msText = (v) => (v == null ? '-' : Math.round(v) + ' ms');
