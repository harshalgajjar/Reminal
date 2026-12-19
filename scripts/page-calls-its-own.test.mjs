// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The page calls only what it defines. sendTermReply (app.js) asked
// viewOnly() before putting the terminal's own answer on the socket, and this
// page defines no viewOnly: every answer the terminal gives by itself (a focus
// report, which a program turns on with ?1004h; a DA answer; a cursor
// position) threw a ReferenceError and was lost. The tests that lift
// sendTermReply out of app.js gave it a stand-in viewOnly, so none of them
// could see it.
//
// Here nothing of the page is a stand-in: its scripts run whole, in the order
// index.html loads them, in a vm whose only stand-ins are the browser's (the
// DOM, storage, the terminal library). The terminal's own answer then goes
// through the page's own wiring of xterm (wireTermInput) to its socket. And
// every function the scripts call by name has to be one they define, one of
// the browser's, one bound where it is called (a parameter, a local), or one
// they check for first (typeof name === 'function' && name()).
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const web = new URL('../internal/client/web/', import.meta.url);
const html = readFileSync(new URL('index.html', web), 'utf8');
// The page's scripts, in the order its index.html loads them.
const scripts = [...html.matchAll(/<script data-build="([a-z0-9]+)"><\/script>/g)].map((m) => m[1]);
const sources = scripts.map((s) => ({ name: s + '.js', src: readFileSync(new URL(s + '.js', web), 'utf8') }));

// A browser object nobody here looks at: any property is another one, any
// call or new gives another one. Not a thenable.
function anything() {
  const kept = new Map();
  return new Proxy(function () {}, {
    get(_t, k) {
      if (k === Symbol.toPrimitive) return () => '';
      if (k === Symbol.iterator) return function* () {};
      if (k === 'then') return undefined;
      if (k === 'length') return 0;
      if (!kept.has(k)) kept.set(k, anything());
      return kept.get(k);
    },
    set(_t, k, v) { kept.set(k, v); return true; },
    has() { return true; },
    apply() { return anything(); },
    construct() { return anything(); },
  });
}
const storage = () => {
  const m = new Map();
  return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)), removeItem: (k) => m.delete(k), key: (i) => [...m.keys()][i] ?? null, get length() { return m.size; }, clear: () => m.clear() };
};
class Observer { observe() {} unobserve() {} disconnect() {} }

// The browser, and nothing of the page's.
function browser() {
  const xterm = { onData: null, onUser: null };
  class Terminal {
    constructor() {
      const rest = anything();
      const own = {
        onData: (f) => { xterm.onData = f; return { dispose() {} }; },
        _core: { coreService: { onUserInput: (f) => { xterm.onUser = f; return { dispose() {} }; } } },
      };
      return new Proxy(own, { get: (t, k) => (k in t ? t[k] : rest[k]), set: (t, k, v) => { t[k] = v; return true; } });
    }
  }
  const doc = anything();
  doc.fonts = { ready: Promise.resolve(), load: () => Promise.resolve([]) };
  const ctx = {
    console, TextEncoder, TextDecoder, URL, URLSearchParams, btoa, atob,
    setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {}, queueMicrotask() {},
    requestAnimationFrame: () => 0, cancelAnimationFrame() {}, requestIdleCallback: () => 0,
    location: new URL('https://example.test/'), localStorage: storage(), sessionStorage: storage(),
    document: doc, navigator: anything(), crypto: anything(), indexedDB: anything(), performance: { now: () => 0 },
    matchMedia: () => anything(), getComputedStyle: () => anything(), getSelection: () => anything(),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    customElements: { get: () => undefined, define() {} }, HTMLElement: class {}, Event: class {}, CustomEvent: class {},
    ResizeObserver: Observer, MutationObserver: Observer, IntersectionObserver: Observer,
    AbortController: class { constructor() { this.signal = anything(); } abort() {} },
    BroadcastChannel: class { postMessage() {} addEventListener() {} close() {} },
    Image: class {}, Blob: class {}, FileReader: class {}, Notification: anything(), CSS: anything(),
    screen: anything(), history: anything(), visualViewport: anything(), devicePixelRatio: 1, innerWidth: 1024, innerHeight: 768,
    open() {}, alert() {}, confirm: () => false, prompt: () => null, fetch: () => new Promise(() => {}),
    WebSocket: { CONNECTING: 0, OPEN: 1, CLOSING: 2, CLOSED: 3 },
    Terminal, SearchAddon: anything(),
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  return { ctx, xterm };
}

function loadPage() {
  const { ctx, xterm } = browser();
  for (const { name, src } of sources) vm.runInContext(src, ctx, { filename: name });
  return { ctx, xterm, run: (code) => vm.runInContext(code, ctx) };
}

test('the page\'s scripts load in a browser with nothing of the page stood in', () => {
  assert.ok(scripts.includes('app'), 'index.html loads app.js');
  const { xterm } = loadPage();
  assert.equal(typeof xterm.onData, 'function', 'the page wires the terminal\'s output to its input path');
});

test('the terminal\'s own answers reach a live session, unnumbered', async () => {
  const { ctx, xterm, run } = loadPage();
  const frames = [];
  ctx.sent = (s) => frames.push(JSON.parse(s));
  // A live session: its socket open, authenticated and keyed, its machine
  // there. Sealing is a stand-in that keeps the bytes readable.
  run(`ws = { readyState: WebSocket.OPEN, send: (s) => sent(s), close() {} };
    authed = true; cryptoKey = 'K'; agentLive = true;
    encrypt = async (_k, u8) => 'sealed:' + btoa(String.fromCharCode(...u8));`);
  // The terminal's own answers: xterm gives them to onData with no
  // onUserInput before (a person's key or paste comes after one).
  const answers = ['\x1b[I', '\x1b[O', '\x1b[?1;2c', '\x1b[12;40R'];
  for (const a of answers) {
    assert.doesNotThrow(() => xterm.onData(a), 'the terminal answers ' + JSON.stringify(a));
  }
  await run('sendChain');
  const data = frames.filter((f) => f.type === 'data');
  assert.deepEqual(data.map((f) => atob(f.data.replace(/^sealed:/, ''))), answers, 'every answer went on the socket, sealed, in order');
  for (const f of data) assert.equal(f.seq, undefined, 'never numbered as typing');
});

test('the terminal\'s own answers while the session is not live: dropped, no error', () => {
  const { xterm } = loadPage();
  assert.doesNotThrow(() => xterm.onData('\x1b[I'));
});

// The scripts as tokens: comments, strings, template text and regular
// expressions dropped (a template's ${...} kept), so a word in them is never
// taken for code.
function tokens(src) {
  const out = [];
  const n = src.length;
  const tmpl = []; // per open template: the depth of { inside its current ${
  const last = () => out[out.length - 1] || { p: ';' };
  const regexHere = () => {
    const t = last();
    if (t.p !== undefined) return !/^[)\]}]$/.test(t.p);
    return ['return', 'typeof', 'case', 'in', 'of', 'delete', 'void', 'throw', 'new', 'else', 'do', 'yield', 'await'].includes(t.id);
  };
  for (let i = 0; i < n;) {
    const c = src[i];
    if (/\s/.test(c)) { i++; continue; }
    if (c === '/' && src[i + 1] === '/') { i = src.indexOf('\n', i); if (i < 0) i = n; continue; }
    if (c === '/' && src[i + 1] === '*') { i = src.indexOf('*/', i + 2) + 2; continue; }
    if (c === "'" || c === '"') { let j = i + 1; while (j < n && src[j] !== c) j += src[j] === '\\' ? 2 : 1; out.push({ s: true }); i = j + 1; continue; }
    if (c === '`' || (c === '}' && tmpl.length && tmpl[tmpl.length - 1] === 0)) {
      if (c === '}') tmpl.pop();
      let j = i + 1;
      while (j < n) {
        if (src[j] === '\\') { j += 2; continue; }
        if (src[j] === '`') { j++; break; }
        if (src[j] === '$' && src[j + 1] === '{') { j += 2; tmpl.push(0); break; }
        j++;
      }
      out.push({ s: true }); i = j; continue;
    }
    if (c === '/' && regexHere()) {
      let j = i + 1, cls = false;
      while (j < n) { if (src[j] === '\\') { j += 2; continue; } if (src[j] === '[') cls = true; else if (src[j] === ']') cls = false; else if (src[j] === '/' && !cls) break; j++; }
      j++; while (/[a-z]/.test(src[j] || '')) j++;
      out.push({ s: true }); i = j; continue;
    }
    if (/[A-Za-z_$]/.test(c)) { let j = i + 1; while (j < n && /[\w$]/.test(src[j])) j++; out.push({ id: src.slice(i, j), at: i }); i = j; continue; }
    if (/[0-9]/.test(c)) { let j = i + 1; while (j < n && /[\w.]/.test(src[j])) j++; out.push({ s: true }); i = j; continue; }
    if (tmpl.length && c === '{') tmpl[tmpl.length - 1]++;
    if (tmpl.length && c === '}') tmpl[tmpl.length - 1]--;
    const op = ['...', '?.', '=>'].find((o) => src.startsWith(o, i)) || c;
    out.push({ p: op }); i += op.length;
  }
  return out;
}
const KEYWORDS = new Set(('break case catch class const continue debugger default delete do else export extends finally for function if import in instanceof let new return super switch this throw try typeof var void while with yield await async of static get set').split(' '));

// Every name bound anywhere in the scripts (declared, a parameter, a
// destructured local) and every name called bare, with where.
function bindingsAndCalls(src) {
  const t = tokens(src);
  const bound = new Set();
  const calls = [];
  const group = (k) => { // t[k] opens a bracket: the names in it, where it closes
    const ids = [];
    for (let j = k, d = 0; j < t.length; j++) {
      if (t[j].p && '([{'.includes(t[j].p)) d++;
      else if (t[j].p && ')]}'.includes(t[j].p)) { if (--d === 0) return { ids, end: j }; }
      else if (t[j].id && !(t[j - 1].p === '.' || t[j - 1].p === '?.')) ids.push(t[j].id);
    }
    return { ids, end: t.length };
  };
  const bind = (ids) => ids.forEach((x) => bound.add(x));
  for (let k = 0; k < t.length; k++) {
    const tok = t[k], prev = t[k - 1] || { p: ';' }, next = t[k + 1] || { p: ';' };
    if (!tok.id) {
      if (tok.p === '=>' && prev.p === ')') { let d = 0, j = k - 1; for (; j >= 0; j--) { if (t[j].p === ')') d++; else if (t[j].p === '(' && --d === 0) break; } bind(group(j).ids); }
      continue;
    }
    const id = tok.id;
    if ((id === 'function' || id === 'class') && next.id) bound.add(next.id);
    if (id === 'function') { const j = next.id ? k + 2 : k + 1; if (t[j] && t[j].p === '(') bind(group(j).ids); }
    if (id === 'catch' && next.p === '(') bind(group(k + 1).ids);
    if (id === 'const' || id === 'let' || id === 'var') {
      for (let j = k + 1; ;) {
        if (t[j].id) bound.add(t[j++].id);
        else if (t[j].p === '{' || t[j].p === '[') { const g = group(j); bind(g.ids); j = g.end + 1; }
        else break;
        for (let d = 0; j < t.length; j++) {
          const p = t[j].p;
          if (p && '([{'.includes(p)) d++;
          else if (p && ')]}'.includes(p)) { if (d-- === 0) break; }
          else if (d === 0 && (p === ',' || p === ';' || t[j].id === 'of' || t[j].id === 'in')) break;
        }
        if (t[j] && t[j].p === ',') { j++; continue; }
        break;
      }
    }
    if (next.p === '=>') bound.add(id);
    if (KEYWORDS.has(id) || prev.p === '.' || prev.p === '?.' || next.p !== '(') continue;
    // name(...) { : a method's definition (its parameters bound), not a call.
    const g = group(k + 1);
    if (t[g.end + 1] && t[g.end + 1].p === '{') { bind(g.ids); continue; }
    // typeof name === 'function' && name(): called only where it is defined.
    let guarded = false;
    for (let j = Math.max(0, k - 12); j < k - 1; j++) if (t[j].id === 'typeof' && t[j + 1].id === id) guarded = true;
    if (!guarded) calls.push({ id, at: tok.at });
  }
  return { bound, calls };
}

test('every function the page calls by name is one it defines, the browser\'s, a local, or one it checks for first', () => {
  const { run } = loadPage();
  const all = sources.map((s) => ({ ...s, ...bindingsAndCalls(s.src) }));
  const bound = new Set(all.flatMap((s) => [...s.bound]));
  // What a browser has that this vm does not: named, so a typo is not let by.
  const browserOnly = new Set(['WheelEvent', 'VideoDecoder', 'EncodedVideoChunk', 'RTCPeerConnection', 'createImageBitmap', 'MediaRecorder', 'ClipboardItem', 'CSSStyleSheet',
    'QRCode']); // vendor/qrcode, a script of its own before the page's
  const missing = [];
  for (const s of all) {
    for (const c of s.calls) {
      if (bound.has(c.id) || browserOnly.has(c.id) || c.id in globalThis) continue;
      if (run('typeof ' + c.id) !== 'undefined') continue;
      missing.push(s.name + ':' + s.src.slice(0, c.at).split('\n').length + ' ' + c.id + '()');
    }
  }
  assert.deepEqual(missing, [], 'called by the page and defined nowhere in it');
});
