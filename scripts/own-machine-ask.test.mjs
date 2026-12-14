// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Owning a machine from the page: "Done, I ran it" must never end silent (it
// says what it is checking and the result), and the "save it as yours?" step is
// an in-page question with the machine's name, not a native confirm() with a
// raw machine id. These run the page's own functions (lifted from app.js) in a
// vm against a small fake DOM and stand-ins, with window.confirm wired to throw
// so a test fails the moment any path reaches a native confirm.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');

// A machine key (as u8ToBase64 gives one) and the short id a person checks:
// client.ShortMachineID = "mach_" + the first 8 base64url characters.
const MKEY = 'AbCd12Ef34Gh56Ij';
const MSHORT = 'mach_AbCd12Ef';

// fnSrc / constSrc: lift one function or top-level const by name (brace / ;
// matched, quotes and comments skipped). Same approach as key-ask.test.mjs.
function fnSrc(src, name) {
  let start = src.indexOf('async function ' + name + '(');
  if (start < 0) start = src.indexOf('function ' + name + '(');
  if (start < 0) return '';
  let i = src.indexOf('{', start), depth = 0, q = '';
  for (; i < src.length; i++) {
    const ch = src[i];
    if (q) { if (ch === '\\') i++; else if (ch === q) q = ''; continue; }
    if (ch === '/' && src[i + 1] === '/') { i = src.indexOf('\n', i); continue; }
    if (ch === '/' && src[i + 1] === '*') { i = src.indexOf('*/', i) + 1; continue; }
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '{') depth++;
    else if (ch === '}' && --depth === 0) return src.slice(start, i + 1);
  }
  throw new Error(name + ': no end');
}
const need = (name) => { const s = fnSrc(app, name); assert.ok(s, name + ' is in app.js'); return s; };
function constSrc(name) {
  const start = app.indexOf('const ' + name + ' =');
  assert.ok(start >= 0, name + ' is in app.js');
  let i = app.indexOf('=', start) + 1, depth = 0, q = '';
  for (; i < app.length; i++) {
    const ch = app[i];
    if (q) { if (ch === '\\') i++; else if (ch === q) q = ''; continue; }
    if (ch === '/' && app[i + 1] === '/') { i = app.indexOf('\n', i); continue; }
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '{' || ch === '[' || ch === '(') depth++;
    else if (ch === '}' || ch === ']' || ch === ')') depth--;
    else if (ch === ';' && depth === 0) return app.slice(start, i + 1);
  }
  throw new Error(name + ': no end');
}

// A small fake DOM: a Host summary toggle (open/closed) and the host-list box
// whose innerHTML the panel is rendered into.
function fakePage(opts = {}) {
  const hostEl = {
    open: opts.hostOpen !== false,
    title: '',
    _classes: new Set(),
    classList: { toggle(c, on) { if (on === undefined) on = !hostEl._classes.has(c); on ? hostEl._classes.add(c) : hostEl._classes.delete(c); return on; }, contains: (c) => hostEl._classes.has(c) },
    querySelector: () => null, // paintHostMark early-returns with no summary
  };
  const hostList = { innerHTML: '' };
  const store = new Map();
  const document = { getElementById: (id) => ({ host: hostEl, 'host-list': hostList })[id] || null };
  const sessionStorage = { getItem: (k) => (store.has(k) ? store.get(k) : null), setItem: (k, v) => store.set(k, String(v)) };

  // The timer is captured, not fired, so tests control it (root cause of the
  // double own_init the fix removes).
  const timers = [];
  const ctx = {
    console, Math, JSON, Date, Promise, Object, Array, String, Boolean, Error,
    Uint8Array, Map, Set, btoa, TextEncoder,
    document, sessionStorage,
    WebSocket: { OPEN: 1 },
    setTimeout: (fn, ms) => { timers.push({ fn, ms }); return timers.length; },
    clearTimeout: () => {},
    crypto: { getRandomValues: (a) => { a.fill(1); return a; } },
    confirm: () => { throw new Error('native confirm called'); },
    // ---- module state the functions read and write (globals in the vm) ----
    ownNote: '', ownNoteKind: '', ownNoteSession: '', ownNoteStale: false, ownNoteStaleTimer: 0,
    ownNoteUnread: false, ownNoteId: '',
    ownErr: '', ownIdShown: null, ownCopied: false, ownRevealed: false, ownReenroll: false,
    iOwnThisMachine: false, ownChecking: false, ownCheckGen: 0, ownDoneQuietUntil: 0,
    ownAsk: null, ownAskUnread: false, overlayAsk: null, ownFp: null,
    sessionId: 'S1', ws: { readyState: 1, send: (m) => ctx.sent.push(m) }, cryptoKey: null, pinValue: '',
    lastHostInfo: { hostname: 'ns-box.local' }, ownerTimer: 0, kexTimer: 0,
    ownerAttempts: new Map(),
    sent: [],
    // ---- stand-ins for the data / crypto layer (never a real machine) ----
    paintMachineNotice: () => {},
    getPinnedMachine: async () => null,
    loadOwnedMachines: async () => ({}),
    sameKey: (a, b) => a === b,
    pinMachine: async (sid, k) => { ctx.pinned.push([sid, k]); },
    pinnedForAnySession: async () => false,
    findSessionHome: async () => null,
    noteSessionHome: () => {},
    recordOwnedMachineWeb: async () => {},
    ownerAnswerBound: async () => ({}), // verified
    base64ToU8: () => new Uint8Array(32),
    u8ToBase64: () => MKEY,
    loadDeviceKeyPair: async () => ({ pubRaw: new Uint8Array(32) }),
    newEphemeralX25519: async () => ({ pub: new Uint8Array(32) }),
    ownerInitSigs: async () => ({ device_sig: 'd', frames_sig: 'f' }),
    askConnectSaveOwner: async () => false, // overlay path not exercised here
    dbg: () => {},
    pinned: [],
    _timers: timers,
  };
  ctx.window = ctx;
  // renderHost stand-in: the ownership part is ownBlockHTML, the unit under test
  // (renderHost passes it escHTML(name) exactly as the real one does).
  ctx.renderHost = () => { hostList.innerHTML = ctx.ownBlockHTML(ctx.escHTML(ctx.ownMachineName())); };

  let glue = '';
  glue += "const OWN_NOTE_SEEN_KEY = 'reminal.ownNoteSeen';\n";
  glue += 'const OWN_WARNING_HOLD_MS = 15000;\n';
  glue += 'const OWN_DONE_COOLDOWN_MS = 5000;\n';
  glue += constSrc('OWN_NOTE_UNCHECKED') + '\n';
  glue += constSrc('ownNotYet') + '\n';
  // escHTML's regex holds a " that would desync the brace-matcher, so it is
  // defined here rather than lifted (it is a plain HTML escaper, unchanged).
  glue += 'function escHTML(v){return String(v==null?"":v).replace(/[&<>"]/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;",\'"\':"&quot;"}[c]));}\n';
  for (const n of ['ownMachineName', 'ownMachineShortId', 'ownNoteIsWarning', 'ownNoteHTML', 'ownWarnHTML',
    'ownBlockHTML', 'ownNoteSeen', 'markOwnNoteSeen', 'paintHostMark', 'setOwnNote',
    'settleHeldOwnWarning', 'moveOwnCheckOn', 'askSaveOwner', 'pressSaveOwner', 'pressNotNow',
    'ownerAnswerErr', 'ownerAnswerId', 'ownerAnswerKind', 'ownerAnswerNote', 'declined',
    'checkMachineIdentity', 'noteOwnedHere', 'recordFromOwnerAnswer',
    'sendOwnerCheck', 'confirmOwnerHere', 'pressOwnDone']) glue += need(n) + '\n';
  glue += '\nthis.__keep = { ownNotYet, OWN_NOTE_UNCHECKED };\n';
  vm.runInNewContext(glue, ctx);
  Object.assign(ctx, ctx.__keep);
  return ctx;
}

const flush = async () => { for (let i = 0; i < 60; i++) await Promise.resolve(); };

// ---------------------------------------------------------------- 1. Done early
test('Done says "Checking <machine>" then the not-yet line, plain not warning', async () => {
  const c = fakePage();
  c.cryptoKey = 1; c.ownIdShown = 'rmnl_x'; c.ownRevealed = true;
  c.sendOwnerCheck = async () => ({ ok: false, silent: true }); // the machine never answers

  c.pressOwnDone();
  assert.match(c.document.getElementById('host-list').innerHTML, /Checking ns-box</, 'the checking line names the machine');
  assert.doesNotMatch(c.document.getElementById('host-list').innerHTML, /Checking ns-box\./, 'no final period after the name');

  await flush();
  const html = c.document.getElementById('host-list').innerHTML;
  assert.match(html, /ns-box doesn’t list this browser as an owner yet\. Check the command finished, then press Done again\./);
  assert.match(html, /own-note/, 'drawn as a plain own-note');
  assert.doesNotMatch(html, /own-warn/, 'not a warning band');
});

// ---------------------------------------------------------------- 2. socket mid-check
test('a new socket mid-check leaves the not-yet line, not nothing', async () => {
  const c = fakePage();
  c.cryptoKey = 1; c.ownIdShown = 'rmnl_x'; c.ownRevealed = true;
  let release;
  c.sendOwnerCheck = () => new Promise((r) => { release = () => r({ ok: false, silent: true }); });

  c.pressOwnDone();          // a check is now in flight (ownChecking)
  c.moveOwnCheckOn();        // a new socket takes over before it settles
  if (release) release();
  await flush();

  const html = c.document.getElementById('host-list').innerHTML;
  assert.match(html, /ns-box doesn’t list this browser as an owner yet\./, 'the not-yet line is left, not an empty note');
  assert.equal(c.ownChecking, false);
});

// ---------------------------------------------------------------- 3. in-panel question
test('checkMachineIdentity asks in the panel, never a native confirm', async () => {
  const c = fakePage();
  c.cryptoKey = 1; c.ownIdShown = 'rmnl_x'; c.ownRevealed = true;

  const p = c.checkMachineIdentity('S1', MKEY); // resolves only once the person answers
  await flush();
  const html = c.document.getElementById('host-list').innerHTML;
  assert.match(html, /Remember ns-box in this browser\?/, 'the in-page question with the machine name');
  assert.ok(html.includes(MSHORT), 'the short machine id is shown so the person can check it');
  assert.ok(!html.includes(MKEY), 'only the short id, never the full key');
  assert.match(html, /class="own-save">Save</, 'a Save button');
  assert.match(html, /class="own-notnow">Not now</, 'a Not now button');
  assert.doesNotMatch(html, /Done, I ran it/, 'no Done button while the question is open');
  assert.ok(c.ownAsk && c.ownAsk.sid === 'S1', 'a question is open for this session');

  c.pressNotNow(); // clean up the pending promise
  await assert.rejects(p);
});

// ---------------------------------------------------------------- 4. Save → owned
test('Save pins the machine and shows the owned line', async () => {
  const c = fakePage();
  c.cryptoKey = 1; c.ownIdShown = 'rmnl_x'; c.ownRevealed = true;
  const att = { viewerEph: new Uint8Array(32), devicePubRaw: new Uint8Array(32), answered: () => {} };
  c.ownerAttempts.set('ex1', att);
  const done = c.recordFromOwnerAnswer({ ex_id: 'ex1', data: 'x', machine_pub: 'y', machine_sig: 'z', seal: null }, att);
  await flush();
  assert.ok(c.ownAsk, 'the question is open');

  c.pressSaveOwner();
  await done; await flush();

  assert.deepEqual(c.pinned, [['S1', MKEY]], 'pinMachine called with the session and the machine key');
  assert.equal(c.iOwnThisMachine, true);
  assert.match(c.document.getElementById('host-list').innerHTML, /✓ You own this machine/);
});

// ---------------------------------------------------------------- 5. Not now
test('Not now leaves it unsaved and says nothing extra', async () => {
  const c = fakePage();
  c.cryptoKey = 1; c.ownIdShown = 'rmnl_x'; c.ownRevealed = true;
  const att = { viewerEph: new Uint8Array(32), devicePubRaw: new Uint8Array(32), answered: () => {} };
  c.ownerAttempts.set('ex1', att);
  const done = c.recordFromOwnerAnswer({ ex_id: 'ex1', data: 'x', machine_pub: 'y', machine_sig: 'z', seal: null }, att);
  await flush();

  c.pressNotNow();
  await done; await flush();

  assert.equal(c.iOwnThisMachine, false);
  assert.deepEqual(c.pinned, [], 'nothing pinned');
  const html = c.document.getElementById('host-list').innerHTML;
  assert.doesNotMatch(html, /Not saved as yours/, 'no leftover decline note');
  assert.doesNotMatch(html, /own-warn/, 'no warning band');
  assert.match(html, /Done, I ran it/, 'the enroll box and Done are back');
});

// ------------------------------------------------- 6. the short id, no confirm
test('the question shows the short machine id (not the full key), and no confirm(', () => {
  const c = fakePage();
  c.cryptoKey = 1; c.ownIdShown = 'rmnl_x'; c.ownRevealed = true;
  c.ownAsk = { sid: 'S1', sock: c.ws, resolve: () => {}, mid: MSHORT };
  c.renderHost();
  const html = c.document.getElementById('host-list').innerHTML;
  assert.ok(html.includes(MSHORT), 'the short id is shown so the person can check it');
  assert.ok(!html.includes(MKEY), 'the full machine key is never shown');
  const src = fnSrc(app, 'checkMachineIdentity');
  assert.doesNotMatch(src, /confirm\(/, 'checkMachineIdentity calls no native confirm');
  // The short id is the compact client.ShortMachineID form: mach_ + 8 chars.
  assert.match(MSHORT, /^mach_.{8}$/);
  assert.equal(c.ownMachineShortId('AbCd12Ef34Gh56Ij'), MSHORT, 'ownMachineShortId matches ShortMachineID');
});

// ---------------------------------------------------------------- 7. the link
test('the owned line links "Show the command again", and "re-enroll?" is gone', () => {
  const c = fakePage();
  c.iOwnThisMachine = true;
  c.renderHost();
  const html = c.document.getElementById('host-list').innerHTML;
  assert.match(html, /class="own-reenroll">Show the command again</);
  assert.doesNotMatch(html, /re-enroll\?/);
  assert.ok(!app.includes('re-enroll?'), 'app.js no longer has re-enroll?');
});

// ---------------------------------------------------------------- 8. timer fix
test('the silence timer never answers over an arrived reply (no second own_init)', async () => {
  const c = fakePage();
  c.cryptoKey = 1;
  const p = c.sendOwnerCheck(6000);
  await flush();
  assert.equal(c.sent.length, 1, 'one own_init went out');
  const exID = [...c.ownerAttempts.keys()][0];
  const att = c.ownerAttempts.get(exID);

  // The machine answered: recordFromOwnerAnswer removes the attempt first and
  // only resolves the check once the person has answered the open question.
  c.ownerAttempts.delete(exID);
  let resolved;
  p.then((v) => { resolved = v; });

  // The 6 s timer fires while the question is still open.
  c._timers.forEach((t) => t.fn());
  await flush();
  assert.equal(resolved, undefined, 'the timer did not resolve the check to silent');
  assert.equal(c.sent.length, 1, 'and sent no second own_init');

  att.answered({ ok: true });
  await flush();
  assert.deepEqual(resolved, { ok: true }, 'the arrived answer resolves it, once');
});

// ---------------------------------------------------------------- 9. signed words
test('the signed lines appear verbatim, with curly apostrophes', () => {
  assert.ok(app.includes('doesn’t list this browser as an owner yet. Check the command finished, then press Done again.'), 'the not-yet line (curly apostrophe)');
  assert.ok(app.includes('Remember '), 'the Host-panel question');
  assert.ok(app.includes('so next time it can tell it’s the same machine.'), 'the connect-overlay grey line (curly apostrophe)');
  // The new copy carries no straight apostrophe inside its own words.
  assert.ok(!app.includes("doesn't list this browser"), 'no straight apostrophe in the not-yet line');
});
