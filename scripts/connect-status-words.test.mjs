// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The connection status lines every user reads while a connection is made,
// waits or drops (the viewer's status bar and overlay, and the matching lines
// `reminal attach` prints): one sentence each, no em dash, and no protocol or
// internal words a user has no use for ("Handshake", "Agent", "host" for a
// machine). Follows NS-33 (viewer-empty-words.test.mjs). (FI1-2.)
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const viewer = readFileSync(new URL('../internal/client/viewer.go', import.meta.url), 'utf8');

// The new lines, exactly as they appear in source (curly apostrophe and
// ellipsis kept where the file uses them).
const APP_WORDS = [
  'This machine is on an older reminal. Update it (v1.9.1+) to show stats.',
  'No answer. If this machine’s reminal is older than 3.15.6, update it. Retrying…',
  'No answer yet. Retrying…',
  'No answer from this machine. If its reminal is older than 3.15.6, update it.',
  'This machine is too busy to confirm this device right now. Retry, or enter the PIN.',
  'Couldn’t connect as an owner. Enter the PIN, or add this device as an owner.',
  'Waiting for this machine to confirm this device. To connect now, enter its PIN.',
  'This machine is busy. Retrying…',
  // (No "Try again in a few minutes" here any more: on a socket that is up the
  // page keeps trying, as asked, for as long as it stays up.)
  'This machine is busy. Trying again in ',
  'This session’s machine is offline. Waiting…',
  'This session’s machine is offline. Waiting for it to come back…',
];
const VIEWER_WORDS = [
  'this machine is busy; try again in a few minutes',
  'This machine is busy. Trying again in %ds',
  'This session’s machine is offline. Waiting…',
];

// Fragments of the lines as they read before this change. None may survive, in
// either file.
const OLD = /older reminal — update|No answer — if|Handshake timed out|No answer from this machine —|right now — retry|as an owner — enter|as an owner yet — still|Machine is busy —|This machine is busy —|busy — try again|Busy — trying|Agent offline/;

test('each new line is there, word for word', () => {
  for (const w of APP_WORDS) assert.ok(app.includes(w), 'app.js: ' + w);
  for (const w of VIEWER_WORDS) assert.ok(viewer.includes(w), 'viewer.go: ' + w);
});

test('none of the old fragments is left', () => {
  assert.doesNotMatch(app, OLD, 'app.js still has an old status fragment');
  assert.doesNotMatch(viewer, OLD, 'viewer.go still has an old status fragment');
});

test('no setStatus or showOverlay string in app.js holds an em dash', () => {
  const offenders = [];
  const lines = app.split('\n');
  for (let i = 0; i < lines.length; i++) {
    const ln = lines[i];
    // The status-setting call on its own line, or a ternary branch argument
    // ('? ...' / ': ...') that continues such a call onto the next line.
    const isCall = /\b(?:setStatus|showOverlay)\s*\(/.test(ln);
    const isTernaryArg = /^\s*[?:]\s*['"`]/.test(ln);
    if ((isCall || isTernaryArg) && ln.includes('—')) offenders.push((i + 1) + ': ' + ln.trim());
  }
  assert.deepEqual(offenders, [], 'status strings with an em dash:\n' + offenders.join('\n'));
});
