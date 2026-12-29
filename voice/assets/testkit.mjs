// What the voice frame's tests share: where the frame's files are, a scratch
// dir for them removed when a file's tests end, a frame file copied there
// loadable as a module, and a made-up clock. Not a test itself (node --test
// voice/assets/*.test.mjs leaves it out).
import { after } from 'node:test';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

// The frame's files (VOICE_FRAME: another copy of them).
export const FRAME = process.env.VOICE_FRAME || path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'internal', 'client', 'web', 'voice');

// scratchDir makes a temp dir named from prefix, removed once every test in
// the file has run.
export function scratchDir(prefix) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
  after(() => fs.rmSync(dir, { recursive: true, force: true }));
  return dir;
}

// copyFrame copies the frame's file name into dir as to (name with .mjs for
// .js by default), its imports of other frame files pointed at their .mjs
// copies. The frame's files are ES modules named .js, which an older node
// reads as CommonJS.
export function copyFrame(dir, name, to = name.replace(/\.js$/, '.mjs')) {
  fs.writeFileSync(path.join(dir, to), fs.readFileSync(path.join(FRAME, name), 'utf8').replace(/from '\.\/([\w-]+)\.js'/g, "from './$1.mjs'"));
}

// ---------- a made-up clock ----------
// useFakeClock puts it in place of setTimeout, clearTimeout, setInterval and
// clearInterval (and performance.now, unless performance is false). Nothing
// runs until advanceTo or advance moves the clock past it. steps: the most
// timers one move may run before it counts as never settling.
export let clock = 0;
let timers = [], nextId = 1, maxSteps = Infinity;

export function useFakeClock({ steps = Infinity, performance = true } = {}) {
  maxSteps = steps;
  globalThis.setTimeout = (f, ms = 0) => { const id = nextId++; timers.push({ id, at: clock + Math.max(0, ms), f }); return id; };
  globalThis.clearTimeout = (id) => { timers = timers.filter((x) => x.id !== id); };
  globalThis.setInterval = (f, ms) => { const id = nextId++; const tick = () => { f(); timers.push({ id, at: clock + ms, f: tick }); }; timers.push({ id, at: clock + ms, f: tick }); return id; };
  globalThis.clearInterval = globalThis.clearTimeout;
  if (performance) Object.defineProperty(globalThis, 'performance', { value: { now: () => clock }, configurable: true });
}

// advanceTo runs every timer due by t, in order, then leaves the clock at t.
export function advanceTo(t) {
  let n = 0;
  for (;;) {
    timers.sort((a, b) => a.at - b.at || a.id - b.id);
    if (!timers.length || timers[0].at > t) break;
    if (++n > maxSteps) throw new Error('timers never settle at ' + clock + ' ms');
    const x = timers.shift();
    clock = Math.max(clock, x.at);
    x.f();
  }
  clock = t;
}

// advance moves the clock on by ms.
export const advance = (ms) => advanceTo(clock + ms);

// dropTimers forgets every timer not yet run.
export function dropTimers() { timers = []; }

// settle lets promises (a text model started again) settle between a test's steps.
export const settle = async () => { for (let i = 0; i < 10; i++) await null; };
