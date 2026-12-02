// Which engine Auto speaks with (internal/client/web/voice/engine.js): the
// device's own voice on a phone, however the browser names itself, and
// wherever the natural voice cannot keep up; and one failed line never
// moves a run to a voice slower than real time.
// Run: node --test voice/assets/engine.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const frame = process.env.VOICE_FRAME || path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'internal', 'client', 'web', 'voice');
// The frame's files are ES modules named .js, which an older node reads as
// CommonJS: copied as .mjs to load them here.
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'voice-engine-'));
fs.writeFileSync(path.join(tmp, 'engine.mjs'), fs.readFileSync(path.join(frame, 'engine.js')));
const engine = await import(pathToFileURL(path.join(tmp, 'engine.mjs')).href);
test.after(() => fs.rmSync(tmp, { recursive: true, force: true }));

const PHONE = 'Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Mobile Safari/537.36';
const DESKTOP = 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36';

test('a phone is a phone, also when its browser asks for the desktop site', () => {
  assert.equal(engine.isPhone({ userAgent: PHONE, userAgentData: { mobile: true }, maxTouchPoints: 5 }, true), true);
  assert.equal(engine.isPhone({ userAgent: PHONE, maxTouchPoints: 5 }, true), true, 'by its name alone');
  // The desktop site: a computer's name and mobile false, on a touch screen.
  assert.equal(engine.isPhone({ userAgent: DESKTOP, userAgentData: { mobile: false }, maxTouchPoints: 5 }, true), true);
  assert.equal(engine.isPhone({ userAgent: DESKTOP, userAgentData: { mobile: false }, maxTouchPoints: 0 }, false), false, 'a computer');
  assert.equal(engine.isPhone({ userAgent: DESKTOP, userAgentData: { mobile: false }, maxTouchPoints: 10 }, false), false, 'a laptop with a touch screen and a mouse');
  assert.equal(engine.isPhone({}, false), false);
});

test('Auto loads the natural voice on a computer only; a voice picked by name is the one loaded', () => {
  assert.equal(engine.naturalChosen('auto', true), false);
  assert.equal(engine.naturalChosen('auto', false), true);
  assert.equal(engine.naturalChosen('kokoro', true), true);
  assert.equal(engine.naturalChosen('builtin', false), false);
});

test('Auto keeps the natural voice only when it keeps up; picked by name it is kept however slow', () => {
  assert.equal(engine.naturalKept('auto', engine.NATURAL_MIN_SPEED), true);
  assert.equal(engine.naturalKept('auto', engine.NATURAL_MIN_SPEED - 0.1), false);
  assert.equal(engine.naturalKept('auto', 0.3), false, 'a phone');
  assert.equal(engine.naturalKept('kokoro', 0.3), true);
});

test('one failed line keeps the device\'s voice, and so does any failure once it has spoken', () => {
  assert.equal(engine.afterMiss({ choice: 'auto', spoke: false, misses: 1, slow: false }), 'stay');
  assert.equal(engine.afterMiss({ choice: 'builtin', spoke: false, misses: 1, slow: false }), 'stay');
  for (const misses of [1, 2, 9]) {
    assert.equal(engine.afterMiss({ choice: 'auto', spoke: true, misses, slow: false }), 'stay');
    assert.equal(engine.afterMiss({ choice: 'builtin', spoke: true, misses, slow: false }), 'stay');
  }
});

test('a voice that has said nothing and keeps failing: Auto tries the natural voice, unless it is known to be too slow here', () => {
  const n = engine.MISSES_BEFORE_SWITCH;
  assert.equal(engine.afterMiss({ choice: 'auto', spoke: false, misses: n, slow: false }), 'switch');
  assert.equal(engine.afterMiss({ choice: 'auto', spoke: false, misses: n, slow: true }), 'stay');
  assert.equal(engine.afterMiss({ choice: 'builtin', spoke: false, misses: n, slow: false }), 'tell');
});
