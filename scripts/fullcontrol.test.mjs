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
  assert.equal(FC.pairError('the code has expired or was used: run reminal-helper pair on that computer for a new one', 'winbox'), 'That code has run out. Run reminal-helper pair on winbox for a new one');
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
    const bare = w.replace(/reminal-helper[a-z -]*/g, '').replace(/--sas/g, '');
    assert.ok(!/\bhelper\b|SYSTEM|\bSAS\b|session 0/i.test(bare), w);
    assert.ok(!/…|\.\.\./.test(w), w);
  }
});

// ------------------------------------------------------------ Host menu
// app.js's full-control part of the Host menu, with stand-ins for the page.
function hostMenu(opts) {
  const c = {
    FullControl: FC, window: {}, Date, Number, String, Math,
    lastHostInfo: { os: 'Windows', hostname: 'winbox', helper: opts.helper === undefined ? 'rmnl_' + b64url(new Uint8Array(32).fill(5)) : opts.helper },
    iOwnThisMachine: opts.owner !== false, ownFp: 'dv_me', fcLive: null,
    fcInfo: opts.info === undefined ? null : opts.info,
    fcUI: Object.assign({ line: '', confirming: '', setup: '', code: '', codeErr: '', paired: false, choosing: false }, opts.ui || {}),
    checked: [],
  };
  c.window.FullControl = FC;
  c.window.PublicKeyCredential = opts.passkeys === false ? undefined : function () {};
  vm.createContext(c);
  vm.runInContext([
    // app.js's escHTML (its regex holds a quote, which fnSrc cannot read past).
    "function escHTML(v) { return String(v == null ? '' : v).replace(/[&<>\"]/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '\"': '&quot;' }[ch])); }",
    "const fcW = () => FullControl.WORDS;",
    "const FC_RECHECK_MS = 30000;",
    "const fcPasskeys = () => typeof window.PublicKeyCredential === 'function';",
    "function ownMachineName() { return 'winbox'; }",
    "function fcCheck(id) { checked.push(id); }",
    ...['fcWindowsOwned', 'fcHelperId', 'fcHostHTML', 'fcNotSetUpHTML', 'fcSetupHTML', 'fcChipHTML', 'fcCodeHTML'].map(fnSrc),
  ].join('\n'), c);
  return { html: vm.runInContext('fcHostHTML()', c), checked: c.checked };
}
const text = (h) => h.replace(/<[^>]+>/g, ' ').replace(/&#10003;/g, 'v').replace(/\s+/g, ' ').trim();
const okInfo = (hello) => ({ helperId: 'rmnl_' + b64url(new Uint8Array(32).fill(5)), state: 'ok', hello });

test('Host menu: nothing on a computer this device does not own, or not Windows', () => {
  assert.equal(hostMenu({ owner: false }).html, '');
});

test('Host menu: not set up shows the install, the code field and Pair', () => {
  const t = text(hostMenu({ helper: '' }).html);
  assert.match(t, /^Full control isn’t set up on this computer It lets you use every screen/);
  assert.match(t, /reminal-helper install --sas copy/);
  // --sas moves down whole; copy holds the plain command.
  const ns = hostMenu({ helper: '' }).html;
  assert.match(ns, /<code[^>]*>reminal-helper install <span style="white-space:nowrap">--sas<\/span><\/code>/);
  assert.match(ns, /data-cmd="reminal-helper install --sas"/);
  assert.match(t, /It asks before it changes anything, and ends by showing a code\. Type that code here: Pair/);
  assert.match(t, /To remove it later: reminal-helper uninstall$/);
  assert.match(hostMenu({ helper: '' }).html, /placeholder="Code from winbox"/);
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
  assert.match(t, /No code, or it ran out\? On winbox, open PowerShell as administrator and run reminal-helper pair copy for a new one\./);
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
