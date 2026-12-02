// Where a phone plays the agent's voice (internal/client/web/voice/route.js):
// with a car or a Bluetooth headset connected, Auto uses the natural voice,
// played straight through Web Audio; nothing else changes, and no microphone
// is ever named.
// Run: node --test voice/assets/route.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const frame = process.env.VOICE_FRAME || path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'internal', 'client', 'web', 'voice');
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'voice-route-'));
fs.writeFileSync(path.join(tmp, 'route.mjs'), fs.readFileSync(path.join(frame, 'route.js')));
const { onBluetooth, routePlan, routeNow } = await import(pathToFileURL(path.join(tmp, 'route.mjs')));

const mic = (deviceId, label) => ({ kind: 'audioinput', deviceId, label });
// The lists a phone gave, alone and connected to a car.
const ALONE = [mic('default', 'Default'), mic('s', 'Speakerphone'), mic('e', 'Headset earpiece'), { kind: 'audiooutput', deviceId: 'default', label: 'Default' }];
const CAR = [...ALONE, mic('b', 'Bluetooth headset')];
const HIDDEN = [mic('', ''), { kind: 'audiooutput', deviceId: '', label: '' }];
const NOTHING = { there: false, natural: false, direct: false, warn: false };

test('a phone with a car or a Bluetooth headset connected is seen', () => {
  assert.equal(onBluetooth(CAR), true);
});

test('a phone with nothing connected is not', () => {
  assert.equal(onBluetooth(ALONE), false);
});

test('names still hidden, an empty list or no list change nothing', () => {
  for (const list of [HIDDEN, [], null, undefined]) assert.equal(onBluetooth(list), false);
});

test('a computer whose microphone has that name is not a phone in a car', () => {
  assert.equal(onBluetooth([mic('x', 'Built-in Microphone'), mic('b', 'Bluetooth headset')]), false);
});

test('a Bluetooth output alone is not taken for the list of places a call can play', () => {
  assert.equal(onBluetooth([...ALONE, { kind: 'audiooutput', deviceId: 'b', label: 'Bluetooth headset' }]), false);
});

test('in a car, Auto uses the natural voice, played straight through Web Audio', () => {
  assert.deepEqual(routePlan('auto', true, CAR), { there: true, natural: true, direct: true, warn: false });
});

test('in a car, the natural voice someone picked plays straight through Web Audio too', () => {
  assert.deepEqual(routePlan('kokoro', true, CAR), { there: true, natural: false, direct: true, warn: false });
});

test('in a car, someone who picked the phone\'s own voice keeps it and is warned', () => {
  assert.deepEqual(routePlan('builtin', true, CAR), { there: true, natural: false, direct: true, warn: true });
});

test('with nothing connected a phone stays as it was, whatever is picked', () => {
  for (const choice of ['auto', 'kokoro', 'builtin']) assert.deepEqual(routePlan(choice, true, ALONE), NOTHING);
});

test('a computer stays as it was', () => {
  assert.deepEqual(routePlan('auto', false, CAR), NOTHING);
});

test('the browser\'s own list is read, and never a microphone opened', async () => {
  let opened = 0;
  const media = { enumerateDevices: async () => CAR, getUserMedia: async () => { opened++; } };
  assert.deepEqual(await routeNow(media, 'auto', true), { there: true, natural: true, direct: true, warn: false });
  assert.equal(opened, 0);
});

test('a list that cannot be read changes nothing', async () => {
  const media = { enumerateDevices: async () => { throw new Error('no'); } };
  assert.deepEqual(await routeNow(media, 'auto', true), NOTHING);
});
