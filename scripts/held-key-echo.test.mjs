// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A key held while the page is not live is held once, even when the
// browser's echo of it reaches the field mirror late.
//
// On a phone (the field mirror, MOBILE_IME) a hardware keyboard's space is
// sent by xterm from its keypress (letters and digits go from their keydown,
// a space does not), and xterm leaves the keypress uncancelled, so the
// browser also makes the edit: a beforeinput insertText " " that reaches the
// mirror. The mirror takes that edit as the echo of xterm's send only when
// sendInput recorded it (lastNonMirrorSend). While the page was not live
// (a socket closed, its next handshake not through yet) sendInput held the
// key and returned before recording it, so only sendInput's own 5 ms check
// stood between the echo and a second key. A page busy for more than 5 ms
// within that one key (a slow phone, work done as the key is held) held the
// echo as a key of its own: found end to end (scripts/mobile-input-test,
// hardware keys through socket closes, iOS and Android), "commands:  need
// to  use", each doubled space a piece with a number of its own.
//
// The page's sendInput and its mirror's beforeinput handler run here
// (lifted from app.js), with stand-ins for the field, the clock and what
// sendInput hands keys on to.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');

// The block that starts at the first '{' at or after index i, to its matching '}'.
function blockFrom(src, i) {
  i = src.indexOf('{', i);
  const start = i;
  let depth = 0, q = '';
  for (; i < src.length; i++) {
    const ch = src[i];
    if (q) { if (ch === '\\') i++; else if (ch === q) q = ''; continue; }
    if (ch === '/' && src[i + 1] === '/') { i = src.indexOf('\n', i); continue; }
    if (ch === '/' && src[i + 1] === '*') { i = src.indexOf('*/', i) + 1; continue; }
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '{') depth++;
    else if (ch === '}' && --depth === 0) return src.slice(start, i + 1);
  }
  throw new Error('no end');
}
function fnSrc(name) {
  let at = app.indexOf('async function ' + name + '(');
  if (at < 0) at = app.indexOf('function ' + name + '(');
  assert.ok(at >= 0, name + ' is in app.js');
  return app.slice(at, app.indexOf('{', at)) + blockFrom(app, at);
}
const num = (name) => { const m = app.match(new RegExp('\\b' + name + ' = (\\d+)')); assert.ok(m, name + ' is in app.js'); return Number(m[1]); };
// The mirror: the beforeinput listener that starts with the helper-field check.
const MIRROR_AT = app.indexOf("document.addEventListener('beforeinput', (e) => {\n        if (!isHelperTarget(e)) return;");
assert.ok(MIRROR_AT > 0, 'the field mirror is in app.js');
const mirrorSrc = '(e) => ' + blockFrom(app, MIRROR_AT + "document.addEventListener('beforeinput', (e) =>".length);

function page({ android = false, live = false } = {}) {
  let clock = 1000;
  const held = [], sent = [];
  const helperTA = { value: '', selectionStart: 0, selectionEnd: 0, setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; } };
  const ctx = {
    console, Math, JSON, Array, String, Number, Object, Set, Map, Promise,
    performance: { now: () => clock },
    window: {}, helperTA,
    isHelperTarget: () => true,
    MOBILE_IME: true, ANDROID: android, APPLE_MOBILE: !android, IOS_REST: ' ',
    imeField: '', mobileComposing: false, imeCommitting: false, typeDiag: null,
    mirrorSentEdit: false, mirrorAfterEdit: '',
    lastCommittedData: null, lastCommittedAt: -Infinity, lastCommitSource: '', inSuspiciousComposition: false,
    DUP_WINDOW_LETTER_MS: 60, DUP_WINDOW_PUNCT_MS: 80, PUNCT_RX: /^[.,!?;:'"\/\\(){}\[\]<>@#$%^&*\-_+=|`~]$/,
    MIRROR_DUP_WINDOW_MS: num('MIRROR_DUP_WINDOW_MS'),
    lastNonMirrorSend: null, lastNonMirrorSendAt: -Infinity,
    lastSendInputData: null, lastSendInputAt: -Infinity, inputEventSerial: 0, lastSendInputSerial: -1,
    suppressMultiCharUntil: -Infinity, suppressNextDataChunk: null, suppressTimer: 0, realBackspacesPending: 0,
    inputSerial: 0, sessionId: 'AAAA1111', heldInput: [], live,
    clearTimeout() {}, predictLocalEcho() {},
    holdInput: (d) => { held.push(d); ctx.heldInput.push({ data: d }); },
    flushHeldInput() {},
    deliverInput: (d) => { sent.push(d); },
  };
  let glue = 'function inputLive() { return live; }\n';
  glue += fnSrc('sendInput') + '\n';
  glue += 'var mirror = ' + mirrorSrc + ';\n';
  vm.runInNewContext(glue, ctx);
  const ev = (data) => ({ inputType: 'insertText', data, isComposing: false, cancelable: true, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; }, stopPropagation() {} });
  return {
    ctx, held, sent,
    // One hardware key: its keydown (counted on the page), xterm's send from
    // the keypress, and `gap` ms later the browser's edit reaching the mirror.
    async key(c, gap) {
      ctx.inputEventSerial++;
      await ctx.sendInput(c);
      clock += gap;
      ctx.mirror(ev(c));
      await Promise.resolve();
    },
    later(ms) { clock += ms; },
  };
}

for (const android of [false, true]) {
  const os = android ? 'android' : 'ios';
  test(os + ': a space held while not live, its echo 8 ms late, is held once', async () => {
    const p = page({ android });
    await p.key(' ', 8);
    assert.deepEqual(p.held, [' '], 'held: ' + JSON.stringify(p.held));
  });
  test(os + ': control: its echo within 5 ms is held once (sendInput\'s own check)', async () => {
    const p = page({ android });
    await p.key(' ', 1);
    assert.deepEqual(p.held, [' ']);
  });
  test(os + ': control: live, its echo 8 ms late is sent once', async () => {
    const p = page({ android, live: true });
    await p.key(' ', 8);
    assert.deepEqual(p.sent, [' ']);
    assert.deepEqual(p.held, []);
  });
  test(os + ': two spaces typed while not live, each echoed late, are two keys', async () => {
    const p = page({ android });
    await p.key(' ', 8);
    p.later(100);
    await p.key(' ', 8);
    assert.deepEqual(p.held, [' ', ' ']);
  });
  test(os + ': an edit the mirror alone sends (no key from xterm) is still sent, after a held key', async () => {
    const p = page({ android });
    await p.key(' ', 8);
    p.later(100);
    // A soft keyboard's key: no keydown with a character, only the edit.
    p.ctx.inputEventSerial++;
    p.ctx.mirror({ inputType: 'insertText', data: 'x', isComposing: false, cancelable: true, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {} });
    await Promise.resolve();
    assert.deepEqual(p.held, [' ', 'x']);
  });
}
