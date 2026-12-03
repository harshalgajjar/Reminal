// The record of which starts have their files stored on this device
// (internal/client/web/voice/stored.js), and asking the browser to keep them.
// Run: node --test voice/assets/stored.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const frame = process.env.VOICE_FRAME || path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'internal', 'client', 'web', 'voice');
// The frame's files are ES modules named .js, which an older node reads as
// CommonJS: copied as .mjs to load them here.
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'voice-stored-'));
for (const f of ['hashes', 'integrity', 'stored']) {
  fs.writeFileSync(path.join(tmp, f + '.mjs'), fs.readFileSync(path.join(frame, f + '.js'), 'utf8').replace(/from '\.\/(hashes|integrity)\.js'/g, "from './$1.mjs'"));
}
globalThis.self = globalThis;
self.location = new URL('http://127.0.0.1/voice/voice.html'); // integrity.js reads it as it loads
globalThis.caches = { has: async () => true };
const stored = await import(pathToFileURL(path.join(tmp, 'stored.mjs')).href);
test.after(() => fs.rmSync(tmp, { recursive: true, force: true }));

const shelf = () => { const m = new Map(); return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)) }; };

test('a start that worked is remembered by its settings, and only those', async () => {
  const store = shelf();
  globalThis.caches.has = async () => true;
  const tiny = stored.keptKey({ stt: 'tiny', gpu: false }, false);
  assert.equal(await stored.isKept(store, tiny), false, 'nothing yet');
  stored.noteKept(store, tiny);
  stored.noteKept(store, tiny);
  assert.equal(await stored.isKept(store, tiny), true);
  assert.equal(await stored.isKept(store, stored.keptKey({ stt: 'tiny', gpu: false }, true)), false, 'the natural voice was not part of it');
  assert.equal(await stored.isKept(store, stored.keptKey({ stt: 'base', gpu: false }, false)), false, 'another hearing model');
  assert.equal(await stored.isKept(store, stored.keptKey({ stt: 'tiny', gpu: true }, false)), false, 'the GPU\'s larger files');
});

test('a browser whose stored files were cleared is not told they are there', async () => {
  const store = shelf();
  const key = stored.keptKey({ stt: 'tiny', gpu: false }, false);
  stored.noteKept(store, key);
  globalThis.caches.has = async () => false;
  assert.equal(await stored.isKept(store, key), false);
  globalThis.caches.has = async () => { throw new Error('no'); };
  assert.equal(await stored.isKept(store, key), false);
  assert.equal(await stored.isKept({ getItem: () => 'not json', setItem() {} }, key), false);
});

test('after a file\'s hash changes, nothing counts as stored until a start with the new files has worked', async () => {
  const store = shelf();
  globalThis.caches.has = async () => true;
  const s = { stt: 'tiny', gpu: false };
  const before = { 'a.onnx': ['1111', 10], 'b.js': ['2222', 20] };
  const after = { 'a.onnx': ['9999', 12], 'b.js': ['2222', 20] }; // a release with another a.onnx
  stored.noteKept(store, stored.keptKey(s, false, before));
  assert.equal(await stored.isKept(store, stored.keptKey(s, false, before)), true);
  assert.equal(await stored.isKept(store, stored.keptKey(s, false, after)), false, 'the download note, not "stored"');
  stored.noteKept(store, stored.keptKey(s, false, after));
  assert.equal(await stored.isKept(store, stored.keptKey(s, false, after)), true);
  // The same files listed in another order are the same files.
  assert.equal(stored.pinsDigest({ 'b.js': ['2222', 20], 'a.onnx': ['1111', 10] }), stored.pinsDigest(before));
});

test('keeping storage for good is asked once there is something to keep, not when it is already kept, and once only where the person is asked', async () => {
  const nav = (userAgent, kept = false) => { const n = { userAgent, asked: 0, storage: { persisted: async () => kept, persist: async () => { n.asked++; return false; } } }; return n; };
  const FIREFOX = 'Mozilla/5.0 (Android 14; Mobile; rv:133.0) Gecko/133.0 Firefox/133.0', CHROME = 'Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Mobile Safari/537.36';
  const firefox = nav(FIREFOX), chrome = nav(CHROME), keptAlready = nav(CHROME, true);
  const a = shelf(), b = shelf(), c = shelf();
  for (let i = 0; i < 3; i++) { await stored.keepForGood(a, firefox); await stored.keepForGood(b, chrome); await stored.keepForGood(c, keptAlready); }
  assert.equal(firefox.asked, 1, 'the person is asked once');
  assert.equal(chrome.asked, 3, 'a browser that decides by itself is asked again while it says no');
  assert.equal(keptAlready.asked, 0, 'already kept: not asked');
  await stored.keepForGood(shelf(), { userAgent: 'x' }); // no storage manager: nothing happens
});


test('starts remembered under an earlier release\'s files are dropped when one is remembered under the new ones', async () => {
  const store = shelf();
  const s = { stt: 'tiny', gpu: false };
  const before = { 'a.onnx': ['1111', 10] }, after = { 'a.onnx': ['9999', 12] };
  stored.noteKept(store, stored.keptKey(s, false, before));
  stored.noteKept(store, stored.keptKey(s, true, before));
  stored.noteKept(store, stored.keptKey(s, false, after));
  stored.noteKept(store, stored.keptKey(s, true, after));
  assert.deepEqual(JSON.parse(store.getItem('reminal.voice.stored')), [stored.keptKey(s, false, after), stored.keptKey(s, true, after)]);
});

test('a worker\'s answer about its files: yes or no as it says, and no when it never says', async () => {
  const yes = stored.storedAnswer(1000); yes.expect(); yes.tell(true);
  const no = stored.storedAnswer(1000); no.expect(); no.tell(false);
  const silent = stored.storedAnswer(20); silent.expect(); // ended before it answered
  assert.equal(await yes.answer, true);
  assert.equal(await no.answer, false);
  assert.equal(await silent.answer, false);
  // An answer that came is not changed by the wait running out afterwards.
  const early = stored.storedAnswer(10); early.expect(); early.tell(true);
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(await early.answer, true);
});

test('a start counts as stored only when every worker that fetched files said so', async () => {
  const t = Promise.resolve(true), f = Promise.resolve(false);
  assert.equal(await stored.allSaidStored([t, t]), true);
  assert.equal(await stored.allSaidStored([t, f]), false, 'a natural voice dropped as too slow still counts');
  assert.equal(await stored.allSaidStored([]), true);
});

test('which starts are remembered: the one that ran on its own files, the one chosen only when a dropped natural voice was stored too', () => {
  const own = 'd|tiny|cpu|own', natural = 'd|tiny|cpu|natural';
  // Auto on a computer whose natural voice was dropped as too slow.
  assert.deepEqual(stored.startsStored({ ran: own, chosen: natural, ranStored: true, allStored: true }), [own, natural]);
  assert.deepEqual(stored.startsStored({ ran: own, chosen: natural, ranStored: true, allStored: false }), [own], 'hearing yes, natural no or silent: the start that works is kept');
  assert.deepEqual(stored.startsStored({ ran: own, chosen: natural, ranStored: false, allStored: false }), []);
  // The start ran as chosen.
  assert.deepEqual(stored.startsStored({ ran: natural, chosen: natural, ranStored: true, allStored: true }), [natural]);
  assert.deepEqual(stored.startsStored({ ran: own, chosen: own, ranStored: false, allStored: false }), []);
});
