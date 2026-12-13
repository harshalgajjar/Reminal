// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The "What's new" panel labels each release with relWhen(published). The
// label should count the reader's own calendar days: a release published late
// last night reads "yesterday" this morning, not "today". This lifts relWhen
// from app.js and runs it against a fixed "now".
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');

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

// "now" fixed at 13 Dec 2026 08:00 local, so the cases read the same in any TZ.
const NOW = new Date(2026, 11, 13, 8, 0).getTime();
class FixedDate extends Date {
  constructor(...a) { if (a.length) super(...a); else super(NOW); }
  static now() { return NOW; }
}

const src = fnSrc(app, 'relWhen');
test('relWhen is in app.js', () => assert.ok(src, 'relWhen found'));

const relWhen = vm.runInNewContext('(' + src + ')', { Date: FixedDate, isNaN });
const at = (...a) => new Date(...a).toISOString();

test('a release counts the reader\'s calendar days', () => {
  // Late last night, read this morning: a calendar day ago.
  assert.equal(relWhen(at(2026, 11, 12, 23, 0)), 'yesterday');
  // Two calendar days back, even though only ~47 hours have passed.
  assert.equal(relWhen(at(2026, 11, 11, 8, 30)), '2 days ago');
  // Earlier today.
  assert.equal(relWhen(at(2026, 11, 13, 0, 5)), 'today');
  // All of yesterday reads "yesterday".
  assert.equal(relWhen(at(2026, 11, 12, 9, 0)), 'yesterday');
  // Further back keeps the plain count up to 30.
  assert.equal(relWhen(at(2026, 10, 20, 12, 0)), '23 days ago');
});

test('empty and invalid give nothing', () => {
  assert.equal(relWhen(''), '');
  assert.equal(relWhen('not a date'), '');
});

test('a future date (clock skew) still reads today', () => {
  assert.equal(relWhen(at(2026, 11, 14, 8, 0)), 'today');
});
