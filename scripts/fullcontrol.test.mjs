// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Full control of a Windows computer, the page's side (web/fullcontrol.js,
// and its part of app.js): the act it signs is the helper's own, byte for
// byte (internal/client/fullcontrol_page_test.go holds the same act and has
// the helper's gate take it); the pane's input becomes the helper's
// commands in screen pixels and virtual keys, within the helper's limits;
// notices read in the signed words; and the Host menu shows each state.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import vm from 'node:vm';

const require = createRequire(import.meta.url);
const FC = require('../internal/client/web/fullcontrol.js');
const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const commandsGo = readFileSync(new URL('../internal/helper/commands.go', import.meta.url), 'utf8');

// The source of app.js's function name, up to its matching brace.
function fnSrc(name) {
  let at = app.indexOf('\n    async function ' + name + '(');
  if (at < 0) at = app.indexOf('\n    function ' + name + '(');
  assert.ok(at >= 0, 'app.js has no ' + name);
  // The body's brace: the first after the parameter list.
  let i = app.indexOf('{', app.indexOf(')', at)), depth = 0, q = '';
  for (; i < app.length; i++) {
    const ch = app[i];
    if (q) { if (ch === '\\') i++; else if (ch === q) q = ''; continue; }
    if (ch === '/' && app[i + 1] === '/') { i = app.indexOf('\n', i); continue; }
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '{') depth++;
    else if (ch === '}' && --depth === 0) return app.slice(at, i + 1);
  }
  throw new Error('no end to ' + name);
}

// ------------------------------------------------------------ the act
// The page's own ownerTranscript (app.js), the one every owner proof uses.
const cx = { TextEncoder, crypto: globalThis.crypto, Uint8Array };
vm.createContext(cx);
vm.runInContext(fnSrc('ownerTranscript'), cx);

const hex = (s) => Uint8Array.from(s.match(/../g).map((h) => parseInt(h, 16)));
async function seedKey(seed) {
  const pk8 = new Uint8Array([...hex('302e020100300506032b657004220420'), ...seed]);
  const k = await crypto.subtle.importKey('pkcs8', pk8, { name: 'Ed25519' }, true, ['sign']);
  const jwk = await crypto.subtle.exportKey('jwk', k);
  const pub = Uint8Array.from(Buffer.from(jwk.x, 'base64url'));
  return { pub, sign: async (b) => new Uint8Array(await crypto.subtle.sign({ name: 'Ed25519' }, k, b)) };
}
const b64url = (u) => Buffer.from(u).toString('base64url');

// The same act fullcontrol_page_test.go makes and the helper's gate takes.
const GO_ACT = readFileSync(new URL('../internal/client/fullcontrol_page_test.go', import.meta.url), 'utf8').match(/const pageActVector = `([^`]*)`/)[1];

test('the act the page signs is the helper’s own, byte for byte', async () => {
  const seed = Uint8Array.from({ length: 32 }, (_, i) => i + 1);
  const dev = await seedKey(seed);
  const helperId = 'rmnl_' + b64url(new Uint8Array(32).fill(0x92));
  const { act, transcript } = await FC.buildAct({
    ownerTranscript: cx.ownerTranscript, sign: dev.sign, devicePub: dev.pub, helperId,
    command: 'pointer', args: { x: 10, y: 20, act: 'move' }, actor: '',
    now: 1800000000 * 1000 + 999, random: (n) => Uint8Array.from({ length: n }, (_, i) => i),
  });
  assert.equal(JSON.stringify(act), GO_ACT);
  assert.equal(transcript.length, 32);
  // Another command, other arguments or an actor sign other bytes.
  const other = await FC.buildAct({ ownerTranscript: cx.ownerTranscript, sign: dev.sign, devicePub: dev.pub, helperId, command: 'pointer', args: { x: 11, y: 20, act: 'move' }, actor: '', now: 1800000000000, random: (n) => new Uint8Array(n) });
  assert.notEqual(other.act.sig, act.sig);
});

// helper-plan.md 9b, pinned in internal/helper/passkeys_test.go
// (presenceVectorPrefix, TestPresenceChallengeBytes).
test('the passkey challenge is the helper’s pinned one', async () => {
  const seq = (from) => Uint8Array.from({ length: 32 }, (_, i) => from + i);
  const helperPub = seq(0x00), devicePub = seq(0x40), nonce = seq(0x80);
  const T = await FC.actTranscript(cx.ownerTranscript, helperPub, 'start', '{"session_key":"AAAA"}', '', nonce, 1800000000);
  assert.equal(Buffer.from(T).toString('hex'), '7a14700b5142ad1dc3d1557fd9b3d2c1e0e1206bb43210a121f76026eaa73917');
  const C = await FC.presenceChallenge(cx.ownerTranscript, T, devicePub);
  assert.equal(Buffer.from(C).toString('hex'), 'dd136e64fc88cb77d53012316eb25ec66cf38bcfee12dd4a446116d80ba19374');
  assert.equal(FC.b64url(C), '3RNuZPyIy3fVMBIxbrJexmzzi8_uEt1KRGEW2Auhk3Q');
  // A pair's create signs the challenge of the act with no arguments.
  const T0 = await FC.actTranscript(cx.ownerTranscript, helperPub, 'pair', '', '', nonce, 1800000000);
  const R = await FC.registrationChallenge(cx.ownerTranscript, helperPub, 'pair', '', nonce, 1800000000, devicePub);
  assert.deepEqual(R, await FC.presenceChallenge(cx.ownerTranscript, T0, devicePub));
});

test('passkey answers go as the helper reads them: base64url, no padding', () => {
  const buf = (n) => Uint8Array.from({ length: n }, (_, i) => 250 - i).buffer;
  const a = FC.assertionFields({ rawId: buf(16), response: { authenticatorData: buf(37), clientDataJSON: buf(5), signature: buf(64) } });
  assert.deepEqual(Object.keys(a), ['cred_id', 'auth_data', 'client_data', 'sig']);
  for (const v of Object.values(a)) assert.match(v, /^[A-Za-z0-9_-]+$/);
  const p = FC.passkeyFields({ rawId: buf(16), response: { getPublicKey: () => buf(44), getPublicKeyAlgorithm: () => -8, getAuthenticatorData: () => buf(80), clientDataJSON: buf(9) } });
  assert.deepEqual(Object.keys(p), ['cred_id', 'public_key', 'alg', 'auth_data', 'client_data']);
  assert.equal(p.alg, -8);
});

test('a pair’s refusals in the signed words', () => {
  assert.equal(FC.pairError('the code does not match', 'winbox'), 'That code doesn’t match. Check it on winbox and try again');
  assert.equal(FC.pairError('the code has expired or was used: run reminal-helper pair on that computer for a new one', 'winbox'), 'That code has run out. Run reminal helper pair on winbox for a new one');
  assert.equal(FC.pairError(FC.PAIR_HAS, 'winbox'), '');
  // The helper's own strings, so a change there shows here.
  const pk = readFileSync(new URL('../internal/helper/passkeys.go', import.meta.url), 'utf8');
  assert.ok(pk.includes('"the code does not match"'));
  assert.ok(pk.includes('"the code has expired or was used: run reminal-helper pair on that computer for a new one"'));
  assert.ok(pk.includes('"' + FC.PAIR_HAS + '"'));
});

test('the refusals the page acts on are the helper’s own', () => {
  const ctl = ['control.go', 'webauthn.go', 'host.go'].map((f) => readFileSync(new URL('../internal/helper/' + f, import.meta.url), 'utf8')).join('\n');
  for (const k of ['FC_ERR_NO_SESSION', 'FC_ERR_SESSION_ENDED', 'FC_ERR_NO_PASSKEY', 'FC_ERR_UNKNOWN_KEY']) {
    const s = app.match(new RegExp('const ' + k + " = '([^']*)'"))[1];
    assert.ok(ctl.includes('"' + s + '"'), k + ': ' + s);
  }
});

// A start and an agents allow ask the passkey with user verification
// required (the helper refuses either on a touch alone); a revoke asks it
// as preferred.
test('start and agent_allow ask the passkey for user verification', () => {
  assert.match(fnSrc('fcAuthorize'), /userVerification: opts\.presence === 'uv' \? 'required' : 'preferred'/);
  assert.match(fnSrc('fcOpen'), /fcSend\([^;]*'start'[^;]*\{ presence: 'uv' \}\)/);
  assert.match(fnSrc('fcAgentsOn'), /'agent_allow'[^;]*\{ presence: 'uv' \}\)/);
  assert.match(fnSrc('fcRemove'), /'revoke'[^;]*\{ presence: 'up' \}\)/);
  assert.ok(!/'start'[^;]*presence: 'up'/.test(app), 'no start asks for a touch alone');
});

test('an act with no arguments or actor leaves them out, as the helper’s does', async () => {
  const dev = await seedKey(new Uint8Array(32).fill(7));
  const { act } = await FC.buildAct({ ownerTranscript: cx.ownerTranscript, sign: dev.sign, devicePub: dev.pub, helperId: 'rmnl_' + b64url(new Uint8Array(32).fill(1)), command: 'hello', args: {}, actor: '', now: 0, random: (n) => new Uint8Array(n) });
  assert.ok(!('args' in act) && !('actor' in act));
  const ag = await FC.buildAct({ ownerTranscript: cx.ownerTranscript, sign: dev.sign, devicePub: dev.pub, helperId: 'rmnl_' + b64url(new Uint8Array(32).fill(1)), command: 'frame', args: { max_width: 800 }, actor: 'agent:bob', now: 0, random: (n) => new Uint8Array(n) });
  assert.equal(ag.act.actor, 'agent:bob');
  assert.equal(ag.act.args, '{"max_width":800}');
});

test('a full-control id is rmnl_ and a 32-byte key', () => {
  const good = 'rmnl_' + b64url(new Uint8Array(32).fill(3));
  assert.equal(FC.parseHelperId(good).length, 32);
  assert.equal(FC.parseHelperId(' ' + good + ' ').length, 32);
  for (const bad of ['', 'rmnl_', 'dv_' + good.slice(5), good + 'A', good.slice(0, -1), 'rmnl_' + '+'.repeat(43), '<b>']) {
    assert.equal(FC.parseHelperId(bad), null, bad);
  }
});

// ----------------------------------------------------- the helper's limits
test('the page keeps to the helper’s own limits', () => {
  const lim = (name) => Number((commandsGo.match(new RegExp('\\b' + name + '\\s*=\\s*([0-9]+)')) || [])[1]);
  assert.equal(FC.LIMITS.maxFrameWidth, lim('MaxFrameWidth'));
  assert.equal(FC.LIMITS.maxCoord, lim('MaxCoord'));
  assert.equal(FC.LIMITS.maxWheel, lim('MaxWheel'));
  assert.equal(FC.LIMITS.maxTextRunes, lim('MaxTextRunes'));
});

// ------------------------------------------------------------- pointer
test('a point in the frame is the screen pixel under it', () => {
  const s = { w: 1600, h: 900 };
  assert.deepEqual(FC.toScreen(0, 0, s), { x: 0, y: 0 });
  assert.deepEqual(FC.toScreen(1, 1, s), { x: 1599, y: 899 });
  assert.deepEqual(FC.toScreen(0.5, 0.5, s), { x: 800, y: 450 });
  assert.deepEqual(FC.toScreen(-1, 2, s), { x: 0, y: 899 });
  assert.deepEqual(FC.toScreen(1, 1, { w: 70000, h: 70000 }), { x: 32767, y: 32767 });
});

test('a click is a move, then a press and release per click, with its button', () => {
  const st = { screen: { w: 1000, h: 500 }, scale: 1 };
  assert.deepEqual(FC.inputActs({ kind: 'click', x: 0.1, y: 0.2 }, st), [
    ['pointer', { x: 100, y: 100, act: 'move' }],
    ['pointer', { x: 100, y: 100, act: 'down', button: 'left' }],
    ['pointer', { x: 100, y: 100, act: 'up', button: 'left' }],
  ]);
  const dbl = FC.inputActs({ kind: 'click', x: 0, y: 0, button: 'right', count: 2 }, st);
  assert.equal(dbl.length, 5);
  assert.ok(dbl.slice(1).every(([, a]) => a.button === 'right'));
  assert.equal(FC.inputActs({ kind: 'click', x: 0, y: 0, count: 9 }, st).length, 7); // at most a triple click
});

test('a drag presses where it begins, moves, and lets go where it ends', () => {
  const st = { screen: { w: 1000, h: 1000 }, scale: 1 };
  const begin = FC.inputActs({ kind: 'drag', phase: 'begin', x: 0.1, y: 0.1 }, st);
  assert.deepEqual(begin.map(([, a]) => a.act), ['move', 'down']);
  const move = FC.inputActs({ kind: 'drag', phase: 'move', path: [[0.2, 0.2], [0.3, 0.3]] }, st);
  assert.deepEqual(move.map(([, a]) => [a.act, a.x]), [['move', 200], ['move', 300]]);
  const end = FC.inputActs({ kind: 'drag', phase: 'end', x: 0.5, y: 0.5, path: [[0.4, 0.4]] }, st);
  assert.deepEqual(end.map(([, a]) => a.act), ['move', 'move', 'up']);
  const whole = FC.inputActs({ kind: 'drag', path: [[0, 0], [0.5, 0.5], [1, 1]] }, st);
  assert.deepEqual(whole.map(([, a]) => a.act), ['move', 'down', 'move', 'move', 'up']);
});

test('a scroll is the wheel, in notches, the way Windows turns it', () => {
  const st = { screen: { w: 1000, h: 1000 }, scale: 2 };
  // 200 window pixels at 2 per CSS pixel = 100 CSS pixels = one notch down.
  const down = FC.inputActs({ kind: 'scroll', x: 0.5, y: 0.5, dx: 0, dy: 200 }, st);
  assert.deepEqual(down[1], ['pointer', { x: 500, y: 500, act: 'wheel', delta: -120 }]);
  const up = FC.inputActs({ kind: 'scroll', x: 0.5, y: 0.5, dx: 0, dy: -200 }, st);
  assert.equal(up[1][1].delta, 120);
  // A small one is kept until it adds up, never lost.
  const st2 = { screen: { w: 10, h: 10 }, scale: 1 };
  assert.deepEqual(FC.inputActs({ kind: 'scroll', x: 0, y: 0, dy: 0.5 }, st2), []);
  assert.equal(FC.inputActs({ kind: 'scroll', x: 0, y: 0, dy: 0.5 }, st2)[1][1].delta, -1);
  // Within the helper's limit.
  assert.equal(FC.inputActs({ kind: 'scroll', x: 0, y: 0, dy: 1e6 }, { screen: st.screen, scale: 1 })[1][1].delta, -2400);
  // Phase-only ends carry nothing.
  assert.deepEqual(FC.inputActs({ kind: 'scroll', x: 0, y: 0, dx: 0, dy: 0, phase: 'end' }, st2), []);
});

// ---------------------------------------------------------------- keys
test('a chord is its virtual keys, Cmd as Ctrl', () => {
  assert.deepEqual(FC.chordVKs('ctrl+shift+t'), [0x11, 0x10, 0x54]);
  assert.deepEqual(FC.chordVKs('cmd+c'), [0x11, 0x43]);
  assert.deepEqual(FC.chordVKs('return'), [0x0D]);
  assert.deepEqual(FC.chordVKs('delete'), [0x08]);
  assert.deepEqual(FC.chordVKs('forwarddelete'), [0x2E]);
  assert.deepEqual(FC.chordVKs('shift+tab'), [0x10, 0x09]);
  assert.deepEqual(FC.chordVKs('f5'), [0x74]);
  assert.deepEqual(FC.chordVKs('alt+f4'), [0x12, 0x73]);
  assert.deepEqual(FC.chordVKs('ctrl+1'), [0x11, 0x31]);
  assert.equal(FC.chordVKs('ctrl+é'), null);
  assert.equal(FC.chordVKs(''), null);
});

test('keys go as one chord act, within four keys', () => {
  assert.deepEqual(FC.inputActs({ kind: 'key', special: 'ctrl+alt+t' }, {}), [['key', { chord: [0x11, 0x12, 0x54] }]]);
  assert.deepEqual(FC.inputActs({ kind: 'key', special: 'ctrl+é' }, {}), []);
  assert.deepEqual(FC.pressActs([1, 2, 3, 4, 5]), []);
});

test('the Keys menu: Ctrl+Alt+Del, Windows key, Alt+Tab, Esc', () => {
  assert.deepEqual(FC.KEYS_MENU.map((k) => k.label), ['Ctrl+Alt+Del', 'Windows key', 'Alt+Tab', 'Esc']);
  assert.deepEqual(FC.menuActs('sas'), [['sas', {}]]);
  assert.deepEqual(FC.menuActs('win'), [['key', { chord: [0x5B] }]]);
  assert.deepEqual(FC.menuActs('alttab'), [['key', { chord: [0x12, 0x09] }]]);
  assert.deepEqual(FC.menuActs('esc'), [['key', { chord: [0x1B] }]]);
});

test('text is typed in goes of at most 512, Return and Tab pressed', () => {
  assert.deepEqual(FC.textActs('hi\nthere\tx'), [
    ['text', { text: 'hi' }], ['key', { chord: [0x0D] }], ['text', { text: 'there' }], ['key', { chord: [0x09] }], ['text', { text: 'x' }],
  ]);
  assert.deepEqual(FC.textActs('a\r\nb'), [['text', { text: 'a' }], ['key', { chord: [0x0D] }], ['text', { text: 'b' }]]);
  assert.deepEqual(FC.textActs('a\x1b[2Jb\x7f'), [['text', { text: 'a[2Jb' }]]);
  const long = FC.textActs('é'.repeat(600));
  assert.deepEqual(long.map(([, a]) => [...a.text].length), [512, 88]);
  // A character outside the first plane counts once, as the helper counts it.
  assert.deepEqual(FC.textActs('😀'.repeat(513)).map(([, a]) => [...a.text].length), [512, 1]);
  assert.ok(FC.textTooLong('x'.repeat(513)));
  assert.ok(!FC.textTooLong('x'.repeat(512)));
});

// -------------------------------------------------------------- agents
test('letting agents is until a time, never more than a day ahead', () => {
  assert.deepEqual(FC.allowArgs(60, 1800000000000), { until: 1800003600 });
  assert.deepEqual(FC.allowArgs(99999, 1800000000000), { until: 1800000000 + 1440 * 60 });
  assert.deepEqual(FC.ALLOW.map((a) => [a.label, a.minutes]), [['For 1 hour', 60], ['For 4 hours', 240], ['For a day', 1440]]);
});

test('a frame is asked for as wide as the pane shows it, within the limit', () => {
  assert.equal(FC.frameWidth(480, 2), 960);
  assert.equal(FC.frameWidth(5000, 2), 4096);
  assert.equal(FC.frameWidth(0, 1), 0);
});

// -------------------------------------------------------------- notices
test('notices read in the signed words, grey here and amber elsewhere', () => {
  const ctx = { computer: 'host', ownFp: 'dv_me' };
  const ev = (e, extra) => FC.parseEvent(Object.assign({ notice: 'words', event: Object.assign({ computer: 'winbox', unix: 1 }, e) }, extra || {}));
  const start = ev({ kind: 'started', device: 'dv_me' }, { book: 'b1', seq: 7 });
  assert.equal(start.book + ':' + start.seq, 'b1:7');
  let n = FC.noticeFor(start, ctx);
  assert.equal(n.text, 'Full control of winbox started from this device');
  assert.equal(n.tone, 'grey');
  n = FC.noticeFor(ev({ kind: 'started', device: 'dv_x', label: 'Harshal’s phone' }), ctx);
  assert.equal(n.text, 'Full control of winbox started from Harshal’s phone');
  assert.equal(n.tone, 'amber');
  assert.equal(n.detail, 'If this wasn’t you, open winbox and choose End full control');
  assert.equal(FC.noticeFor(ev({ kind: 'started', device: 'dv_x' }), ctx).text, 'Full control of winbox started from another of your devices');
  n = FC.noticeFor(ev({ kind: 'started', device: 'dv_x', agent: 'bob' }), ctx);
  assert.equal(n.text, 'Bob started full control of winbox'); // a capital at the start of a line
  n = FC.noticeFor(ev({ kind: 'ended', device: 'dv_me', minutes: 12 }), ctx);
  assert.equal(n.text, 'Full control of winbox ended after 12 min');
  // Stopped at the computer itself: amber on every owner device.
  n = FC.noticeFor(ev({ kind: 'stopped', minutes: 3 }), ctx);
  assert.equal(n.text, 'Full control of winbox was stopped on the computer itself after 3 min');
  assert.equal(n.tone, 'amber');
  // Every other kind, in Round 3's words: amber where other devices may
  // need to act, grey on the device that did it.
  const until = Math.floor(new Date(2026, 11, 23, 16, 40).getTime() / 1000);
  const say = (e) => { const x = FC.noticeFor(ev(e), Object.assign({ locale: 'en-US' }, ctx)); return [x.text, x.tone]; };
  assert.deepEqual(say({ kind: 'agents_on', device: 'dv_x', label: 'Office laptop', until }), ['Agents can use full control of winbox until 4:40 PM, turned on from Office laptop', 'amber']);
  assert.deepEqual(say({ kind: 'agents_on', device: 'dv_me', until }), ['Agents can use full control of winbox until 4:40 PM, turned on from this device', 'grey']);
  assert.deepEqual(say({ kind: 'agents_off', device: 'dv_x' }), ['Agents can no longer use full control of winbox, turned off from another of your devices', 'grey']);
  assert.deepEqual(say({ kind: 'agents_expired' }), ['Agents can no longer use full control of winbox: the time set ran out', 'grey']);
  assert.deepEqual(say({ kind: 'revoked', device: 'dv_x', target: 'dv_y' }), ['Another of your devices can no longer use full control of winbox', 'amber']);
  assert.deepEqual(say({ kind: 'revoked', device: 'dv_me', target: 'dv_y', target_label: 'Old phone' }), ['Old phone can no longer use full control of winbox', 'grey']);
  assert.deepEqual(say({ kind: 'registered', device: 'dv_x', label: 'New phone' }), ['New phone can now use full control of winbox', 'amber']);
  assert.deepEqual(say({ kind: 'registered', device: 'dv_me' }), ['This device can now use full control of winbox', 'grey']);
  assert.deepEqual(say({ kind: 'available' }), ['Full control of winbox is working again', 'grey']);
  assert.deepEqual(say({ kind: 'helper_stopped' }), ['Full control of winbox isn’t answering right now', 'grey']);
  assert.equal(FC.noticeFor(ev({ kind: 'something_new' }), ctx), null);
  assert.equal(FC.parseEvent({ notice: 'only words' }), null);
  // The kinds are the helper's.
  const evGo = readFileSync(new URL('../internal/helper/events.go', import.meta.url), 'utf8');
  for (const k of ['started', 'ended', 'stopped', 'agents_on', 'agents_off', 'agents_expired', 'revoked']) assert.ok(evGo.includes('= "' + k + '"'), k);
});

test('the line other owners see while someone is in control', () => {
  const ctx = { ownFp: 'dv_me' };
  assert.equal(FC.controllingLine({ device: 'dv_x', since: 1 }, ctx), 'Another of your devices is controlling this computer');
  assert.equal(FC.controllingLine({ device: 'dv_x', label: 'Office laptop' }, ctx), 'Office laptop is controlling this computer');
  assert.equal(FC.controllingLine({ device: 'dv_x', label: 'Office laptop', agent: 'bob' }, ctx), 'Bob is controlling this computer, allowed by Office laptop');
  assert.equal(FC.controllingLine({ device: 'dv_me' }, ctx), '');
  assert.equal(FC.controllingLine(null, ctx), '');
});

test('where the screen is: the secure screen and the screen saver say so', () => {
  assert.equal(FC.deskLine('Default'), '');
  assert.equal(FC.deskLine('Winlogon'), 'On the secure screen: sign-in, lock or an admin prompt');
  assert.equal(FC.deskLine('Screen-saver'), 'On the screen saver');
  assert.equal(FC.deskLine('Winlogon', true), 'On the lock picture. Anyone at the computer sees the banner once it’s dismissed');
  assert.equal(FC.deskLine('Winlogon', undefined), 'On the secure screen: sign-in, lock or an admin prompt');
});

test('people’s words never say helper, SYSTEM or SAS, and use no ellipsis', () => {
  const all = [];
  for (const v of Object.values(FC.WORDS)) all.push(typeof v === 'function' ? v('X', 'Y') : v);
  for (const w of all) {
    // Commands to type are as they are.
    const bare = w.replace(/reminal[- ]helper[a-z -]*/g, '').replace(/--sas/g, '');
    assert.ok(!/\bhelper\b|SYSTEM|\bSAS\b|session 0/i.test(bare), w);
    assert.ok(!/…|\.\.\./.test(w), w);
    assert.ok(!/—/.test(w), 'no em dash: ' + w);
  }
});

// ------------------------------------------------------------ Host menu
// Parts of app.js that only some versions have (a page without them draws
// the same, and the tests that need them fail).
const has = (n) => app.includes('\n    function ' + n + '(') || app.includes('\n    async function ' + n + '(');
// This device's passkey as the browser makes it: its rawId's base64 holds
// + and /, so base64url shows. Its create() calls are kept (c.creates), and
// the order of what happened (c.events).
const CRED_RAW = Uint8Array.from([0xfb, 0xff, 0xbf, ...new Array(29).fill(1)]);
const CRED_ID = b64url(CRED_RAW);
function fakeCred(n) {
  const buf = (k) => new Uint8Array(4).fill(k).buffer;
  return { tag: 'cred' + n, rawId: CRED_RAW.slice().buffer,
    response: { getPublicKey: () => buf(2), getPublicKeyAlgorithm: () => -8, getAuthenticatorData: () => buf(3), clientDataJSON: buf(4) } };
}
// The page's stand-ins every rig shares: real crypto and base64, the owner
// key, the passkey sheet (opts.cancel dismisses it), the machine channel
// (each ask kept, to be answered by the test).
function standIns(c, opts) {
  Object.assign(c, { crypto: globalThis.crypto, TextEncoder, TextDecoder, Uint8Array, DataView, Buffer, Promise, Error,
    creates: [], events: [], asks: [], cancel: !!opts.cancel });
  c.navigator = { credentials: { create: async (o) => {
    c.creates.push(o); c.events.push('create');
    if (c.cancel) throw new Error('NotAllowedError');
    return fakeCred(c.creates.length);
  } } };
  return [
    "async function loadDeviceKeyPair() { return { pubRaw: new Uint8Array(32).fill(7) }; }",
    fnSrc('ownerTranscript'),
    "const FC_PREREG_MAX_MS = 25 * 60 * 1000;",
    "function u8ToBase64(u) { return Buffer.from(u).toString('base64'); }",
    "function base64ToU8(s) { return new Uint8Array(Buffer.from(String(s), 'base64')); }",
    "function b64URLToStd(s) { let t = s.replace(/-/g, '+').replace(/_/g, '/'); while (t.length % 4) t += '='; return t; }",
    "const fcHexBytes = (h) => Uint8Array.from((String(h).match(/../g) || []).map((x) => parseInt(x, 16)));",
    "async function newEphemeralX25519() { throw new Error('no fallback here'); }",
    "let fcPreregCred = null, fcCodeCred = null;",
    "function queryDirectory(pub, opts) { events.push('ask'); return new Promise((resolve, reject) => asks.push({ pub, opts, resolve, reject })); }",
    "const document = { querySelector() { return null; } };",
    ...['fcSessionKey', 'fcCreateOptions', 'fcUnwrapRaw', 'fcPrereg', 'fcPreregFresh', 'fcCodeFrom'].filter(has).map(fnSrc),
  ];
}
// Waits (a few ms at a time, half a second at most) for f() to hold: the
// page's crypto takes turns of the event loop, not only microtasks.
async function until(f, ms = 500) {
  for (let t = 0; t < ms && !f(); t += 5) await new Promise((r) => setTimeout(r, 5));
}
const quiet = () => new Promise((r) => setTimeout(r, 60));
// A pair code wrapped to seal_pub as the computer wraps it (the primitive
// fcUnwrap opens: X25519, HKDF-SHA256 over the exchange id with
// "reminal-wrap-v2", AES-GCM with the nonce first), NUL-padded to 32.
async function wrapCode(sealPubB64, code) {
  const eph = await crypto.subtle.generateKey({ name: 'X25519' }, true, ['deriveBits']);
  const ephPub = new Uint8Array(await crypto.subtle.exportKey('raw', eph.publicKey));
  const peer = await crypto.subtle.importKey('raw', Buffer.from(sealPubB64, 'base64'), { name: 'X25519' }, false, []);
  const shared = new Uint8Array(await crypto.subtle.deriveBits({ name: 'X25519', public: peer }, eph.privateKey, 256));
  const exID = crypto.getRandomValues(new Uint8Array(16));
  const hk = await crypto.subtle.importKey('raw', shared, 'HKDF', false, ['deriveBits']);
  const kb = await crypto.subtle.deriveBits({ name: 'HKDF', hash: 'SHA-256', salt: exID, info: new TextEncoder().encode('reminal-wrap-v2') }, hk, 256);
  const k = await crypto.subtle.importKey('raw', kb, { name: 'AES-GCM' }, false, ['encrypt']);
  const pt = new Uint8Array(32); pt.set(new TextEncoder().encode(code));
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const ct = new Uint8Array(await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, k, pt));
  return { eph: Buffer.from(ephPub).toString('base64'), ex_id: Buffer.from(exID).toString('hex'), wrap: Buffer.from([...iv, ...ct]).toString('base64') };
}

// app.js's full-control part of the Host menu, with stand-ins for the page.
function hostMenu(opts) {
  const c = {
    FullControl: FC, window: {}, Date, Number, String, Math,
    lastHostInfo: { os: 'Windows', hostname: 'winbox', helper: opts.helper === undefined ? 'rmnl_' + b64url(new Uint8Array(32).fill(5)) : opts.helper },
    iOwnThisMachine: opts.owner !== false, ownFp: 'dv_me', fcLive: null,
    fcInfo: opts.info === undefined ? null : opts.info,
    fcUI: Object.assign({ line: '', confirming: '', setup: '', code: '', codeErr: '', paired: false, choosing: false }, opts.ui || {}),
    checked: [], renders: 0, MACHINE: opts.machine || '',
  };
  const more = standIns(c, opts);
  c.window.FullControl = FC;
  c.window.PublicKeyCredential = opts.passkeys === false ? undefined : function () {};
  vm.createContext(c);
  vm.runInContext([
    // app.js's escHTML (its regex holds a quote, which fnSrc cannot read past).
    "function escHTML(v) { return String(v == null ? '' : v).replace(/[&<>\"]/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '\"': '&quot;' }[ch])); }",
    "const fcW = () => FullControl.WORDS;",
    "const FC_RECHECK_MS = 30000;",
    "const FC_PENDING_WAIT_MS = 8000;",
    "const fcPendingAsked = new Set();",
    "let connMachineKey = MACHINE;",
    "const fcPasskeys = () => typeof window.PublicKeyCredential === 'function';",
    "function ownMachineName() { return 'winbox'; }",
    "function fcCheck(id) { checked.push(id); }",
    "function renderHost() { renders++; }",
    ...more,
    ...['fcWindowsOwned', 'fcHelperId', 'fcHostHTML', 'fcNotSetUpHTML', 'fcSetupHTML', 'fcChipHTML', 'fcCodeHTML', 'fcPair', 'fcMachineKey'].map(fnSrc),
    ...['fcPendingAsk', 'fcOnPending'].filter(has).map(fnSrc),
  ].join('\n'), c);
  const render = () => vm.runInContext('fcHostHTML()', c);
  return { html: render(), checked: c.checked, c, render };
}
const text = (h) => h.replace(/<[^>]+>/g, ' ').replace(/&#10003;/g, 'v').replace(/\s+/g, ' ').trim();
const okInfo = (hello) => ({ helperId: 'rmnl_' + b64url(new Uint8Array(32).fill(5)), state: 'ok', hello });

test('Host menu: nothing on a computer this device does not own, or not Windows', () => {
  assert.equal(hostMenu({ owner: false }).html, '');
});

test('Host menu: not set up shows Set up full control, the code field and Pair, and no command to copy', () => {
  const ns = hostMenu({ helper: '' }).html;
  const t = text(ns);
  assert.match(t, /^Full control isn’t set up on this computer It lets you use every screen, including sign-in and admin prompts\. /);
  assert.ok(!/PowerShell/.test(t), 'the body no longer says to open PowerShell');
  assert.match(t, /sets up once/);
  assert.match(t, /asks before it changes anything/);
  // The button, at the panel's own button class, and no chip of the old command.
  assert.match(ns, /<button class="wpane-btn fc-install"[^>]*>Set up full control<\/button>/);
  assert.ok(!/<button class="wpane-btn fc-install"[^>]*disabled/.test(ns), 'idle: the button can be pressed');
  assert.ok(!/copy-cmd/.test(ns), 'no copy chip');
  assert.ok(!/reminal-helper|--sas/.test(ns), 'no reminal-helper command anywhere on the card');
  // The pair-code box stays, with its words.
  assert.match(t, /It asks before it changes anything, and ends by showing a code\. Type that code here: Pair/);
  assert.match(ns, /placeholder="Code from winbox"/);
  assert.match(ns, /class="own-copy fc-pair"/);
  assert.match(t, /To remove it later: reminal helper uninstall$/);
});

test('Host menu: each setup stage reads its line on the not-set-up card', () => {
  const card = (ui) => hostMenu({ helper: '', ui }).html;
  const btnOn = /<button class="wpane-btn fc-install"(?![^>]*disabled)[^>]*>Set up full control<\/button>/;
  const btnOff = /<button class="wpane-btn fc-install"[^>]*disabled[^>]*>Set up full control<\/button>/;
  const codeBox = (h) => /placeholder="Code from winbox"/.test(h) && /fc-pair/.test(h);
  // Asking (straight after the click, or the agent's asking): disabled, waiting.
  let h = card({ install: 'asking' });
  assert.match(h, btnOff);
  assert.match(text(h), /Waiting for you to say Yes on winbox/);
  assert.ok(codeBox(h));
  // Done: the line above the code box, no button.
  h = card({ install: 'done' });
  assert.ok(!/fc-install/.test(h));
  assert.match(text(h), /Full control is set up on winbox\. Type the code it shows here: Pair/);
  assert.ok(codeBox(h));
  // Declined: the line, and the button back.
  h = card({ install: 'declined' });
  assert.match(text(h), /Not set up: No was chosen on winbox/);
  assert.match(h, btnOn);
  assert.ok(codeBox(h));
  // Failed: the reason, and the button back.
  h = card({ install: 'failed', installErr: 'the setup exited with code 5' });
  assert.match(text(h), /Setup didn’t finish on winbox: the setup exited with code 5/);
  assert.match(h, btnOn);
  assert.ok(codeBox(h));
  // Busy: a setup already waits there; the button comes back.
  h = card({ install: 'busy' });
  assert.match(text(h), /A setup is already waiting on winbox/);
  assert.match(h, btnOn);
  assert.ok(codeBox(h));
  // Installed: set up already, no code for this device: pair at the
  // computer, its command to copy, the code box kept; no button.
  h = card({ install: 'installed' });
  assert.match(text(h), /Full control is already set up on winbox\. To pair this device, run reminal helper pair at winbox\. reminal helper pair copy/);
  assert.match(h, /data-cmd="reminal helper pair"/);
  assert.ok(!/fc-install/.test(h));
  assert.ok(codeBox(h));
  // The passkey sheet dismissed: not confirmed, the button back.
  h = card({ install: 'cancelled' });
  assert.match(text(h), /Not confirmed, so full control wasn’t set up/);
  assert.match(h, btnOn);
  assert.ok(codeBox(h));
  // Unsupported (or no answer in 15 s): the command to run there, then the code box.
  h = card({ install: 'unsupported' });
  assert.match(text(h), /This computer can’t set it up from here yet\. On it, open PowerShell as administrator and run: reminal helper install --sas copy It asks before it changes anything, and ends by showing a code\. Type that code here: Pair/);
  assert.match(h, /data-cmd="reminal helper install --sas"/);
  assert.ok(!/fc-install/.test(h));
  assert.ok(codeBox(h));
  // Never a key or id on the card.
  for (const ui of [{}, { install: 'asking' }, { install: 'done' }, { install: 'unsupported' }]) assert.ok(!/rmnl_|dv_/.test(card(ui)));
});

// app.js's Set up full control press and its answers, with stand-ins.
function installRig(opts) {
  opts = opts || {};
  const c = {
    FullControl: FC, window: { FullControl: FC }, Date, Number, String, Math, JSON,
    lastHostInfo: { os: 'Windows', hostname: 'winbox', helper: '' }, iOwnThisMachine: true, ownFp: 'dv_me',
    fcUI: { line: '', confirming: '', setup: '', code: '', codeErr: '', paired: false, choosing: false, devices: false, removing: '', removeLine: '', install: '', installErr: '' },
    sent: [], pairs: [], begun: [], stored: {}, renders: 0,
    MACHINE: 'A'.repeat(43) + '=',
  };
  const more = standIns(c, opts);
  c.window.PublicKeyCredential = function () {};
  vm.createContext(c);
  vm.runInContext([
    "const fcW = () => FullControl.WORDS;",
    "const FC_INSTALL_WAIT_MS = 15000;",
    "const FC_INSTALL_ALL_MS = 300000;",
    "const FC_CRED_PREFIX = 'reminal:fc:passkey:', FC_CRED_UNKNOWN = '*', FC_CANCELLED = 'fc:cancelled';",
    "let connMachineKey = MACHINE, sessionId = 'S1';",
    "const sessionHomes = new Map();",
    "function ownMachineName() { return 'winbox'; }",
    "function renderHost() { renders++; }",
    "const localStorage = { setItem(k, v) { stored[k] = v; }, removeItem(k) { delete stored[k]; } };",
    // The session connection: Set up full control must never use it.
    "async function sendWin(type, obj) { sent.push([type, obj]); }",
    // The service's channel: a pair act's opts kept, answered ok.
    "async function fcChannel(id) { return { helperId: id }; }",
    "async function fcSend(ch, command, args, o, made) { pairs.push({ command, o }); if (made) made({ credId: 'cid' }); return { ok: true }; }",
    "function fcBegin(kind) { begun.push(kind); }",
    ...more,
    ...['fcWindowsOwned', 'fcHelperId', 'fcHostClick', 'fcMachineKey', 'fcInstall', 'fcOnInstall', 'fcPair', 'fcSetUpPasskey'].map(fnSrc),
  ].join('\n'), c);
  // A press: on to its ask, or to where it stopped.
  const click = async () => {
    const n = c.asks.length;
    const hit = { classList: { contains: (k) => k === 'fc-install' } };
    const r = vm.runInContext('fcHostClick', c)({ target: { closest: (sel) => (sel.includes('.fc-install') ? hit : null) }, stopPropagation() {} });
    await until(() => c.asks.length > n || c.fcUI.install !== 'asking', 300);
    return r;
  };
  const tick = () => until(() => false, 30);
  // An answer as the machine channel hands it on (onStep), and the body the
  // last ask would seal (what queryDirectoryOnce's branch puts in it).
  const answer = (o) => c.asks[c.asks.length - 1].opts.helperInstall.onStep(o);
  const last = () => c.asks[c.asks.length - 1].opts.helperInstall;
  return { c, click, answer, tick, last };
}

// The source of queryDirectoryOnce's branch for opts.helperInstall, and of
// its answers' state.
function helperInstallBranch() {
  // Up to the next function at its level (its regex literals keep fnSrc out).
  const at = app.indexOf('\n    async function queryDirectoryOnce(');
  assert.ok(at >= 0, 'app.js has no queryDirectoryOnce');
  const src = app.slice(at, app.indexOf('\n    function ', at + 10));
  const send = src.match(/\} else if \(opts\.helperInstall\) \{([\s\S]*?)\} else if \(/);
  const recv = src.match(/if \(state === 'helperInstall'\) \{([\s\S]*?)\n            \}/);
  return { send: send && send[1], recv: recv && recv[1] };
}

test('Set up full control: a press asks on the machine channel, once, never on the session connection', async () => {
  const { c, click, answer } = installRig();
  assert.equal(await click(), true);
  assert.equal(c.fcUI.install, 'asking', 'disabled and waiting straight after the press');
  assert.equal(c.asks.length, 1);
  assert.equal(Buffer.from(c.asks[0].pub).toString('base64'), c.MACHINE, 'the machine this connection verified');
  assert.equal(c.asks[0].opts.helperInstall.firstMs, 15000);
  assert.ok(c.asks[0].opts.timeout >= 60000, 'the whole wait outlasts the question at the computer');
  assert.equal(c.sent.length, 0, 'nothing on the session connection');
  // A second press while it waits asks nothing more.
  await click();
  assert.equal(c.asks.length, 1);
  answer({ stage: 'asking' });
  assert.equal(c.fcUI.install, 'asking');
  answer({ stage: 'declined' });
  assert.equal(c.fcUI.install, 'declined');
  // Pressed again after No: asked again.
  await click();
  assert.equal(c.asks.length, 2);
  answer({ stage: 'busy' });
  assert.equal(c.fcUI.install, 'busy');
  await click();
  answer({ stage: 'failed', error: 'the setup exited with code 5' });
  assert.equal(c.fcUI.install, 'failed');
  assert.equal(c.fcUI.installErr, 'the setup exited with code 5');
  await click();
  await answer({ stage: 'done' });
  assert.equal(c.fcUI.install, 'done');
  assert.equal(c.fcUI.setup, '', 'no code: typed by hand, as before');
  // An answer once it has ended, or an unknown stage, changes nothing.
  answer({ stage: 'declined' });
  assert.equal(c.fcUI.install, 'done');
  await click();
  answer({ stage: 'whatever' });
  assert.equal(c.fcUI.install, 'asking');
  assert.equal(c.sent.length, 0);
  assert.match(app, /const FC_INSTALL_WAIT_MS = 15000;/);
  // No machine known: the command to run there, nothing sent anywhere.
  const r2 = installRig();
  vm.runInContext("connMachineKey = '';", r2.c);
  await r2.click();
  assert.equal(r2.c.fcUI.install, 'unsupported');
  assert.equal(r2.c.asks.length + r2.c.sent.length, 0);
  // A machine this page pinned for the session by other means may be
  // another computer: never asked, the command to run there instead.
  const r3 = installRig();
  vm.runInContext("connMachineKey = ''; sessionHomes.set('S1', 'B'.repeat(43) + '=');", r3.c);
  await r3.click();
  assert.equal(r3.c.fcUI.install, 'unsupported');
  assert.equal(r3.c.asks.length + r3.c.sent.length, 0);
});

test('Set up full control: the machine channel branch signs for the channel and sends helper_install', () => {
  const { send, recv } = helperInstallBranch();
  assert.ok(send, 'queryDirectoryOnce has an opts.helperInstall branch');
  assert.match(send, /att\.reqId = dirReqId\(\);/);
  assert.match(send, /const proof = await signOwnerAction\('helper_install', dirID\);/);
  assert.match(send, /if \(!proof\) return done\(/);
  assert.match(send, /const body = \{ req_id: att\.reqId, proof \};/);
  // The passkey made first, and the key the code comes back wrapped to.
  assert.match(send, /if \(opts\.helperInstall\.credId\) body\.cred_id = opts\.helperInstall\.credId;/);
  assert.match(send, /if \(opts\.helperInstall\.sealPub\) body\.seal_pub = opts\.helperInstall\.sealPub;/);
  assert.match(send, /encrypt\(box, JSON\.stringify\(body\)\)/);
  assert.match(send, /sock\.send\(JSON\.stringify\(\{ type: 'helper_install', data: enc \}\)\)/);
  assert.match(send, /state = 'helperInstall';/);
  assert.match(send, /setTimeout\(\(\) => done\(new Error\('unsupported'\)\), opts\.helperInstall\.firstMs\)/);
  // Its answers: decrypted with that channel's box, another owner's skipped,
  // each told on, until one that ends it.
  assert.ok(recv, 'queryDirectoryOnce takes helper_install answers');
  assert.match(recv, /if \(msg\.type !== 'helper_install'\) return;/);
  assert.match(recv, /await decrypt\(box, msg\.data \|\| ''\)/);
  assert.match(recv, /if \(att\.reqId && r\.req_id && r\.req_id !== att\.reqId\) return;/);
  assert.match(recv, /opts\.helperInstall\.onStep\(r\)/);
  assert.match(recv, /if \(r\.stage === 'asking'\) return;\s*return done\(null, r\);/);
  // And the session connection is never the path: no sendWin of it, and its
  // messages never reach the card.
  assert.ok(!/sendWin\('helper_install'/.test(app));
  assert.ok(!/case 'helper_install':/.test(app));
  assert.ok(!/sendOwnerAction\('helper_install'/.test(app));
});

test('Set up full control: no first answer in 15 s, or unsupported, gives the command to run there', async () => {
  let { c, click, answer, tick } = installRig();
  await click();
  c.asks[0].reject(new Error('unsupported'));
  await tick();
  assert.equal(c.fcUI.install, 'unsupported');
  ({ c, click, answer, tick } = installRig());
  await click();
  answer({ stage: 'unsupported' });
  assert.equal(c.fcUI.install, 'unsupported');
  // The channel lost mid-way: did not finish, in plain words.
  ({ c, click, answer, tick } = installRig());
  await click();
  c.asks[0].reject(new Error('unreachable'));
  await tick();
  assert.equal(c.fcUI.install, 'failed');
  assert.equal(c.fcUI.installErr, 'it stopped answering');
});

test('Set up full control: the passkey is made first, then the ask names it, with a fresh seal key each time', async () => {
  const { c, click, answer, last } = installRig();
  await click();
  assert.deepEqual(c.events, ['create', 'ask'], 'the passkey before anything is asked');
  assert.equal(c.creates.length, 1);
  // Its challenge: the prereg one, over this device, its nonce and time.
  const kept = vm.runInContext('fcPreregCred', c);
  assert.equal(kept.nonce.length, 32);
  assert.ok(Math.abs(kept.unix - Date.now() / 1000) < 5);
  const want = await FC.preregChallenge(cx.ownerTranscript, new Uint8Array(32).fill(7), kept.nonce, kept.unix);
  assert.equal(Buffer.from(c.creates[0].publicKey.challenge).toString('hex'), Buffer.from(want).toString('hex'));
  // cred_id: the passkey's rawId, base64url with no padding.
  const first = last();
  assert.equal(first.credId, CRED_ID);
  assert.match(first.credId, /^[A-Za-z0-9_-]+$/);
  assert.ok(/[-_]/.test(first.credId) && !/=/.test(first.credId));
  // seal_pub: a 32-byte X25519 key, base64.
  assert.equal(Buffer.from(first.sealPub, 'base64').length, 32);
  assert.equal(Buffer.from(Buffer.from(first.sealPub, 'base64')).toString('base64'), first.sealPub);
  // Pressed again (after No): the same passkey, no second sheet, a new seal key.
  answer({ stage: 'declined' });
  await click();
  assert.equal(c.creates.length, 1, 'no second create()');
  assert.equal(last().credId, CRED_ID);
  assert.notEqual(last().sealPub, first.sealPub, 'one seal key a request');
  // One too old for the helper (over 25 min): thrown away, a new one made.
  vm.runInContext('fcPreregCred.unix -= 26 * 60;', c);
  answer({ stage: 'declined' });
  await click();
  assert.equal(c.creates.length, 2, 'a stale passkey is made again');
  assert.match(app, /const FC_PREREG_MAX_MS = 25 \* 60 \* 1000;/);
});

test('the prereg challenge is the helper’s own (test vector)', async () => {
  const ch = await FC.preregChallenge(cx.ownerTranscript, new Uint8Array(32).fill(1), new Uint8Array(16).fill(2), 1767225600);
  assert.equal(Buffer.from(ch).toString('hex'), '620c9b9a520d6a31b746cf289293e7f4651bea1072da1124d7710c0aa47334ee');
});

test('Set up full control: the passkey sheet dismissed sends nothing and says not confirmed', async () => {
  const { c, click } = installRig({ cancel: true });
  await click();
  assert.equal(c.creates.length, 1);
  assert.equal(c.asks.length + c.sent.length, 0, 'nothing sent');
  assert.equal(c.fcUI.install, 'cancelled');
  const h = hostMenu({ helper: '', ui: c.fcUI }).html;
  assert.match(text(h), /Not confirmed, so full control wasn’t set up/);
  assert.match(h, /<button class="wpane-btn fc-install"(?![^>]*disabled)/, 'the button back');
});

test('Set up full control: done with a wrapped code pairs it with the same passkey, no second create()', async () => {
  const { c, click, answer, last } = installRig();
  await click();
  await answer({ stage: 'done', code_wrap: await wrapCode(last().sealPub, '48 21 07') });
  assert.equal(c.fcUI.install, 'done');
  assert.equal(c.fcUI.code, '48 21 07', 'unwrapped, NULs stripped, as if typed');
  assert.equal(c.fcUI.paired, true, 'as if Pair was pressed');
  assert.equal(c.fcUI.setup, 'start');
  // Done through the Pair function itself, not a copy of it.
  assert.match(fnSrc('fcOnInstall'), /fcPair\(code, pre\)/);
  // Once the computer says it is set up: the first-time box, Set it up
  // enabled, the code in the field.
  const h = hostMenu({ info: okInfo({}), ui: c.fcUI }).html;
  assert.match(h, /class="own-box fc-setup"/);
  assert.match(h, /fc-setup-go" style="font-size:12\.5px">/);
  assert.match(h, /value="48 21 07"/);
  assert.match(h, /class="own-copy fc-pair"/, 'the code box stays for typing');
  // Set it up: the pair act sends the passkey made before the ask.
  c.lastHostInfo.helper = 'rmnl_' + b64url(new Uint8Array(32).fill(5));
  await vm.runInContext('fcSetUpPasskey()', c);
  assert.equal(c.pairs.length, 1);
  assert.equal(c.pairs[0].command, 'pair');
  assert.equal(c.pairs[0].o.pair, '48 21 07');
  const pre = c.pairs[0].o.prereg;
  assert.equal(pre && pre.cred && pre.cred.tag, 'cred1', 'the same credential');
  assert.equal(pre.nonce.length, 32);
  assert.equal(c.creates.length, 1, 'no second create()');
  assert.deepEqual(c.begun, ['start'], 'paired: on with the tap');
  // A code typed by hand instead makes its passkey in the pair act, as before.
  const r2 = installRig();
  r2.c.lastHostInfo.helper = c.lastHostInfo.helper;
  vm.runInContext("fcUI.setup = 'start'; fcPair('11 22 33');", r2.c);
  await vm.runInContext('fcSetUpPasskey()', r2.c);
  assert.equal(r2.c.pairs[0].o.prereg, null);
});

test('Set it up: a typed code goes with this machine’s fresh early passkey; none, old or another machine’s makes its own', async () => {
  const helper = 'rmnl_' + b64url(new Uint8Array(32).fill(5));
  // An early passkey from a press that found no code (No at the computer),
  // then a code typed by hand from reminal helper pair.
  const typedAfterPress = async () => {
    const r = installRig();
    await r.click();
    r.answer({ stage: 'declined' });
    r.c.lastHostInfo.helper = helper;
    vm.runInContext("fcUI.setup = 'start'; fcPair('11 22 33');", r.c);
    return r;
  };
  let { c } = await typedAfterPress();
  await vm.runInContext('fcSetUpPasskey()', c);
  assert.equal(c.pairs[0].o.pair, '11 22 33');
  assert.equal(c.pairs[0].o.prereg && c.pairs[0].o.prereg.cred.tag, 'cred1', 'the early passkey, with prereg');
  assert.equal(c.pairs[0].o.prereg.nonce.length, 32);
  assert.equal(c.creates.length, 1, 'one create() in all');
  // Too old: thrown away, the in-act create() path.
  ({ c } = await typedAfterPress());
  vm.runInContext('fcPreregCred.unix -= 26 * 60;', c);
  await vm.runInContext('fcSetUpPasskey()', c);
  assert.equal(c.pairs[0].o.prereg, null);
  assert.equal(vm.runInContext('fcPreregCred', c), null);
  // Another machine's (this connection verified a different one): not used.
  ({ c } = await typedAfterPress());
  vm.runInContext("connMachineKey = 'B'.repeat(43) + '=';", c);
  await vm.runInContext('fcSetUpPasskey()', c);
  assert.equal(c.pairs[0].o.prereg, null);
  // None at all: the in-act create() path (no early sheet).
  const r = installRig();
  r.c.lastHostInfo.helper = helper;
  vm.runInContext("fcUI.setup = 'start'; fcPair('11 22 33');", r.c);
  await vm.runInContext('fcSetUpPasskey()', r.c);
  assert.equal(r.c.pairs[0].o.prereg, null);
  assert.equal(r.c.creates.length, 0, 'no early create(); the pair act makes it');
});

test('Set it up: a passkey made over 25 min before is thrown away; the pair act makes its own', async () => {
  const { c, click, answer, last } = installRig();
  await click();
  await answer({ stage: 'done', code_wrap: await wrapCode(last().sealPub, '48 21 07') });
  // The card left open: its create is now 26 minutes old.
  vm.runInContext('fcPreregCred.unix -= 26 * 60;', c);
  c.lastHostInfo.helper = 'rmnl_' + b64url(new Uint8Array(32).fill(5));
  await vm.runInContext('fcSetUpPasskey()', c);
  assert.equal(c.pairs[0].o.pair, '48 21 07', 'the code still goes');
  assert.equal(c.pairs[0].o.prereg, null, 'without the old passkey: the in-act create path');
  assert.equal(vm.runInContext('fcPreregCred', c), null, 'thrown away');
  // Within the window it is sent (the test above), so the line is the age.
  assert.match(fnSrc('fcPreregFresh'), /FC_PREREG_MAX_MS/);
});

test('Set up full control: the pair act sends a passkey given to it and makes none', async () => {
  // fcAuthorize with opts.prereg: no create(), its passkey and its create's
  // nonce and time in the pair's arguments, in that order.
  const c = { FullControl: FC, Date, Math, JSON, crypto: globalThis.crypto, TextEncoder, Uint8Array, Buffer, ownFp: 'dv_me', creates: [] };
  c.navigator = { credentials: { create: async (o) => { c.creates.push(o); return fakeCred(9); } } };
  vm.createContext(c);
  vm.runInContext([
    "const FC_CANCELLED = 'fc:cancelled', FC_CRED_UNKNOWN = '*', FC_CRED_PREFIX = 'p:';",
    "async function loadDeviceKeyPair() { return { pubRaw: new Uint8Array(32).fill(7) }; }",
    "async function deviceSign() { return new Uint8Array(64); }",
    "function u8ToBase64(u) { return Buffer.from(u).toString('base64'); }",
    "function fcCred() { return ''; }",
    fnSrc('ownerTranscript'),
    ...['fcCreateOptions'].filter(has).map(fnSrc),
    fnSrc('fcAuthorize'),
  ].join('\n'), c);
  const id = 'rmnl_' + b64url(new Uint8Array(32).fill(5));
  c.given = { cred: fakeCred(1), nonce: new Uint8Array(32).fill(3), unix: 1767225600 };
  const m = await vm.runInContext("fcAuthorize('" + id + "', 'pair', {}, '', { pair: '48 21 07', prereg: given })", c);
  assert.equal(c.creates.length, 0, 'no create()');
  assert.equal(m.credId, CRED_ID);
  const args = JSON.parse(m.act.args);
  assert.deepEqual(Object.keys(args), ['code', 'passkey', 'prereg']);
  assert.equal(args.code, '48 21 07');
  assert.equal(args.passkey.cred_id, CRED_ID, 'the same early credential');
  assert.deepEqual(args.prereg, { nonce: Buffer.from(new Uint8Array(32).fill(3)).toString('base64'), unix: 1767225600 });
  // Its own act still: its own nonce and time, not the create's.
  assert.notEqual(m.act.nonce, args.prereg.nonce);
  // Without one, it is made there, as before, with no prereg.
  const m2 = await vm.runInContext("fcAuthorize('" + id + "', 'pair', {}, '', { pair: '48 21 07' })", c);
  assert.equal(c.creates.length, 1);
  assert.deepEqual(Object.keys(JSON.parse(m2.act.args)), ['code', 'passkey']);
});

test('Set up full control: a plain code, or a wrap that does not open, is no code', async () => {
  for (const extra of [{ code: '48 21 07' }, { code: '48 21 07', code_wrap: { eph: 'AAAA', ex_id: '00', wrap: 'AAAA' } }]) {
    const { c, click, answer } = installRig();
    await click();
    await answer(Object.assign({ stage: 'done' }, extra));
    assert.equal(c.fcUI.install, 'done');
    assert.equal(c.fcUI.code, '', 'never a code in the clear');
    assert.equal(c.fcUI.paired, false);
    assert.equal(c.fcUI.setup, '');
    assert.match(text(hostMenu({ helper: '', ui: c.fcUI }).html), /Full control is set up on winbox\. Type the code it shows here: Pair/);
  }
  // A wrap to another request's key does not open either.
  const { c, click, answer } = installRig();
  await click();
  const other = await crypto.subtle.generateKey({ name: 'X25519' }, true, ['deriveBits']);
  const otherPub = Buffer.from(new Uint8Array(await crypto.subtle.exportKey('raw', other.publicKey))).toString('base64');
  await answer({ stage: 'done', code_wrap: await wrapCode(otherPub, '48 21 07') });
  assert.equal(c.fcUI.code, '');
});

test('Set up full control: installed reads its line', async () => {
  const { c, click, answer } = installRig();
  await click();
  await answer({ stage: 'installed' });
  assert.equal(c.fcUI.install, 'installed');
  assert.match(text(hostMenu({ helper: '', ui: c.fcUI }).html), /Full control is already set up on winbox\. To pair this device, run reminal helper pair at winbox\./);
});

// ------------------------------------------------- a code waiting there
// The first-time box (set up, this device not paired) asks the computer
// once for a code a setup there left waiting.
const MACH = 'A'.repeat(43) + '=';
const firstTime = (extra) => hostMenu(Object.assign({ info: okInfo({}), ui: { setup: 'start' }, machine: MACH }, extra || {}));
// The first-time box drawn, and its ask out (the passkey made first).
async function firstTimeAsked(extra) {
  const r = firstTime(extra);
  await until(() => r.c.asks.length > 0);
  return r;
}

test('first-time box: asks once for a waiting code, pending, on the verified machine', async () => {
  const r = await firstTimeAsked();
  assert.match(r.html, /class="own-box fc-setup"/);
  assert.equal(r.c.asks.length, 1, 'one pending ask');
  const a = r.c.asks[0];
  assert.equal(Buffer.from(a.pub).toString('base64'), MACH);
  assert.equal(a.opts.helperInstall.pending, true);
  assert.ok(a.opts.helperInstall.firstMs > 0 && a.opts.helperInstall.firstMs <= 10000, 'a short first-answer wait');
  // As a press: the passkey first, then the ask naming it, with a seal key.
  assert.deepEqual(r.c.events, ['create', 'ask']);
  assert.equal(a.opts.helperInstall.credId, CRED_ID);
  assert.equal(Buffer.from(a.opts.helperInstall.sealPub, 'base64').length, 32);
  // Drawn again (and again): no second ask, no second sheet.
  r.render(); r.render();
  await quiet();
  assert.equal(r.c.asks.length, 1, 'never on each draw');
  assert.equal(r.c.creates.length, 1);
  assert.match(app, /const FC_PENDING_WAIT_MS = 8000;/);
  // The channel branch carries pending: true in the sealed body, signed as a press is.
  const at = app.indexOf('\n    async function queryDirectoryOnce(');
  const src = app.slice(at, app.indexOf('\n    function ', at + 10));
  const send = src.match(/\} else if \(opts\.helperInstall\) \{([\s\S]*?)\} else if \(/)[1];
  assert.match(send, /signOwnerAction\('helper_install', dirID\)/);
  assert.match(send, /if \(opts\.helperInstall\.pending\) body\.pending = true;/);
  assert.match(send, /encrypt\(box, JSON\.stringify\(body\)\)/);
});

test('first-time box: no ask with no verified machine, a code typed, paired, or not set up', async () => {
  const cases = [
    [firstTime({ machine: '' }), 'no machine key: no ask'],
    [firstTime({ ui: { setup: 'start', code: '12' } }), 'a code typed'],
    [firstTime({ ui: { setup: 'start', code: '12', paired: true } }), 'paired'],
    [firstTime({ ui: {} }), 'no first-time box drawn'],
    [firstTime({ helper: '' }), 'the not-set-up card does not ask'],
  ];
  await quiet();
  for (const [r, why] of cases) {
    assert.equal(r.c.asks.length, 0, why);
    assert.equal(r.c.creates.length, 0, why + ': no passkey sheet either');
  }
});

test('first-time box: the passkey sheet dismissed asks nothing, and the box stays', async () => {
  const r = firstTime({ cancel: true });
  const before = r.html;
  await until(() => r.c.creates.length > 0);
  await quiet();
  assert.equal(r.c.asks.length, 0);
  assert.equal(r.render(), before);
});

test('first-time box: a waiting code pairs it and readies Set it up', async () => {
  const r = await firstTimeAsked();
  assert.match(r.html, /fc-setup-go" style="font-size:12\.5px;opacity:\.5;cursor:default" disabled/);
  const a = r.c.asks[0];
  const msg = { stage: 'done', code_wrap: await wrapCode(a.opts.helperInstall.sealPub, '93 11 40') };
  await a.opts.helperInstall.onStep(msg);
  a.resolve(msg);
  await until(() => r.c.fcUI.paired);
  assert.equal(r.c.fcUI.code, '93 11 40');
  assert.equal(r.c.fcUI.paired, true);
  const h = r.render();
  assert.match(h, /value="93 11 40"/);
  assert.match(h, /fc-setup-go" style="font-size:12\.5px">/, 'Set it up enabled');
  assert.equal(r.c.asks.length, 1);
  // Kept with that code: the pair act will send the passkey made for the ask.
  assert.equal(vm.runInContext('fcCodeCred && fcCodeCred.code', r.c), '93 11 40');
  assert.equal(vm.runInContext('fcCodeCred.pre.cred.tag', r.c), 'cred1');
});

test('first-time box: none, a plain code, a timeout or an older computer change nothing', async () => {
  for (const end of [
    (a) => { a.opts.helperInstall.onStep({ stage: 'none' }); a.resolve({ stage: 'none' }); },
    (a) => { a.opts.helperInstall.onStep({ stage: 'done', code: '93 11 40' }); a.resolve({ stage: 'done', code: '93 11 40' }); },
    (a) => a.reject(new Error('unsupported')),
    (a) => a.reject(new Error('timeout')),
  ]) {
    const r = await firstTimeAsked();
    const before = r.html;
    end(r.c.asks[0]);
    await quiet();
    assert.equal(r.c.fcUI.code, '');
    assert.equal(r.c.fcUI.paired, false);
    assert.equal(r.render(), before, 'the box is as it was');
  }
});

test('first-time box: installed says to pair at the computer, unless a code is typed', async () => {
  let r = await firstTimeAsked();
  await r.c.asks[0].opts.helperInstall.onStep({ stage: 'installed' });
  let t = text(r.render());
  assert.match(t, /Full control is already set up on winbox\. To pair this device, run reminal helper pair at winbox\./);
  assert.match(t, /reminal helper pair copy/, 'the pair chip stays');
  assert.match(r.render(), /class="own-copy fc-pair"/, 'and the code box');
  assert.equal(r.c.fcUI.install, undefined, 'not a setup stage');
  // Typed meanwhile: no line.
  r = await firstTimeAsked();
  r.c.fcUI.code = '55';
  await r.c.asks[0].opts.helperInstall.onStep({ stage: 'installed' });
  assert.ok(!/already set up/.test(text(r.render())));
});

test('first-time box: a pending answer never moves the setup stages, nor a typed code', async () => {
  for (const stage of ['asking', 'declined', 'busy', 'failed', 'unsupported', 'done', 'installed']) {
    const r = await firstTimeAsked();
    await r.c.asks[0].opts.helperInstall.onStep({ stage, error: 'x' });
    await quiet();
    assert.equal(r.c.fcUI.install, undefined, stage + ': no setup stage');
    assert.ok(!/Waiting for you to say Yes|Not set up: No|already waiting|didn’t finish|can’t set it up|Not confirmed/.test(text(r.render())), stage + ': no setup words');
  }
  // A code typed meanwhile wins over a wrapped one.
  const r = await firstTimeAsked();
  r.c.fcUI.code = '55';
  await r.c.asks[0].opts.helperInstall.onStep({ stage: 'done', code_wrap: await wrapCode(r.c.asks[0].opts.helperInstall.sealPub, '93 11 40') });
  assert.equal(r.c.fcUI.code, '55');
  assert.equal(r.c.fcUI.paired, false);
  // The press's handler is not the pending ask's.
  assert.ok(!/fcOnInstall/.test(fnSrc('fcPendingAsk')));
});

test('Host menu: no line before the check, then the button', () => {
  const r = hostMenu({});
  assert.equal(r.html, '');
  assert.equal(r.checked.length, 1);
  const t = text(hostMenu({ info: okInfo({ desktop: 'Default' }) }).html);
  assert.match(t, /^Full control Every screen, including sign-in and admin prompts Let agents use full control It turns off by itself at that time, and when the computer restarts$/);
});

test('Host menu: set up but silent says it is not answering, in grey', () => {
  const silent = (at) => hostMenu({ info: { helperId: 'rmnl_' + b64url(new Uint8Array(32).fill(5)), state: 'silent', at } });
  const h = silent(Date.now()).html;
  assert.equal(text(h), 'Full control isn’t answering on this computer right now');
  assert.match(h, /class="host-sub/);
  // Asked again after a while, with no line while it is.
  const again = silent(Date.now() - 60000);
  assert.equal(again.html, '');
  assert.equal(again.checked.length, 1);
});

test('Host menu: a browser without passkeys gets the line in place of the button and toggle', () => {
  const t = text(hostMenu({ passkeys: false, info: okInfo({}) }).html);
  assert.equal(t, 'Full control needs a device that can confirm it’s you with a fingerprint, face or PIN. This browser can’t, so use another of your devices');
});

test('Host menu: nobody signed in, agents on, someone else in control', () => {
  let t = text(hostMenu({ info: okInfo({ desktop: 'Winlogon', signed_in: false }) }).html);
  assert.match(t, /Nobody is signed in on this computer\. Use full control to sign in/);
  const until = Math.floor(Date.now() / 1000) + 3600;
  const h = hostMenu({ info: okInfo({ agents_until: until, control: { device: 'dv_x' } }) }).html;
  t = text(h);
  assert.match(t, /^Another of your devices is controlling this computer End it Full control/);
  assert.match(t, /Agents can use full control until \d+:\d\d\s[AP]M Stop/);
  assert.ok(!/Every screen/.test(t), 'the amber line replaces the hint');
  assert.match(h, /class="al-switch fc-agents" role="switch" aria-checked="true"/); // the page's green switch
  assert.match(h, /Agents can use full control until \d+:\d\d [AP]M/); // the time in one piece
});

test('Host menu: confirming disables the button; the first-time box has its two steps', () => {
  let h = hostMenu({ info: okInfo({}), ui: { confirming: 'start' } }).html;
  assert.match(h, /<button class="host-desktop fc-open" disabled>Confirm it’s you<\/button>/);
  h = hostMenu({ info: okInfo({}), ui: { setup: 'start', code: '12 34', codeErr: 'That code doesn’t match. Check it on winbox and try again' } }).html;
  const t = text(h);
  assert.match(t, /Confirm it’s you first Full control asks for this device’s fingerprint, face or PIN each time/);
  assert.match(t, /Type the code winbox showed at the end of its setup: Pair That code doesn’t match\. Check it on winbox and try again/);
  assert.match(t, /No code, or it ran out\? On winbox, open PowerShell as administrator and run reminal helper pair copy for a new one\./);
  assert.match(t, /Set up your fingerprint, face or PIN for full control Set it up Cancel/);
  assert.match(h, /value="12 34"/, 'the field keeps what was typed');
  assert.match(h, /fc-setup-go" style="font-size:12.5px;opacity:.5;cursor:default" disabled/, 'step 2 waits for step 1, grey');
  h = hostMenu({ info: okInfo({}), ui: { setup: 'start', paired: true } }).html;
  assert.match(h, /fc-setup-go" style="font-size:12.5px">/);
  assert.ok(!/&#10003;|✓/.test(h), 'the steps are numbered only: no tick');
});

test('Host menu: the devices that can use full control, with Remove', () => {
  const id = (n) => 'rmnl_' + b64url(new Uint8Array(32).fill(n));
  const devices = [{ id: id(1), device: 'dv_x', label: 'Office laptop' }, { id: id(2), device: 'dv_me', label: 'Phone' }, { id: id(3), device: 'dv_z' }, { id: 'bad', device: 'dv_q' }];
  // The link, and no list until it is tapped.
  let t = text(hostMenu({ info: okInfo({ devices }) }).html);
  assert.match(t, /Devices that can use full control/);
  assert.ok(!/Remove/.test(t));
  const h = hostMenu({ info: okInfo({ devices }), ui: { devices: true, removeLine: 'Not confirmed, so Office laptop can still use full control' } }).html;
  t = text(h);
  assert.match(t, /Devices that can use full control Phone \(this device\) Remove Office laptop Remove Another of your devices Remove Not confirmed, so Office laptop can still use full control/);
  assert.match(h, new RegExp('data-id="' + id(1) + '" data-name="Office laptop"'));
  assert.match(h, new RegExp('data-id="' + id(3) + '" data-name="another of your devices"'));
  // While its sheet is up, the row says so.
  assert.match(text(hostMenu({ info: okInfo({ devices }), ui: { devices: true, removing: id(1) } }).html), /Office laptop Confirm it’s you/);
  // No list from the service: no link.
  assert.ok(!/Devices that can use/.test(text(hostMenu({ info: okInfo({}) }).html)));
  // With no label, this device is named as itself.
  assert.deepEqual(FC.deviceRows([{ id: id(2), device: 'dv_me' }], 'dv_me').map((r) => [r.name, r.mark]), [['This device', false]]);
});

test('Host menu: the agents duration list', () => {
  const t = text(hostMenu({ info: okInfo({}), ui: { choosing: true } }).html);
  assert.match(t, /For 1 hour For 4 hours For a day/);
});
