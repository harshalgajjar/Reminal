// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// When a socket a key got nothing back on is given up, judged by the link
// itself. A phone's link stalls for a few seconds with its socket alive (a
// handover, its radio waking); the page gave such a socket up after about
// 3 s of silence, dialled again and sent the whole screen down the same slow
// link: "Reconnecting", "the last character you typed may not have reached
// the session", at every stall. Now:
//   - a stall of a few seconds is waited out (light pings meanwhile);
//   - a socket that is really gone is given up once several pings went
//     unanswered and the silence is past what the link has shown it needs;
//   - a link shown steady gets a short wait, so a dead one there is noticed
//     soon; a link that stalled and came back gets a longer one;
//   - the browser's own word (offline, online, another kind of network) has
//     the socket asked at once, a quick probe: given up only if it does not
//     answer, and then kept while the new one is made. A phone's 'offline'
//     and its connection type flap (cellular, none, cellular) while its
//     socket lives on: given up on the word alone, the socket was closed and
//     keys waited ("waiting for it to connect"), or it was swapped twice.
//
// The page's own functions run here (lifted from app.js) on a clock of the
// test's own, against a stand-in socket.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');

function fnSrc(src, name) {
  const start = src.indexOf('function ' + name + '(');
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
const consts = [...app.matchAll(/\n\s*(const (?:LINK_|RELAY_SILENT_MAX)[^\n]*;)/g)].map((m) => m[1].replace(/^const /, 'var ')).join('\n');
const FNS = ['linkNote', 'linkP99', 'linkStable', 'linkDeadAfter', 'probeDeadline', 'silenceStep', 'linkOffline', 'linkNewNetwork',
  'noteInbound', 'directCarries', 'probeSocket', 'noteKeySent', 'socketDead', 'fastReconnect', 'linkTypeChanged'];

// A page with one live socket; time is the test's.
function page() {
  let clock = 0, seq = 0;
  const timers = [], notes = [], pings = [];
  const dials = [];
  const closed = [];
  const sock = () => { const s = { readyState: 1, send(d) { if (/ping/.test(d)) pings.push(clock); }, close() { s.readyState = 3; closed.push(clock); } }; return s; };
  const ctx = {
    console, Math, JSON, navigator: {},
    Date: { now: () => clock },
    WebSocket: { OPEN: 1, CONNECTING: 0 },
    setTimeout: (f, ms) => { const t = { at: clock + ms, f, id: ++seq }; timers.push(t); return t.id; },
    clearTimeout: (id) => { const i = timers.findIndex((t) => t.id === id); if (i >= 0) timers.splice(i, 1); },
    ws: sock(), probe: null, echoWatch: 0, unechoed: 0, wsRtt: 0, manualClose: false, fatal: false,
    rtcTerm: null, termInAt: 0, sealState: null, notShownTimer: 0, chipRefreshThrottled() {},
    authed: true, agentLive: true, helloShown: true, reconnectMessagePending: false, winStreamsNeedRestart: false, backoffMs: 1000,
    linkRtts: [], linkStalls: [], silence: null, linkType: '',
    liveLost() {}, dbg() {}, cancelReconnect() {},
    viewerNote: (t) => notes.push(t),
    openSocket: () => { dials.push(clock); ctx.ws = sock(); },
  };
  vm.createContext(ctx);
  const fns = FNS.map((n) => fnSrc(app, n)).filter(Boolean).join('\n');
  vm.runInContext(consts + '\n' + fns + '\nthis.__f = { noteInbound, noteKeySent, probeSocket,' +
    ' linkOffline: typeof linkOffline === "function" ? linkOffline : null, linkNewNetwork: typeof linkNewNetwork === "function" ? linkNewNetwork : null,' +
    ' fastReconnect, linkTypeChanged: typeof linkTypeChanged === "function" ? linkTypeChanged : null };', ctx);
  const f = ctx.__f;
  const p = {
    ctx, notes, pings, dials, closed, now: () => clock,
    advance(ms) {
      const end = clock + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at || a.id - b.id);
        const t = timers[0];
        if (!t || t.at > end) break;
        timers.shift(); clock = t.at; t.f();
      }
      clock = end;
    },
    key() { f.noteKeySent(1); },
    inbound() { f.noteInbound(ctx.ws); },
    // n keys, each answered after ms (a link's ordinary round trips).
    steady(n, ms) { for (let i = 0; i < n; i++) { p.key(); p.advance(ms); p.inbound(); p.advance(500); } },
    f,
  };
  return p;
}

for (const stall of [3000, 4000, 5000]) {
  test(`a key typed into a ${stall / 1000} s stall on a phone's link is waited out: no redial, nothing said lost`, () => {
    const p = page();
    p.key();
    p.advance(stall);
    p.inbound();
    p.advance(30000);
    assert.deepEqual(p.dials, [], 'redialled during a ' + stall + ' ms stall');
    assert.deepEqual(p.notes, []);
    assert.ok(p.pings.length >= 2, 'light pings went meanwhile: ' + p.pings.length);
  });
}

test('a socket really gone is given up, after unanswered pings, within the link\'s deadline', () => {
  const p = page();
  p.key();
  p.advance(30000);
  assert.equal(p.dials.length, 1, 'never given up');
  assert.ok(p.dials[0] >= 8000 && p.dials[0] <= 10000, 'given up at ' + p.dials[0] + ' ms (unknown link: the mobile floor, 8 s)');
  assert.ok(p.pings.filter((t) => t < p.dials[0]).length >= 3, 'after at least 3 unanswered pings');
  assert.match(p.notes[0] || '', /the last 1 character you typed may not have reached the session/);
});

test('a steady desk link: a dead socket is noticed soon (short learned deadline)', () => {
  const p = page();
  p.steady(10, 40);            // ten quick round trips, no stall
  const at = p.now();
  p.key();
  p.advance(30000);
  assert.equal(p.dials.length, 1);
  const took = p.dials[0] - at;
  assert.ok(took >= 3000 && took <= 4500, 'given up after ' + took + ' ms (steady link: 3 s floor, 3 pings at 1, 2, 4 s)');
});

test('a link that stalled and came back gets a longer wait: a 7 s stall after a 6 s one is waited out', () => {
  const p = page();
  p.key(); p.advance(6000); p.inbound(); p.advance(500); // a 6 s stall, came back
  p.key(); p.advance(7000); p.inbound();
  p.advance(30000);
  assert.deepEqual(p.dials, [], 'the longer stall, shown before to come back, was given up');
});

// The connection type's change event, as the page handles it (a page with
// the handler inline: as it was written there).
function typeChange(p, t) {
  if (p.f.linkTypeChanged) { p.f.linkTypeChanged(t); return; }
  if (t && p.ctx.linkType && t !== p.ctx.linkType) { p.ctx.linkType = t; p.f.linkNewNetwork(); } else if (t) p.ctx.linkType = t;
}

test('offline then online within 2 s, the socket still answering: not given up, not closed, keys flow', () => {
  const p = page();
  const first = p.ctx.ws;
  p.key();
  p.f.linkOffline();
  p.advance(300);
  p.inbound();            // the key's echo: the socket lives
  p.advance(1200);
  p.f.fastReconnect();    // 'online'
  p.advance(200);
  p.inbound();            // the probe answered
  p.advance(30000);
  assert.deepEqual(p.dials, [], 'redialled on the browser\'s word alone');
  assert.deepEqual(p.closed, [], 'the live socket was closed');
  assert.equal(p.ctx.ws, first, 'the same socket carries on');
  assert.deepEqual(p.notes, [], 'nothing said lost');
});

test('a connection type flap (cellular, none, cellular), the socket answering: no swap', () => {
  const p = page();
  const first = p.ctx.ws;
  typeChange(p, 'cellular');
  p.advance(1000);
  typeChange(p, 'none');
  p.advance(200);
  typeChange(p, 'cellular');
  p.advance(200);
  p.inbound();            // the socket answers
  p.advance(30000);
  assert.deepEqual(p.dials, [], 'swapped on a type flap');
  assert.deepEqual(p.closed, []);
  assert.equal(p.ctx.ws, first);
});

test('control: offline, and the socket really died: given up after the probe\'s deadline, kept while the new one is made', () => {
  const p = page();
  p.key();
  p.f.linkOffline();
  p.advance(30000);
  assert.equal(p.dials.length, 1, 'given up once');
  assert.ok(p.dials[0] >= 1000 && p.dials[0] <= 3000, 'after the probe\'s deadline: ' + p.dials[0] + ' ms');
  assert.ok(p.pings.length >= 1, 'asked first');
  const q = page();
  q.f.linkNewNetwork();
  q.advance(30000);
  assert.equal(q.dials.length, 1, 'a new network, the socket silent: given up');
  assert.ok(q.dials[0] >= 1000 && q.dials[0] <= 3000, 'after the probe\'s deadline: ' + q.dials[0] + ' ms');
});

test('late answers are learnt, capped: a 12 s stall after a 7 s one is waited out, and counted as 10 s', () => {
  const p = page();
  p.key(); p.advance(7000); p.inbound(); p.advance(500);  // a late answer, under the 8 s floor
  assert.ok(p.ctx.linkRtts.includes(7000), 'learnt: ' + JSON.stringify(p.ctx.linkRtts));
  p.key(); p.advance(12000); p.inbound();                // the wait it learnt (3 x 7 s) covers it
  assert.deepEqual(p.dials, [], 'the 12 s stall was given up');
  assert.ok(Math.max(...p.ctx.linkRtts) === 10000, 'a sample capped at 10 s: ' + JSON.stringify(p.ctx.linkRtts));
});
