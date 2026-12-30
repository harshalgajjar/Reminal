// What the voice frame's tests (voice/assets/*.test.mjs) share: the frame's
// files loaded from a temp dir of the test's own, stand-ins they have in
// common, and a made-up clock.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

// The frame's own files: internal/client/web/voice, or VOICE_FRAME.
export const frame = process.env.VOICE_FRAME || path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'internal', 'client', 'web', 'voice');

// The frame's files are ES modules named .js, which an older node reads as
// CommonJS: each is copied as .mjs, its imports of its siblings renamed to match.
export const asMjs = (src) => src.replace(/from '\.\/([\w-]+)\.js'/g, "from './$1.mjs'");

// A temp dir of a test's own (voice-<name>-...), removed when the process
// exits. put writes a file in it; copy writes a frame file there as .mjs
// (edit: any further change to its source); load imports a file from it
// (query: added to its URL, a module loaded afresh for each new one).
export function frameDir(name) {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), `voice-${name}-`));
  process.on('exit', () => fs.rmSync(tmp, { recursive: true, force: true }));
  const put = (file, text) => fs.writeFileSync(path.join(tmp, file), text);
  const copy = (file, to = file.replace(/\.js$/, '.mjs'), edit = (s) => s) => put(to, edit(asMjs(fs.readFileSync(path.join(frame, file), 'utf8'))));
  const load = (file, query = '') => import(pathToFileURL(path.join(tmp, file)).href + query);
  return { put, copy, load };
}

// bridge.js as a stand-in: what the frame sends the page, in order, in `sent`.
export const BRIDGE_STUB = 'export const sent = [];\nexport function send(t, d = {}) { sent.push({ t, ...d }); }\n';

// ---------- a made-up clock ----------
// installClock puts it in place of setTimeout and setInterval (performanceNow:
// of performance.now too); `clock` is its time in ms. settleLimit: how many
// timers one advance may run before it fails as timers that never settle.
export let clock = 0;
let timers = [], nextId = 1, limit = Infinity;
export function installClock({ performanceNow = false, settleLimit = Infinity } = {}) {
  limit = settleLimit;
  globalThis.setTimeout = (f, ms = 0) => { const id = nextId++; timers.push({ id, at: clock + Math.max(0, ms), f }); return id; };
  globalThis.clearTimeout = (id) => { timers = timers.filter((x) => x.id !== id); };
  globalThis.setInterval = (f, ms) => { const id = nextId++; const tick = () => { f(); timers.push({ id, at: clock + ms, f: tick }); }; timers.push({ id, at: clock + ms, f: tick }); return id; };
  globalThis.clearInterval = globalThis.clearTimeout;
  if (performanceNow) Object.defineProperty(globalThis, 'performance', { value: { now: () => clock }, configurable: true });
}
// Runs every timer due by t, in order, then stands at t.
export function advanceTo(t) {
  let n = 0;
  for (;;) {
    timers.sort((a, b) => a.at - b.at || a.id - b.id);
    if (!timers.length || timers[0].at > t) break;
    if (++n > limit) throw new Error('timers never settle at ' + clock + ' ms');
    const x = timers.shift();
    clock = Math.max(clock, x.at);
    x.f();
  }
  clock = t;
}
export const advance = (ms) => advanceTo(clock + ms);
// advance, awaiting settle() after each timer and at the end.
export async function advanceSettling(ms, settle) {
  const end = clock + ms;
  for (;;) {
    timers.sort((a, b) => a.at - b.at || a.id - b.id);
    if (!timers.length || timers[0].at > end) break;
    const x = timers.shift();
    clock = Math.max(clock, x.at);
    x.f();
    await settle();
  }
  clock = end;
  await settle();
}
export function clearTimers() { timers = []; }
export function resetClock() { timers = []; clock = 0; }
// Promises settle between a test's steps.
export const settle = async () => { for (let i = 0; i < 10; i++) await null; };
