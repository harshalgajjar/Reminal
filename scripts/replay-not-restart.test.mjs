// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A replay the page's own resume asked for is never read as the agent
// starting to count again.
//
// The case this was found by (offline, at phone width, a slow link: 1.5 s
// each way, 2 % loss, 7 s freezes): after a reconnect the page asked the
// agent to resume from seq 473 twice on one socket (the owner answer came on
// a retried attempt). The first replay moved the page's last seq to 508; the
// second replay's first frame, 474, then came 34 behind it. "Far behind" is
// how the page tells a hot restart of the agent, so it set its last seq to 0
// and drew every replayed frame a second time: on the screen, a command line
// drawn twice, while the shell and the program got it once.
//
// The page's own data handler decides with frameSeqRestart (lifted from
// app.js); before it, the handler's test was `msg.seq === 1 || msg.seq + 32 <
// lastSeq`, kept here as the old rule.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');

function fnSrc(src, name) {
  let start = src.indexOf('function ' + name + '(');
  if (start < 0) return '';
  let i = src.indexOf('{', start), depth = 0, q = '';
  for (; i < src.length; i++) {
    const ch = src[i];
    if (q) { if (ch === '\\') i++; else if (ch === q) q = ''; continue; }
    if (ch === '/' && src[i + 1] === '/') { i = src.indexOf('\n', i); continue; }
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '{') depth++;
    else if (ch === '}' && --depth === 0) return src.slice(start, i + 1);
  }
  throw new Error(name + ': no end');
}
// The page's rule as app.js has it now: its function when it has one, else
// the handler's old inline test.
function pageRule() {
  const src = fnSrc(app, 'frameSeqRestart');
  if (src) { const ctx = {}; vm.runInNewContext(src, ctx); return ctx.frameSeqRestart; }
  assert.ok(app.includes('msg.seq === 1 || msg.seq + 32 < lastSeq'), 'the handler\'s restart test is in app.js');
  return (seq, last) => seq === 1 || seq + 32 < last;
}

test('the recorded case: a second replay of what this socket asked for is not a restart', () => {
  const restart = pageRule();
  assert.equal(restart(474, 508, 473), false, 'frame 474, last 508, this socket resumed from 473: a replay, never a restart (it was drawn again)');
});

test('the data handler decides with frameSeqRestart, on the socket\'s own resume', () => {
  assert.ok(/frameSeqRestart\(msg\.seq, lastSeq, ws && ws\.__resumedFrom\)/.test(app), 'the handler asks frameSeqRestart');
  assert.ok(/ws\.__resumedFrom = lastSeq/.test(app), 'sendResume keeps the lowest seq the socket asked from');
});

test('a hot restart is still told', () => {
  const restart = pageRule();
  assert.equal(restart(1, 508, 473), true, 'seq 1: a new count');
  assert.equal(restart(5, 508, 473), true, 'far behind and below what this socket asked from: a new count');
  assert.equal(restart(474, 508, undefined), true, 'no resume on this socket: far behind is a restart, as before');
  assert.equal(restart(500, 508, 473), false, 'just behind: a duplicate, dropped, never a restart');
});
