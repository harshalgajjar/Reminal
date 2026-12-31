// Talking over a reply (internal/client/web/voice/barge.js): what words said
// over it mean. The one rule conversation.js uses (its own tests run it end
// to end), and any other voice the frame runs.
// Run: node --test voice/assets/barge.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { frameDir } from './testkit.mjs';

const { copy, load } = frameDir('barge');
copy('tuning.js');
copy('barge.js');
const { bargeOf, resumeOf } = await load('barge.mjs');
const { T } = await load('tuning.mjs');

test('no words yet: none', () => {
  assert.equal(bargeOf('', 500, null), 'none');
  assert.equal(bargeOf(' -- ', 500, null), 'none');
});

test('a backchannel of up to three words only dips its voice', () => {
  for (const s of ['Mm-hm.', 'yeah', 'Okay, right.', 'uh huh', 'got it', 'I see.', 'yeah yeah yeah yeah']) assert.equal(bargeOf(s, 2000, null), 'back', s);
  assert.equal(bargeOf('yeah okay sure right', 2000, null), 'stop', 'four words is talking');
});

// Speech to text writes a hum as it hears it: spelled letters ("M a m."),
// or a hum spelled out ("Mhmm.", "Hmmm."). A back-channel the length of a
// real one (about 250 to 500 ms voiced) only dips its voice, whatever the spelling.
test('a hum, however the speech to text spells it, is a backchannel', () => {
  for (const s of ['M a m.', 'M.', 'Mm.', 'Mmm.', 'Mhm.', 'Mhmm.', 'Mm-hmm.', 'Mmhmm', 'Hmm.', 'Hmmm', 'Hm.', 'Uh-huh.', 'Uh huh.', 'Um.', 'Ah.', 'M m.', 'M h m.'])
    for (const ms of [250, 400, 500]) assert.equal(bargeOf(s, ms, null), 'back', `${s} at ${ms} ms`);
});

test('a hum then a stop word, or a real sentence, still stops it', () => {
  assert.equal(bargeOf('M a m, stop.', 400, null), 'stop');
  assert.equal(bargeOf('Mm-hmm, wait.', 400, null), 'stop');
  assert.equal(bargeOf('Make it shorter.', 400, null), 'stop', 'three real words');
  assert.equal(bargeOf('Am I late?', 400, null), 'stop', 'real words around a single letter');
  assert.equal(bargeOf('a b c d e', 400, null), 'stop', 'spelled letters that are no hum are words');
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

test('after a cut-off reply, "go on" or a short backchannel asks for the rest', () => {
  for (const s of ['Go on.', 'go on', 'Continue.', 'Sorry, go on.', 'okay, go ahead', 'You were saying?', ' keep going! ', 'yeah', 'Mm-hm.', 'uh huh']) assert.equal(resumeOf(s, 1000), 'resume', s);
  assert.equal(resumeOf('Go on.', T.resumeWithinMs - 1), 'resume', 'just inside the window');
  for (const s of ['M a m.', 'Mhmm.', 'Mm-hmm.', 'Uh-huh.']) assert.equal(resumeOf(s, 1000), 'resume', `${s}: a hum, as the speech to text spells it`);
});

test('past the window, or a real sentence, is a turn of its own', () => {
  assert.equal(resumeOf('Go on.', T.resumeWithinMs), null, 'past the window');
  assert.equal(resumeOf('yeah', T.resumeWithinMs + 5000), null);
  for (const s of ['What time is it?', 'go on and fix the build', 'yeah okay sure', 'Blue']) assert.equal(resumeOf(s, 1000), null, s);
});

test('no words soon after the cut: it was nothing', () => {
  assert.equal(resumeOf('', 1000), 'nothing');
  assert.equal(resumeOf(' ... ', T.resumeNothingMs - 1), 'nothing');
  assert.equal(resumeOf('', T.resumeNothingMs), null, 'too long ago for a wordless turn');
  assert.equal(resumeOf(null, 1000), 'nothing');
});
