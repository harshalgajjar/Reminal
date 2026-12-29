// Speakable text (internal/client/web/voice/speakable.js): a number with a
// unit is said as words ("61°F" is "61 degrees", "5 km/h" is "5 kilometers
// an hour"), and nothing else that merely looks like a unit changes.
// Run: node --test voice/assets/speakable.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const frame = process.env.VOICE_FRAME || path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'internal', 'client', 'web', 'voice');
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'voice-speakable-'));
fs.writeFileSync(path.join(tmp, 'speakable.mjs'), fs.readFileSync(path.join(frame, 'speakable.js'), 'utf8'));
const { Speakable } = await import(pathToFileURL(path.join(tmp, 'speakable.mjs')));
const say = (text) => new Speakable().take(text);

test('a temperature is said as degrees; Celsius is named, Fahrenheit is plain degrees', () => {
  assert.equal(say('Still 61°F and fair.'), 'Still 61 degrees and fair.');
  assert.equal(say('Down to -5°C, about 23°.'), 'Down to minus 5 degrees Celsius, about 23 degrees.');
  assert.equal(say('It is 1°C out.'), 'It is 1 degree Celsius out.');
  assert.equal(say('About 70 °F today.'), 'About 70 degrees today.');
});

test('a percentage', () => {
  assert.equal(say('Battery at 45%.'), 'Battery at 45 percent.');
  assert.equal(say('Only 1% left.'), 'Only 1 percent left.');
});

test('a speed', () => {
  assert.equal(say('Wind at 20km/h.'), 'Wind at 20 kilometers an hour.');
  assert.equal(say('Wind at 5 km/h.'), 'Wind at 5 kilometers an hour.');
  assert.equal(say('Going 60 mph.'), 'Going 60 miles an hour.');
  assert.equal(say('Just 1 mph.'), 'Just 1 mile an hour.');
  assert.equal(say('Gusts of 3.5m/s.'), 'Gusts of 3.5 meters a second.');
});

test('a distance: one is singular, anything else plural', () => {
  assert.equal(say('It is 1 km away.'), 'It is 1 kilometer away.');
  assert.equal(say('It is 12km away.'), 'It is 12 kilometers away.');
  assert.equal(say('About 3 mi.'), 'About 3 miles.');
  assert.equal(say('Move it 1m left.'), 'Move it 1 meter left.');
  assert.equal(say('A 2 m wall, 40 cm thick, 2mm gaps.'), 'A 2 meters wall, 40 centimeters thick, 2 millimeters gaps.');
});

test('a weight', () => {
  assert.equal(say('It weighs 2kg.'), 'It weighs 2 kilograms.');
  assert.equal(say('Add 1 g of salt and 500g of flour.'), 'Add 1 gram of salt and 500 grams of flour.');
  assert.equal(say('A 1lb bag, a 5 lb bag, 8 oz each.'), 'A 1 pound bag, a 5 pounds bag, 8 ounces each.');
});

test('a volume: mL and ml alike', () => {
  assert.equal(say('Pour 250 mL, then 50ml.'), 'Pour 250 milliliters, then 50 milliliters.');
  assert.equal(say('A 1 L bottle, a 2L jug.'), 'A 1 liter bottle, a 2 liters jug.');
});

test('a size of data', () => {
  assert.equal(say('It needs 1 GB.'), 'It needs 1 gigabyte.');
  assert.equal(say('512MB, 4 KB and 2TB.'), '512 megabytes, 4 kilobytes and 2 terabytes.');
});

test('a time', () => {
  assert.equal(say('It took 5 ms.'), 'It took 5 milliseconds.');
  assert.equal(say('It took 1ms.'), 'It took 1 millisecond.');
  assert.equal(say('Wait 30 s, or 10sec.'), 'Wait 30 seconds, or 10 seconds.');
  assert.equal(say('In 1 min.'), 'In 1 minute.');
  assert.equal(say('It ran 5h, then 2 hr, then 1 hr.'), 'It ran 5 hours, then 2 hours, then 1 hour.');
});

test('power and energy', () => {
  assert.equal(say('A 60W bulb used 1 kWh, the heater 2 kW.'), 'A 60 watts bulb used 1 kilowatt hour, the heater 2 kilowatts.');
});

test('a unit split from its number as the text streams in', () => {
  const s = new Speakable();
  let out = s.push('It took 5 ') + s.push('ms, then 2 ') + s.push('km/h.');
  out += s.end();
  assert.equal(out.trim(), 'It took 5 milliseconds, then 2 kilometers an hour.');
});

test('never touched: a unit with no number, other capitals, words that only contain the letters', () => {
  assert.equal(say('ms'), 'ms');
  assert.equal(say('Open MS Word.'), 'Open M S Word.');
  assert.equal(say('We have 1M users.'), 'We have 1M users.');
  assert.equal(say('It weighs 5KG.'), 'It weighs 5KG.');
  assert.equal(say('A km is short.'), 'A km is short.');
  assert.equal(say('Press m to mute, h for help.'), 'Press m to mute, h for help.');
  assert.equal(say('The 4th of 10 items.'), 'The 4th of 10 items.');
  assert.equal(say('Step 3. g is gravity.'), 'Step 3. g is gravity.');
  assert.equal(say('See src/km/h.go now.'), 'See h.go now.');
});
