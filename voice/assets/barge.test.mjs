// Talking over a reply (internal/client/web/voice/barge.js): what words said
// over it mean. The one rule conversation.js uses (its own tests run it end
// to end), and any other voice the frame runs.
// Run: node --test voice/assets/barge.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const frame = process.env.VOICE_FRAME || path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'internal', 'client', 'web', 'voice');
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'voice-barge-'));
const copy = (name, to) => fs.writeFileSync(path.join(tmp, to), fs.readFileSync(path.join(frame, name), 'utf8').replace(/from '\.\/([\w-]+)\.js'/g, "from './$1.mjs'"));
copy('tuning.js', 'tuning.mjs');
copy('barge.js', 'barge.mjs');
const { bargeOf } = await import(pathToFileURL(path.join(tmp, 'barge.mjs')));
const { T } = await import(pathToFileURL(path.join(tmp, 'tuning.mjs')));

test('no words yet: none', () => {
  assert.equal(bargeOf('', 500, null), 'none');
  assert.equal(bargeOf(' -- ', 500, null), 'none');
});

test('a backchannel of up to three words only dips its voice', () => {
  for (const s of ['Mm-hm.', 'yeah', 'Okay, right.', 'uh huh', 'got it', 'I see.', 'yeah yeah yeah yeah']) assert.equal(bargeOf(s, 2000, null), 'back', s);
  assert.equal(bargeOf('yeah okay sure right', 2000, null), 'stop', 'four words is talking');
});

test('a stop word stops it at once; a sentence once there is enough speech in it', () => {
  assert.equal(bargeOf('Wait', 50, null), 'stop');
  assert.equal(bargeOf('actually no', 50, null), 'stop');
  assert.equal(bargeOf('what time', T.overlapWordsMs - 1, null), 'wait');
  assert.equal(bargeOf('what time', T.overlapWordsMs, null), 'stop');
  assert.equal(bargeOf('Blue', 2000, null), 'wait', 'one word, not a stop word: not yet');
});

test('its own words back through the mic are an echo, not you', () => {
  const recent = new Set(['the', 'build', 'is', 'green', 'and', 'tests', 'pass']);
  assert.equal(bargeOf('build is green', 2000, recent), 'echo');
  assert.equal(bargeOf('build is green', 2000, null), 'stop', 'with nothing known of the reply, words are you');
  assert.equal(bargeOf('stop the build', 2000, recent), 'stop', 'one meaningful word of its own is not an echo');
});
