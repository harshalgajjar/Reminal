// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The resume a page sends right behind its handshake says the size of its
// terminal. The machine holds a joiner's first screen for that joiner's size,
// which the page can send sealed only once the handshake's answer brings the
// key: a round trip later. Said on the resume, a machine whose terminal is
// already that size sends the screen at once.
//
// sendResume runs here, lifted from app.js, on a stand-in socket.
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

function page(wrap) {
  const sent = [];
  const ctx = {
    JSON,
    WebSocket: { OPEN: 1 },
    ownsTerminal: true, viewerId: 'v1', snapPartsOff: false, lastSeq: 0,
    ws: { readyState: 1, send: (t) => sent.push(JSON.parse(t)) },
    DecompressionStream: function () {},
    resumeHoldStart() {},
    // The terminal's measured size, without committing it as reported.
    TermSize: { peek: () => wrap },
  };
  vm.runInNewContext(need('sendResume') + '\n' + need('snapPartsOK') + '\n', ctx);
  return { ctx, sent };
}

test('the resume says the size the terminal measures', () => {
  const p = page({ cols: 132, rows: 41 });
  p.ctx.sendResume();
  assert.equal(p.sent.length, 1);
  assert.equal(p.sent[0].type, 'resume');
  assert.equal(p.sent[0].cols, 132);
  assert.equal(p.sent[0].rows, 41);
});

test('control: a terminal with nothing to measure says no size, and the resume goes as before', () => {
  const p = page(null);
  p.ctx.sendResume();
  assert.equal(p.sent.length, 1);
  assert.equal(p.sent[0].type, 'resume');
  assert.equal(p.sent[0].from_seq, 0);
  assert.equal('cols' in p.sent[0], false);
  assert.equal('rows' in p.sent[0], false);
});
