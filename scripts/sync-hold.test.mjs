// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The page holds a synchronized update (ESC[?2026h … ESC[?2026l) and draws
// it whole: pi, inline, redraws its whole history in one such update on a
// change of size, and drawn piece by piece as it came the history was seen
// scrolling past on every switch. The hold (makeSyncHold, lifted from
// app.js) must never hide output for long: an update that never ends is
// drawn after the hold, and a program that never ends its updates waits
// once, not on every frame. Run against attach-no-flash-test for the page.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');

function lift(name) {
  const start = app.indexOf('function ' + name + '(');
  assert.ok(start >= 0, 'not in the page: ' + name);
  let i = app.indexOf('{', start), d = 0;
  for (; i < app.length; i++) { if (app[i] === '{') d++; else if (app[i] === '}' && --d === 0) break; }
  return new Function(app.slice(start, i + 1) + '\nreturn ' + name + ';')();
}
const makeSyncHold = lift('makeSyncHold');
const HOLD = +app.match(/const SYNC_HOLD_MS = (\d+);/)[1];

// A clock the test moves: timers fire when it passes them.
function clock() {
  let now = 0, id = 0;
  const due = new Map();
  return {
    timers: { set: (f, ms) => { due.set(++id, { f, at: now + ms }); return id; }, clear: (i) => { due.delete(i); } },
    advance(ms) {
      now += ms;
      for (const [i, t] of [...due]) if (t.at <= now) { due.delete(i); t.f(); }
    },
    pending: () => due.size,
  };
}
const b = (s) => new TextEncoder().encode(s);
const ON = '\x1b[?2026h', OFF = '\x1b[?2026l';
function hold() {
  const c = clock();
  let released = 0;
  const h = makeSyncHold(HOLD, () => { released++; }, c.timers);
  return { h, c, released: () => released };
}

test('the hold is short: at most a second', () => {
  assert.ok(HOLD > 0 && HOLD <= 1000, `SYNC_HOLD_MS ${HOLD}`);
});

test('an update is held from its start to its end, then drawn', () => {
  const { h, c, released } = hold();
  assert.equal(h.take(b('before')), false);
  assert.equal(h.take(b(ON + '\x1b[2J\x1b[H\x1b[3Jpi 0001')), true);
  for (let i = 2; i < 50; i++) { c.advance(10); assert.equal(h.take(b('\r\npi ' + i)), true, 'piece ' + i); }
  assert.equal(h.take(b('\r\npi 0050' + OFF)), false, 'its end: drawn now');
  assert.equal(c.pending(), 0, 'no timer left behind');
  c.advance(5000);
  assert.equal(released(), 0, 'nothing released late');
});

test('a marker split across chunks is still read', () => {
  const { h } = hold();
  assert.equal(h.take(b('x\x1b[?20')), false);
  assert.equal(h.take(b('26hrest')), true);
  assert.equal(h.take(b('more\x1b[?2')), true);
  assert.equal(h.take(b('026l')), false);
});

test('an update in one chunk is not held at all', () => {
  const { h, c } = hold();
  assert.equal(h.take(b(ON + 'whole' + OFF)), false);
  assert.equal(c.pending(), 0);
});

test('?2026h and never ?2026l: drawn after the hold, and never held again', () => {
  const { h, c, released } = hold();
  assert.equal(h.take(b(ON + 'frame 1')), true);
  c.advance(HOLD - 1);
  assert.equal(released(), 0);
  c.advance(1);
  assert.equal(released(), 1, 'released once the hold runs out');
  assert.equal(h.isOpen(), false);
  // The program goes on opening updates, never ending one: none is held.
  for (let i = 2; i < 100; i++) {
    assert.equal(h.take(b(ON + 'frame ' + i)), false, 'frame ' + i + ' drawn at once');
    c.advance(16);
  }
  assert.equal(released(), 1);
  assert.equal(c.pending(), 0);
});

test('a program that ends its updates again is held again', () => {
  const { h, c } = hold();
  h.take(b(ON + 'stuck'));
  c.advance(HOLD);
  assert.equal(h.take(b(ON + 'still')), false);
  assert.equal(h.take(b(OFF)), false);
  assert.equal(h.take(b(ON + 'next')), true, 'trusted again after an end');
  assert.equal(h.take(b(OFF)), false);
});

test('no markers: nothing is ever held (a program that never sends ?2026)', () => {
  const { h, c } = hold();
  for (let i = 0; i < 200; i++) assert.equal(h.take(b('\x1b[2K\x1b[1A line ' + i + '\r\n')), false);
  assert.equal(c.pending(), 0);
});

test('reset (a switch) drops an open update and its timer', () => {
  const { h, c, released } = hold();
  h.take(b(ON + 'half'));
  h.reset();
  assert.equal(h.isOpen(), false);
  assert.equal(c.pending(), 0);
  c.advance(HOLD * 2);
  assert.equal(released(), 0);
  assert.equal(h.take(b('\x1b[?2026lafter')), false);
});
