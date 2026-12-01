// Where a phone plays the agent's voice (internal/client/web/voice/route.js):
// the microphone is opened on the loudspeaker, or a headset or car when one
// is there, and never left to the earpiece; a browser without Chrome for
// Android's list of names keeps its own choice.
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
const { pickRoute, openMic, routeChanged } = await import(pathToFileURL(path.join(tmp, 'route.mjs')));

const mic = (deviceId, label) => ({ kind: 'audioinput', deviceId, label });
const PHONE = [mic('default', 'Default'), mic('s', 'Speakerphone'), mic('e', 'Headset earpiece')];
const AUDIO = { channelCount: 1, echoCancellation: true };

// navigator.mediaDevices, as far as openMic uses it: `lists` are what
// enumerateDevices answers, in turn (the last one again after that); `refuse`
// are the ids that cannot be opened.
function media(lists, refuse = []) {
  const opened = [], stopped = [];
  let n = 0;
  return {
    opened, stopped,
    enumerateDevices: async () => lists[Math.min(n++, lists.length - 1)],
    getUserMedia: async ({ audio }) => {
      const id = audio.deviceId ? audio.deviceId.exact : 'default';
      if (refuse.includes(id)) throw new Error('OverconstrainedError');
      assert.equal(audio.echoCancellation, true, 'the echo canceller stays on');
      opened.push(id);
      const track = { getSettings: () => ({ deviceId: id }), stop: () => stopped.push(id) };
      return { id, getAudioTracks: () => [track], getTracks: () => [track] };
    },
  };
}

test('a phone alone: the loudspeaker, never the earpiece', () => {
  assert.equal(pickRoute(PHONE), 's');
  assert.equal(pickRoute([mic('e', 'Headset earpiece'), mic('s', 'Speakerphone')]), 's');
});

test('a headset or a car comes before the loudspeaker', () => {
  assert.equal(pickRoute([...PHONE, mic('b', 'Bluetooth headset')]), 'b');
  assert.equal(pickRoute([...PHONE, mic('b', 'Bluetooth headset'), mic('u', 'USB audio')]), 'u');
  assert.equal(pickRoute([...PHONE, mic('b', 'Bluetooth headset'), mic('u', 'USB audio'), mic('w', 'Wired headset')]), 'w');
});

test('no list of those names: the choice is left to the browser', () => {
  assert.equal(pickRoute([]), '');
  assert.equal(pickRoute(null), '');
  assert.equal(pickRoute([mic('default', 'Default'), mic('x', 'Built-in Microphone')]), '');
  assert.equal(pickRoute([mic('a', ''), mic('b', '')]), '', 'names still hidden');
  assert.equal(pickRoute([{ kind: 'audiooutput', deviceId: 's', label: 'Speakerphone' }]), '', 'a speaker of that name is not it');
  assert.equal(pickRoute([mic('x', 'Bluetooth headset')]), '', 'one name alone is some other device');
  assert.equal(pickRoute([mic('x', 'My Speakerphone'), mic('e', 'Headset earpiece')]), '', 'only the exact name');
});

test('names already shown: the microphone is opened once, on the loudspeaker', async () => {
  const m = media([PHONE]);
  const s = await openMic(m, AUDIO);
  assert.equal(s.id, 's');
  assert.deepEqual(m.opened, ['s']);
  assert.deepEqual(m.stopped, []);
});

test('names hidden until allowed: opened, read, and opened again on the loudspeaker', async () => {
  const m = media([[mic('', '')], PHONE]);
  const s = await openMic(m, AUDIO);
  assert.equal(s.id, 's');
  assert.deepEqual(m.opened, ['default', 's']);
  assert.deepEqual(m.stopped, ['default'], 'the first one is let go');
});

test('a computer: opened once, as the browser chose', async () => {
  const m = media([[mic('', '')], [mic('default', 'Default'), mic('x', 'Built-in Microphone')]]);
  const s = await openMic(m, AUDIO);
  assert.equal(s.id, 'default');
  assert.deepEqual(m.opened, ['default']);
  assert.deepEqual(m.stopped, []);
});

test('a pick that cannot be opened: the browser\'s own choice, still a microphone', async () => {
  let m = media([PHONE], ['s']);
  assert.equal((await openMic(m, AUDIO)).id, 'default');
  assert.deepEqual(m.opened, ['default']);
  m = media([[mic('', '')], PHONE], ['s']);
  assert.equal((await openMic(m, AUDIO)).id, 'default');
  assert.deepEqual(m.opened, ['default', 'default']);
});

test('a microphone that is not allowed still says so', async () => {
  const m = media([[mic('', '')]], ['default']);
  await assert.rejects(openMic(m, AUDIO), /Overconstrained/);
});

test('a car joining or leaving changes the place picked', async () => {
  const car = [...PHONE, mic('b', 'Bluetooth headset')];
  assert.equal(await routeChanged(media([car]), 's'), 'b');
  assert.equal(await routeChanged(media([PHONE]), 'b'), 's');
  assert.equal(await routeChanged(media([PHONE]), 's'), '');
  assert.equal(await routeChanged(media([[]]), 's'), '', 'no list: nothing to change to');
});
