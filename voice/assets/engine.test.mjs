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
fs.writeFileSync(path.join(tmp, 'tuning.mjs'), fs.readFileSync(path.join(frame, 'tuning.js')));
fs.writeFileSync(path.join(tmp, 'engine.mjs'), fs.readFileSync(path.join(frame, 'engine.js'), 'utf8').replace("from './tuning.js'", "from './tuning.mjs'"));
const { T } = await import(pathToFileURL(path.join(tmp, 'tuning.mjs')).href);
const engine = await import(pathToFileURL(path.join(tmp, 'engine.mjs')).href);
test.after(() => fs.rmSync(tmp, { recursive: true, force: true }));

const PHONE = 'Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Mobile Safari/537.36';
const DESKTOP = 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36';

// What a browser answers to the two media queries asked: its main pointer,
// and whether any pointer it has is a fine one (a mouse, a trackpad).
const media = (coarse, anyFine) => (q) => (q === '(pointer: coarse)' ? coarse : q === '(any-pointer: fine)' ? anyFine : assert.fail('asked ' + q));

test('a phone is a phone, also when its browser asks for the desktop site', () => {
  assert.equal(engine.isPhone({ userAgent: PHONE, userAgentData: { mobile: true }, maxTouchPoints: 5 }, media(true, false)), true);
  assert.equal(engine.isPhone({ userAgent: PHONE, maxTouchPoints: 5 }), true, 'by its name alone');
  // The desktop site: a computer's name and mobile false, on a touch screen with no mouse.
  const desktopSite = { userAgent: DESKTOP, userAgentData: { mobile: false }, maxTouchPoints: 5 };
  assert.equal(engine.isPhone(desktopSite, media(true, false)), true);
});

test('a computer is not a phone: no touch, a touch screen beside a trackpad, or a tablet with a keyboard and trackpad on', () => {
  const named = { userAgent: DESKTOP, userAgentData: { mobile: false } };
  assert.equal(engine.isPhone({ ...named, maxTouchPoints: 0 }, media(false, true)), false, 'a computer');
  assert.equal(engine.isPhone({ ...named, maxTouchPoints: 10 }, media(false, true)), false, 'a laptop with a touch screen');
  assert.equal(engine.isPhone({ ...named, maxTouchPoints: 10 }, media(true, true)), false, 'touch first, but a trackpad is attached');
  assert.equal(engine.isPhone({ ...named, maxTouchPoints: 0 }, media(true, false)), false, 'no touch points at all');
  assert.equal(engine.isPhone({}), false);
});

test('Auto loads the natural voice on a computer only; a voice picked by name is the one loaded', () => {
  assert.equal(engine.naturalChosen('auto', true), false);
  assert.equal(engine.naturalChosen('auto', false), true);
  assert.equal(engine.naturalChosen('kokoro', true), true);
  assert.equal(engine.naturalChosen('builtin', false), false);
});

test('Auto keeps the natural voice only when it keeps up; picked by name it is kept however slow', () => {
  assert.equal(engine.naturalKept('auto', T.naturalMinSpeed), true);
  assert.equal(engine.naturalKept('auto', T.naturalMinSpeed - 0.1), false);
  assert.equal(engine.naturalKept('auto', 0.3), false, 'a phone');
  assert.equal(engine.naturalKept('kokoro', 0.3), true);
});

test('a natural voice that cannot start at all falls back under Auto, but stays an error picked by name', () => {
  assert.equal(engine.naturalFailFallsBack('auto'), true);
  assert.equal(engine.naturalFailFallsBack('kokoro'), false);
});

test('tight-memory devices (iOS, iPadOS asking for the desktop site) use the smaller hearing model; a Mac does not', () => {
  const IPHONE = 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1';
  const IPAD_DESKTOP = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15';
  const MAC = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15';
  assert.equal(engine.tightMemory({ userAgent: IPHONE, maxTouchPoints: 5 }), true);
  assert.equal(engine.tightMemory({ userAgent: IPAD_DESKTOP, maxTouchPoints: 5 }), true, 'an iPad asks for the desktop site: a Macintosh name with a touch screen');
  assert.equal(engine.tightMemory({ userAgent: MAC, maxTouchPoints: 0 }), false, 'a real Mac has no touch screen');
  assert.equal(engine.tightMemory({ userAgent: DESKTOP }), false);
});

test('one failed line keeps the device\'s voice, and so does any failure once it has spoken', () => {
  for (const choice of ['auto', 'builtin']) {
    for (let misses = 1; misses < T.missesBeforeSwitch; misses++) assert.equal(engine.afterMiss({ choice, spoke: false, misses }), 'stay');
    for (const misses of [1, T.missesBeforeSwitch, 9]) assert.equal(engine.afterMiss({ choice, spoke: true, misses }), 'stay');
  }
});

test('a voice that has said nothing and keeps failing has none: Auto goes to the natural voice, however slow, and never to silence', () => {
  assert.equal(engine.afterMiss({ choice: 'auto', spoke: false, misses: T.missesBeforeSwitch }), 'switch');
  assert.equal(engine.afterMiss({ choice: 'auto', spoke: false, misses: T.missesBeforeSwitch + 3 }), 'switch');
  assert.equal(engine.afterMiss({ choice: 'builtin', spoke: false, misses: T.missesBeforeSwitch }), 'tell');
  // The rule that drops a slow natural voice is for a start, where the device's voice is there instead.
  assert.equal(engine.keepsUp(0.3), false);
  assert.equal(engine.keepsUp(T.naturalMinSpeed), true);
});
