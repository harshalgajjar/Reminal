// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A tab whose terminal is covered by another view was counted as looking.
// The tab says it is away only on its resize report, and the agent forgets
// every viewer's report whenever one leaves (the relay says only how many are
// left), then asks those still there to report again. A covered terminal
// whose box has nothing to measure (a view that takes its place) sent no
// report at all, so its away was never said, or was forgotten for good after
// a leave or its own re-attach.
//
// The page's report (TermSize's report, lifted from app.js) runs here with the
// terminal covered and nothing to measure.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
function fnSrc(name) {
  const start = app.indexOf('function ' + name + '(');
  if (start < 0) return '';
  let i = app.indexOf('{', start), depth = 0, q = '';
  for (; i < app.length; i++) {
    const ch = app[i];
    if (q) { if (ch === '\\') i++; else if (ch === q) q = ''; continue; }
    if (ch === '/' && app[i + 1] === '/') { i = app.indexOf('\n', i); continue; }
    if (ch === "'" || ch === '"' || ch === '`') q = ch;
    else if (ch === '{') depth++;
    else if (ch === '}' && --depth === 0) return app.slice(start, i + 1);
  }
  return '';
}

function tab({ covered = true, wrap = null } = {}) {
  const ctx = { sent: [], ownsTerminal: true, agentLive: true, cryptoKey: 'K1', covered, wrap };
  ctx.measure = () => ctx.wrap;
  ctx.TermSight = { inSight: () => !ctx.covered };
  ctx.sizeTrace = () => {};
  ctx.send = (m) => { ctx.sent.push(m); return Promise.resolve(true); };
  let glue = 'var lastReportC = 0, lastReportR = 0, lastReportAway = null, lastReportKey = null, lastSightAway = null, lastSightKey = null;\n';
  for (const n of ['report', 'forgetReported', 'reportSight']) { const s = fnSrc(n); if (n !== 'reportSight') assert.ok(s, n + ' is in app.js'); glue += s + '\n'; }
  vm.runInNewContext(glue, ctx);
  const awaySaid = () => ctx.sent.filter((m) => m.type === 'resize').map((m) => m.away);
  return { ctx, awaySaid };
}

test('a covered terminal with nothing to measure still says it is away', () => {
  const t = tab();
  t.ctx.report();
  assert.deepEqual(t.awaySaid(), [true], 'no report was sent: the agent takes the tab as looking');
});

test('asked again after another viewer left (the agent forgot every report), it says away again', () => {
  const t = tab();
  t.ctx.report();
  t.ctx.forgetReported(); // the agent's "tell me your size" (adoptPty(0, 0))
  t.ctx.report();
  assert.deepEqual(t.awaySaid(), [true, true]);
});

test('its own socket made again (a re-attach: a new session key), it says away again', () => {
  const t = tab();
  t.ctx.report();
  t.ctx.cryptoKey = 'K2';
  t.ctx.report();
  assert.deepEqual(t.awaySaid(), [true, true]);
});

test('nothing changed and nobody asked: said once, not on every look', () => {
  const t = tab();
  t.ctx.report();
  t.ctx.report();
  t.ctx.report();
  assert.deepEqual(t.awaySaid(), [true]);
});

test('uncovered with nothing to measure: says it is looking', () => {
  const t = tab({ covered: false });
  t.ctx.report();
  assert.deepEqual(t.awaySaid(), [false]);
});

test('control: a terminal with a size reports it, with its sight, as before', () => {
  const t = tab({ covered: true, wrap: { cols: 120, rows: 40 } });
  t.ctx.report();
  t.ctx.covered = false;
  t.ctx.report();
  assert.deepEqual(t.ctx.sent.map((m) => [m.cols, m.rows, m.away]), [[120, 40, true], [120, 40, false]]);
});
