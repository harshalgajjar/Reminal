// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The viewer's empty lines and its "not connected" line: one sentence per
// idea, no em dash (NS-33).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const WORDS = [
  'No machines yet. Owner-connect to one and it shows up here.',
  'No snippets yet. Tap ✂ to add one.',
  "No recent sessions yet. Connect once and it\\'ll show up here.",
  "This device isn\\'t an owner of any other machines yet. Owner-connect to one and it shows up here.",
  'Not connected. Connect to a session first.',
];
const OLD = /No machines yet —|No snippets yet —|No recent sessions yet —|other machines yet —|Not connected —/;

test('each line is there, word for word', () => {
  for (const w of WORDS) assert.ok(app.includes(w), w);
});

test('none keeps its em dash', () => {
  assert.doesNotMatch(app, OLD);
  assert.equal(app.split('Not connected. Connect to a session first.').length - 1, 2, 'both upload alerts');
});
