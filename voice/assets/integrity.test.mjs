// The voice frame's integrity check (internal/client/web/voice/integrity.js)
// against a server that lies: whatever it sends (its own Content-Length, an
// extra chunk, a longer body, a gzip-encoded body), a reader that stops once
// it has the bytes it was told to expect never holds a file that has not
// matched its pinned size and SHA-256. A good file still arrives whole.
// Run: node --test voice/assets/integrity.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import http from 'node:http';
import zlib from 'node:zlib';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const frame = process.env.VOICE_FRAME || path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'internal', 'client', 'web', 'voice');
// The frame's files are ES modules named .js, which an older node reads as
// CommonJS: copied as .mjs to load them here.
import fs from 'node:fs';
import os from 'node:os';
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'voice-integrity-'));
fs.writeFileSync(path.join(tmp, 'hashes.mjs'), fs.readFileSync(path.join(frame, 'hashes.js')));
fs.writeFileSync(path.join(tmp, 'integrity.mjs'), fs.readFileSync(path.join(frame, 'integrity.js'), 'utf8').replace("from './hashes.js'", "from './hashes.mjs'"));
const FILE = 'npm/@ricky0123/vad-web@0.0.31/dist/silero_vad_v5.onnx';
const good = crypto.randomBytes(300000);
const bad = Buffer.from(good); bad[1000] ^= 1;

const bodies = {
  good: [[good.subarray(0, 100000), good.subarray(100000)], { 'content-length': good.length }],
  'gzip good': [[zlib.gzipSync(good)], { 'content-encoding': 'gzip' }],
  'wrong body, short Content-Length': [[bad.subarray(0, 1000)], { 'content-length': 1000 }],
  'wrong body, then an extra chunk': [[bad, Buffer.from('xyz')], {}],
  'good body, then more': [[good, Buffer.from('x')], {}],
  'gzip wrong body': [[zlib.gzipSync(bad)], { 'content-encoding': 'gzip' }],
};

let serving = 'good', requests = 0;
// A server that does ranges, behind a proxy that ends answers early and
// cleanly (no length sent, so nothing says they are short). Asked for the
// whole file, it sends the first half. Asked for the rest from a byte, it
// sends half of that while `cuts` lasts, then all of it; `dead`, it sends
// nothing more at all.
let cuts = 0, dead = false, trickle = 0; // trickle: every answer for the rest is cut after this many bytes
function ranged(req, res) {
  const m = /^bytes=(\d+)-$/.exec(req.headers.range || '');
  if (!m) { res.writeHead(200); res.end(good.subarray(0, good.length >> 1)); return; }
  const part = good.subarray(+m[1]);
  res.writeHead(206, { 'content-range': `bytes ${m[1]}-${good.length - 1}/${good.length}` });
  if (dead) { res.end(); return; }
  if (trickle) { res.end(part.subarray(0, trickle)); return; }
  if (cuts > 0) { cuts--; res.end(part.subarray(0, part.length >> 1)); return; }
  res.end(part);
}

const server = http.createServer(async (req, res) => {
  requests++;
  if (serving === 'ranged') return ranged(req, res);
  const [chunks, headers] = bodies[serving];
  res.writeHead(200, headers);
  for (const c of chunks) { res.write(c); await new Promise((r) => setTimeout(r, 5)); }
  res.end();
});
await new Promise((r) => server.listen(0, '127.0.0.1', r));
const base = `http://127.0.0.1:${server.address().port}`;

globalThis.self = globalThis;
// The Cache API, as a browser has it, enough for integrity.js: a copy is
// stored only once its body has been read to the end without error.
const stored = new Map();
globalThis.caches = { open: async () => ({
  match: async (key) => { const s = stored.get(String(key)); return s && new Response(s.body, { headers: s.headers }); },
  put: async (key, res) => { const headers = [...res.headers]; stored.set(String(key), { body: new Uint8Array(await res.arrayBuffer()), headers }); },
}) };
const settle = () => new Promise((r) => setTimeout(r, 50)); // a store finishes after the read
// The last store done: where a node has Web Locks (as browsers do), the
// file's lock is held until its copy is stored.
const quiet = async () => { await settle(); if (globalThis.navigator && navigator.locks) await navigator.locks.request('reminal-voice:' + FILE, () => {}); };
self.location = new URL(base + '/voice/voice.html');
const { PINNED } = await import(pathToFileURL(path.join(tmp, 'hashes.mjs')));
PINNED[FILE] = [crypto.createHash('sha256').update(good).digest('hex'), good.length];
const integrity = await import(pathToFileURL(path.join(tmp, 'integrity.mjs')));
integrity.guardFetch();

// What a reader like transformers.js ends up holding: it stops at Content-Length.
async function readAsTransformersDoes() {
  await quiet(); stored.clear(); // each case starts from nothing kept
  const res = await fetch(`${base}/voice-assets/${FILE}`);
  const want = +res.headers.get('content-length'), reader = res.body.getReader(), parts = [];
  let n = 0;
  try {
    while (n < want) { const { done, value } = await reader.read(); if (done) break; parts.push(value); n += value.length; }
  } catch (e) { return { refused: e.message }; }
  return { held: Buffer.concat(parts) };
}

for (const name of Object.keys(bodies)) {
  test(name, async () => {
    serving = name;
    const got = await readAsTransformersDoes();
    if (name === 'good' || name === 'gzip good') assert.ok(got.held && got.held.equals(good), 'a good file arrives whole');
    else assert.ok(got.refused, `refused before the reader held ${got.held && got.held.length} bytes`);
  });
}

test('a size probe is answered from the pinned size, with no request', async () => {
  const before = requests;
  const probe = await fetch(`${base}/voice-assets/${FILE}`, { headers: { Range: 'bytes=0-0' } });
  assert.equal(probe.status, 206);
  assert.equal(probe.headers.get('content-range'), `bytes 0-0/${good.length}`);
  const head = await fetch(`${base}/voice-assets/${FILE}`, { method: 'HEAD' });
  assert.equal(head.headers.get('content-length'), String(good.length));
  const part = await fetch(`${base}/voice-assets/${FILE}`, { headers: { Range: 'bytes=10-20' } });
  assert.equal(part.status, 416, 'a part of a file cannot be checked');
  assert.equal(requests, before, 'nothing reached the server');
});

test('a checked copy is kept, a refused one is not, and a copy under another pin is not read', async () => {
  stored.clear();
  serving = 'wrong body, then an extra chunk';
  await fetch(`${base}/voice-assets/${FILE}`).then((r) => r.arrayBuffer()).catch(() => {});
  await settle();
  assert.equal(stored.size, 0, 'nothing kept of a refused file');
  serving = 'good';
  assert.ok(Buffer.from(await (await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer()).equals(good));
  await settle();
  assert.equal(stored.size, 1, 'the checked copy is kept');
  let before = requests;
  assert.ok(Buffer.from(await (await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer()).equals(good));
  assert.equal(requests, before, 'read from the kept copy, no request');
  // The pin changes (a new version of the file): the old copy is not read.
  const old = PINNED[FILE];
  PINNED[FILE] = [crypto.createHash('sha256').update(bad).digest('hex'), bad.length];
  before = requests;
  serving = 'good'; // still the old file on the server: refused against the new pin
  await assert.rejects((await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer());
  assert.equal(requests, before + 1, 'went to the server, not the copy kept under the old pin');
  PINNED[FILE] = old;
});


// ---------- downloads that end early ----------
test('a download that keeps ending early is picked up where it stopped, arrives whole, and is kept', async () => {
  await quiet(); stored.clear();
  serving = 'ranged'; cuts = 2; dead = false;
  integrity.RESUME.waitMs = 1;
  const before = requests;
  const got = Buffer.from(await (await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer());
  assert.ok(got.equals(good), 'the file arrives whole');
  assert.equal(requests - before, 4, 'the file once, then the rest three times');
  await quiet();
  assert.equal(stored.size, 1, 'the checked copy is kept');
});

test('a second start asks the server for nothing', async () => {
  await quiet();
  const before = requests;
  const got = Buffer.from(await (await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer());
  assert.ok(got.equals(good));
  assert.equal(requests, before, 'read from the copy kept, no request');
});

test('a download whose rest never comes is given up on after a few tries, and nothing is kept', async () => {
  await quiet(); stored.clear();
  serving = 'ranged'; cuts = 0; dead = true;
  const before = requests;
  await assert.rejects((await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer(), /Failed to fetch/);
  assert.equal(requests - before, 1 + integrity.RESUME.tries);
  await quiet();
  assert.equal(stored.size, 0);
  dead = false;
});

test('the rest of a file that is not the pinned one is still refused, and nothing is kept', async () => {
  await quiet(); stored.clear();
  serving = 'ranged'; cuts = 0;
  const old = PINNED[FILE];
  PINNED[FILE] = [crypto.createHash('sha256').update(bad).digest('hex'), bad.length];
  await assert.rejects((await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer(), /do not match/);
  PINNED[FILE] = old;
  await quiet();
  assert.equal(stored.size, 0);
});

// ---------- what is already here ----------
const shelf = () => { const m = new Map(); return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)) }; };

test('a start that worked is remembered by its settings, and only those', async () => {
  const store = shelf();
  globalThis.caches.has = async () => true;
  const tiny = integrity.keptKey({ stt: 'tiny', gpu: false }, false);
  assert.equal(await integrity.isKept(store, tiny), false, 'nothing yet');
  integrity.noteKept(store, tiny);
  integrity.noteKept(store, tiny);
  assert.equal(await integrity.isKept(store, tiny), true);
  assert.equal(await integrity.isKept(store, integrity.keptKey({ stt: 'tiny', gpu: false }, true)), false, 'the natural voice was not part of it');
  assert.equal(await integrity.isKept(store, integrity.keptKey({ stt: 'base', gpu: false }, false)), false, 'another hearing model');
  assert.equal(await integrity.isKept(store, integrity.keptKey({ stt: 'tiny', gpu: true }, false)), false, 'the GPU\'s larger files');
});

test('a browser whose stored files were cleared is not told they are there', async () => {
  const store = shelf();
  const key = integrity.keptKey({ stt: 'tiny', gpu: false }, false);
  integrity.noteKept(store, key);
  globalThis.caches.has = async () => false;
  assert.equal(await integrity.isKept(store, key), false);
  globalThis.caches.has = async () => { throw new Error('no'); };
  assert.equal(await integrity.isKept(store, key), false);
  assert.equal(await integrity.isKept({ getItem: () => 'not json', setItem() {} }, key), false);
});

test('after a file\'s hash changes, nothing counts as stored until a start with the new files has worked', async () => {
  const store = shelf();
  globalThis.caches.has = async () => true;
  const s = { stt: 'tiny', gpu: false };
  const before = { 'a.onnx': ['1111', 10], 'b.js': ['2222', 20] };
  const after = { 'a.onnx': ['9999', 12], 'b.js': ['2222', 20] }; // a release with another a.onnx
  integrity.noteKept(store, integrity.keptKey(s, false, before));
  assert.equal(await integrity.isKept(store, integrity.keptKey(s, false, before)), true);
  assert.equal(await integrity.isKept(store, integrity.keptKey(s, false, after)), false, 'the download note, not "stored"');
  integrity.noteKept(store, integrity.keptKey(s, false, after));
  assert.equal(await integrity.isKept(store, integrity.keptKey(s, false, after)), true);
  // The same files listed in another order are the same files.
  assert.equal(integrity.pinsDigest({ 'b.js': ['2222', 20], 'a.onnx': ['1111', 10] }), integrity.pinsDigest(before));
});

test('bytes from the server are counted, bytes from the kept copy are not: a real download is seen as one', async () => {
  await quiet(); stored.clear();
  serving = 'good';
  let n = integrity.fetchedBytes();
  await (await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer();
  assert.equal(integrity.fetchedBytes() - n, good.length, 'the download is counted');
  await quiet();
  n = integrity.fetchedBytes();
  await (await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer();
  assert.equal(integrity.fetchedBytes(), n, 'a read of the kept copy is not');
  // The file's hash changes: the same start downloads again, and it shows.
  const old = PINNED[FILE];
  PINNED[FILE] = [crypto.createHash('sha256').update(bad).digest('hex'), bad.length];
  await (await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer().catch(() => {});
  assert.ok(integrity.fetchedBytes() > n, 'bytes came from the server again');
  PINNED[FILE] = old;
});

test('a proxy that cuts every answer after a little is given up on: a set number of asks, each after a longer wait, then a plain error', async () => {
  await quiet(); stored.clear();
  serving = 'ranged'; cuts = 0; dead = false; trickle = 100;
  const was = { ...integrity.RESUME };
  Object.assign(integrity.RESUME, { max: 5, waitMs: 20, maxWaitMs: 50 });
  const before = requests, t0 = Date.now();
  let err;
  await assert.rejects((await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer(), (e) => { err = e; return true; });
  assert.equal(requests - before, 1 + 5, 'the file once, then the rest five times, and no more');
  assert.ok(Date.now() - t0 >= 20 + 40 + 50 + 50, 'each ask waits longer than the last, up to the longest wait');
  assert.match(integrity.describe(err), new RegExp('^cut short ' + FILE.replace(/[.@/]/g, '.') + '$'), 'said as a download that kept ending early');
  await quiet();
  assert.equal(stored.size, 0, 'nothing kept');
  // Tried afresh on a server that sends it whole: it arrives, and the error is gone.
  trickle = 0; Object.assign(integrity.RESUME, was, { waitMs: 1 });
  assert.ok(Buffer.from(await (await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer()).equals(good));
  assert.doesNotMatch(integrity.describe(new Error('x')), /cut short/);
  await quiet();
});

test('a proxy that cuts every answer after 64 KB: the file stops at its limit of asks, with the plain error, and nothing is kept', async () => {
  await quiet(); stored.clear();
  serving = 'ranged'; cuts = 0; dead = false; trickle = 64 * 1024;
  const was = { ...integrity.RESUME };
  Object.assign(integrity.RESUME, { max: 2, waitMs: 1, maxWaitMs: 5 }); // 300000 bytes would take three more
  const before = requests;
  let err;
  await assert.rejects((await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer(), (e) => { err = e; return true; });
  assert.equal(requests - before, 1 + 2, 'the file once, the rest twice, then no more');
  assert.match(integrity.describe(err), /^cut short /);
  await quiet();
  assert.equal(stored.size, 0);
  // With the limit as shipped, the same proxy is waited out and the file arrives whole.
  Object.assign(integrity.RESUME, was, { waitMs: 1 });
  assert.ok(Buffer.from(await (await fetch(`${base}/voice-assets/${FILE}`)).arrayBuffer()).equals(good));
  trickle = 0;
  await quiet();
});

test('keeping storage for good is asked once there is something to keep, not when it is already kept, and once only where the person is asked', async () => {
  const nav = (userAgent, kept = false) => { const n = { userAgent, asked: 0, storage: { persisted: async () => kept, persist: async () => { n.asked++; return false; } } }; return n; };
  const FIREFOX = 'Mozilla/5.0 (Android 14; Mobile; rv:133.0) Gecko/133.0 Firefox/133.0', CHROME = 'Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Mobile Safari/537.36';
  const firefox = nav(FIREFOX), chrome = nav(CHROME), keptAlready = nav(CHROME, true);
  const a = shelf(), b = shelf(), c = shelf();
  for (let i = 0; i < 3; i++) { await integrity.keepForGood(a, firefox); await integrity.keepForGood(b, chrome); await integrity.keepForGood(c, keptAlready); }
  assert.equal(firefox.asked, 1, 'the person is asked once');
  assert.equal(chrome.asked, 3, 'a browser that decides by itself is asked again while it says no');
  assert.equal(keptAlready.asked, 0, 'already kept: not asked');
  await integrity.keepForGood(shelf(), { userAgent: 'x' }); // no storage manager: nothing happens
});

// Connections first: one may still be busy (the last test refused a body
// the server is still sending), and close() alone waits for it to end.
test.after(() => { server.closeAllConnections(); server.close(); fs.rmSync(tmp, { recursive: true, force: true }); });
