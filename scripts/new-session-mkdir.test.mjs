// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Starting a session in a folder that isn't there: the host offers the missing
// folders (missing / missing_under), and an owner page makes them only by
// signing the exact path (SpawnMkdirAction = "spawn-mkdir\n" + cwd). These run
// the page's own code (lifted from app.js) against stand-ins.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');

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

// ---------------------------------------------------------- the owner proof
// signOwnerAction in a vm: WebCrypto is node's, the device key a stand-in.
function signPage() {
  const ctx = {
    console, TextEncoder, TextDecoder, Uint8Array, DataView, Promise, Math, JSON, BigInt, btoa, atob,
    crypto: globalThis.crypto, Date,
    sessionId: 'SESSIONDEF', loadNacl: async () => { throw new Error('no nacl'); },
    loadDeviceKeyPair: async () => ctx.__dk,
  };
  ctx.window = ctx;
  let glue = '';
  for (const n of ['u8ToBase64', 'base64ToU8', 'hexToU8', 'b64URLToStd', 'ed25519FromSeed', 'ed25519Verify',
    'deviceSign', 'ownerTranscript', 'signOwnerAction']) glue += need(n) + '\n';
  glue += 'this.__api = { signOwnerAction, ed25519FromSeed, ed25519Verify, ownerTranscript, base64ToU8 };';
  vm.runInNewContext(glue, ctx);
  return ctx;
}

test('an owner page signs exactly "spawn-mkdir\\n<cwd>" for a chosen machine', async () => {
  const ctx = signPage();
  const { signOwnerAction, ed25519FromSeed, ed25519Verify, ownerTranscript, base64ToU8 } = ctx.__api;
  const seed = new Uint8Array(32); seed[0] = 7;
  ctx.__dk = await (async () => { const k = await ed25519FromSeed(seed); return { pubRaw: new Uint8Array(k.pub), sign: k.sign }; })();

  const cwd = '~/Desktop/server/Explore/Reminal/';
  const action = 'spawn-mkdir\n' + cwd;
  const dirID = 'DIRCHAN1';
  const proof = await signOwnerAction(action, dirID);
  assert.ok(proof && proof.device_pub && proof.device_sig && proof.nonce && typeof proof.unix === 'number');

  // The signature verifies over the SAME transcript the host rebuilds — for
  // this dir id, this action, this nonce and time — and no other.
  const ts = new Uint8Array(8); new DataView(ts.buffer).setBigUint64(0, BigInt(proof.unix), false);
  const tr = await ownerTranscript('reminal-owner-action-v1:', dirID,
    [new TextEncoder().encode(action), base64ToU8(proof.nonce), ts]);
  assert.equal(await ed25519Verify(base64ToU8(proof.device_pub), base64ToU8(proof.device_sig), tr), true);

  // A proof for another path does not verify against this one's transcript.
  const trOther = await ownerTranscript('reminal-owner-action-v1:', dirID,
    [new TextEncoder().encode('spawn-mkdir\n~/elsewhere'), base64ToU8(proof.nonce), ts]);
  assert.equal(await ed25519Verify(base64ToU8(proof.device_pub), base64ToU8(proof.device_sig), trOther), false);

  // No owner key: no proof (the action is not offered).
  ctx.__dk = null;
  assert.equal(await signOwnerAction(action, dirID), null);
});

// ------------------------------------------------- the free viewer's dialog
// spawnOnMachine in a vm, with queryDirectory / confirm / status as stand-ins.
function spawnPage({ confirmYes = true } = {}) {
  const calls = [];
  const status = [];
  const connected = [];
  let next = []; // results/throws for successive queryDirectory calls
  const ctx = {
    console, Array, JSON, Math, Promise, Error, Object, Boolean,
    DIR_SPAWN_TIMEOUT_MS: 20000,
    base64ToU8: (x) => x, b64URLToStd: (x) => x,
    sessionHref: (id) => '/s/' + id,
    confirm: () => confirmYes,
    setStatus: (msg, kind) => status.push({ msg, kind }),
    connectToSpawnedSession: (r) => connected.push(r),
    queryDirectory: async (_pub, opts) => {
      calls.push(opts);
      const step = next.shift();
      if (step && step.throw) throw step.throw;
      return step ? step.value : null;
    },
  };
  ctx.window = ctx;
  let glue = need('spawnOnMachine') + '\n';
  glue += 'this.__run = spawnOnMachine;';
  vm.runInNewContext(glue, ctx);
  return { run: ctx.__run, calls, status, connected, setNext: (arr) => { next = arr; } };
}

test('a missing start folder is offered, then made and started on the owner’s yes', async () => {
  const p = spawnPage({ confirmYes: true });
  const missErr = Object.assign(new Error("~/proj/app: there's no folder there"),
    { reply: { error: "~/proj/app: there's no folder there", missing: ['proj', 'app'], missing_under: '~' } });
  p.setNext([{ throw: missErr }, { value: { id: 'NEWSESS1' } }]);

  await p.run('MACHINE64', 'my mac', null, '~/proj/app');

  assert.equal(p.calls.length, 2, 'it tries again after the yes');
  assert.equal(p.calls[0].spawnMkdir, false, 'the first try does not make folders');
  assert.equal(p.calls[1].spawnMkdir, true, 'the retry asks the host to make them');
  assert.equal(p.calls[1].spawnCwd, '~/proj/app');
  assert.deepEqual(p.connected, [{ id: 'NEWSESS1' }], 'it connects to the session that started');
});

test('declining the offer makes nothing and starts nothing', async () => {
  const p = spawnPage({ confirmYes: false });
  const missErr = Object.assign(new Error("~/proj/app: there's no folder there"),
    { reply: { missing: ['proj', 'app'], missing_under: '~' } });
  p.setNext([{ throw: missErr }]);

  await p.run('MACHINE64', 'my mac', null, '~/proj/app');

  assert.equal(p.calls.length, 1, 'no retry when the person declines');
  assert.equal(p.connected.length, 0);
});

test('an error with no missing folders is not an offer to create', async () => {
  const p = spawnPage({ confirmYes: true });
  const other = Object.assign(new Error('timeout'), { reply: {} });
  p.setNext([{ throw: other }]);

  await p.run('MACHINE64', 'my mac', null, '~/proj/app');

  assert.equal(p.calls.length, 1, 'a non-missing error is not retried');
  assert.equal(p.connected.length, 0);
});
