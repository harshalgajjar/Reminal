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
const { onBluetooth, routePlan, routeNow, changeNote, listsRoutes } = await import(pathToFileURL(path.join(tmp, 'route.mjs')));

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

// ---------- a car that joins or leaves a run under way ----------
test('a car joins a run on the natural voice played through the echo guard: Stop, then Start, is said', () => {
  // Started with nothing connected: the natural voice, guard on, so through its audio element.
  assert.equal(routePlan('kokoro', true, ALONE).direct, false);
  assert.equal(changeNote(routePlan('kokoro', true, CAR), true, true), 'restart');
  assert.equal(changeNote(routePlan('auto', true, CAR), true, true), 'restart');
});

test('a car joins a run on the natural voice played straight through Web Audio: nothing to say', () => {
  assert.equal(changeNote(routePlan('kokoro', true, CAR), true, false), '');
});

test('a car joins a run on the phone\'s own voice: Stop, then Start, is said (Auto), or that it may not be heard (picked)', () => {
  assert.equal(changeNote(routePlan('auto', true, CAR), false, false), 'restart');
  assert.equal(changeNote(routePlan('builtin', true, CAR), false, false), 'own');
});

test('nothing has joined, or no plan: nothing to say', () => {
  assert.equal(changeNote(routePlan('auto', true, ALONE), false, false), '');
  assert.equal(changeNote(routePlan('kokoro', true, ALONE), true, true), '');
  assert.equal(changeNote(null, true, true), '');
});

// ---------- which browsers open the microphone before loading ----------
const UA = {
  chromeAndroid: 'Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Mobile Safari/537.36',
  firefoxAndroid: 'Mozilla/5.0 (Android 14; Mobile; rv:133.0) Gecko/133.0 Firefox/133.0',
  iphone: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1',
  chromeDesktop: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36',
};

test('only Chrome for Android is asked for its list', () => {
  assert.equal(listsRoutes({ userAgent: UA.chromeAndroid, userAgentData: { mobile: true } }), true);
  assert.equal(listsRoutes({ userAgent: UA.firefoxAndroid }), false);
  assert.equal(listsRoutes({ userAgent: UA.iphone }), false);
  assert.equal(listsRoutes({ userAgent: UA.chromeDesktop, userAgentData: { mobile: false } }), false);
  assert.equal(listsRoutes(null), false);
});

// ---------- a car that leaves ----------
test('the car leaves a run played straight through Web Audio with the echo guard wanted: Stop, then Start, is said', () => {
  // Started in the car: direct, though the Echo guard setting is on.
  assert.equal(routePlan('auto', true, CAR).direct, true);
  assert.equal(changeNote(routePlan('auto', true, ALONE), true, false, true), 'left');
});

test('the car leaves a run with the echo guard switched off: nothing to say', () => {
  assert.equal(changeNote(routePlan('auto', true, ALONE), true, false, false), '');
});

test('the car leaves a run on the phone\'s own voice, or one already behind the guard: nothing to say', () => {
  assert.equal(changeNote(routePlan('builtin', true, ALONE), false, false, true), '');
  assert.equal(changeNote(routePlan('kokoro', true, ALONE), true, true, true), '');
});

test('a computer on the natural voice with the echo guard off is never told a car left', () => {
  assert.equal(changeNote(routePlan('auto', false, []), true, false, false), '');
});
