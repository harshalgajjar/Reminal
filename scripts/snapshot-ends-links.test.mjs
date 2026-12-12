// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A snapshot the page paints never leaves a hyperlink (OSC 8) open for the
// program's output after it. xterm draws every cell written inside a link
// underlined (dashed), and a reset (SGR 0) does not end one: a join's paint
// that left a link open had every character Claude Code wrote after it
// underlined, its prompt, its status line and its shaded prompt blocks.
//
// The fixtures: fixtures/snapshot-link-left-open.vt is a join's paint as the
// machine once made one (the line that ended the link dropped), and
// fixtures/claude-2.1.341-links.raw is Claude Code 2.1.341's own output
// (two answers with links, every link ended), recorded under script(1).
// The page's snapshotPaint (lifted from app.js) is run over the paint, and a
// model of xterm's link state (an OSC 8 with a URI opens one, one without
// ends it, every printed cell takes the link in force) reads what follows.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const leftOpen = readFileSync(new URL('./fixtures/snapshot-link-left-open.vt', import.meta.url));
const claude = readFileSync(new URL('./fixtures/claude-2.1.341-links.raw', import.meta.url));

function lift(name) {
  const start = app.indexOf('function ' + name + '(');
  assert.ok(start >= 0, 'not in the page: ' + name);
  let i = app.indexOf('{', start), d = 0;
  for (; i < app.length; i++) { if (app[i] === '{') d++; else if (app[i] === '}' && --d === 0) break; }
  return new Function(app.slice(start, i + 1) + '\nreturn ' + name + ';')();
}

// cells reads bytes as xterm's parser does for links: how many printed
// (non-space) cells were written inside a link, out of how many, the link
// in force carried from `open` and returned.
function cells(u8, open = false) {
  let printed = 0, linked = 0;
  for (let i = 0; i < u8.length;) {
    const c = u8[i];
    if (c === 0x1b && u8[i + 1] === 0x5d) { // OSC, to BEL or ESC \
      let j = i + 2;
      while (j < u8.length && u8[j] !== 0x07 && !(u8[j] === 0x1b && u8[j + 1] === 0x5c)) j++;
      const body = Buffer.from(u8.subarray(i + 2, j)).toString('latin1');
      if (body.startsWith('8;')) open = body.slice(2).split(';').slice(1).join(';') !== '';
      i = j + (u8[j] === 0x07 ? 1 : 2);
      continue;
    }
    if (c === 0x1b && u8[i + 1] === 0x5b) { // CSI, to its final byte
      let j = i + 2;
      while (j < u8.length && (u8[j] < 0x40 || u8[j] > 0x7e)) j++;
      i = j + 1;
      continue;
    }
    if (c === 0x1b) { i += 2; continue; }
    if (c < 0x20 || c === 0x7f || (c >= 0x80 && c < 0xc0)) { i++; continue; } // controls, UTF-8 continuations
    if (c !== 0x20) { printed++; if (open) linked++; }
    i++;
  }
  return { printed, linked, open };
}

test('the fixture is the fault: its paint leaves a link open, and Claude Code\'s output after it is linked', () => {
  const p = cells(leftOpen);
  assert.equal(p.open, true);
  const alone = cells(claude);
  const after = cells(claude, p.open);
  assert.equal(alone.open, false, 'Claude Code ends its own links');
  assert.ok(after.linked > alone.linked + 200, `linked after the paint ${after.linked}, alone ${alone.linked}`);
});

test('snapshotPaint ends the link: what Claude Code writes after reads as it does alone', () => {
  const snapshotPaint = lift('snapshotPaint');
  const painted = snapshotPaint(new Uint8Array(leftOpen));
  assert.deepEqual([...painted.subarray(0, leftOpen.length)], [...leftOpen], 'the paint itself is untouched');
  const p = cells(painted);
  assert.equal(p.open, false);
  assert.deepEqual(cells(claude, p.open), cells(claude));
});

test('every snapshot the page paints goes through snapshotPaint', () => {
  // The plain snapshot (one frame, its wipe first), the one in parts, and the
  // paced one's screen and its history.
  for (const site of [
    'enqueueData(hasWipeSignature(bytes) ? snapshotPaint(bytes) : bytes)',
    'enqueueData(snapshotPaint(whole))',
    'pendingChunks.push(snapshotPaint(whole))',
    'enqueueData(snapshotPaint(body))',
  ]) assert.ok(app.includes(site), 'not in the page: ' + site);
});
