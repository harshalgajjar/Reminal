// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// When a socket a key got nothing back on is given up, judged by the link
// itself. A phone's link stalls for a few seconds with its socket alive (a
// handover, its radio waking); the page gave such a socket up after about
// 3 s of silence, dialled again and sent the whole screen down the same slow
// link: "Reconnecting", "the last character you typed may not have reached
// the session", at every stall. Now:
//   - a stall of a few seconds is waited out (light pings meanwhile), and
//     learnt once it comes back;
//   - the judge never closes a socket (the owner's rules, traces from
//     a released viewer): past a few round trips it dials a new one alongside and keeps
//     the old (a hedge, judge-hedge.test.mjs); no hedge allowed, it pings on;
//   - a key sent while output streams anyway is no round trip;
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
const consts = [...app.matchAll(/\n\s*(const (?:LINK_|RELAY_SILENT_MAX|HEDGE_)[^\n]*;)/g)].map((m) => m[1].replace(/^const /, 'var ')).join('\n');
const FNS = ['relayPing', 'linkNote', 'linkP99', 'linkStable', 'linkDeadAfter', 'probeDeadline', 'silenceStep', 'linkOffline', 'linkNewNetwork',
  'noteInbound', 'directCarries', 'probeSocket', 'noteKeySent', 'socketDead', 'fastReconnect', 'linkTypeChanged',
  'linkRttP90', 'hedgeAfter', 'hedgeAllowed', 'socketHedge', 'silenceOver', 'noteDirectInbound'];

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
    hedgeTimes: [], hedgeSince: 0, lastInAt: 0, nextDialWhy: '', cryptoKey: 'K1', lastSeq: 10, mbbPrev: null, switchingTo: '', keyByPin: false,
    liveLost() {}, busyWaitEnd() {}, busyWait: null, dbg() {}, cancelReconnect() {},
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

// The judge never closes a socket (the owner's rules): past hedgeAfter it
// dials a new one alongside and keeps the old (judge-hedge.test.mjs for the
// old answering first). Here the stand-in openSocket only counts the dial.
// A hedge not allowed (its backoff never over): the silence goes on, pinged.
const noHedge = (p) => { p.ctx.hedgeTimes = [Number.MAX_SAFE_INTEGER]; };

for (const stall of [3000, 4000, 5000]) {
  test(`a key typed into a ${stall / 1000} s stall on a phone's link: never closed, at most one hedge, nothing said lost`, () => {
    const p = page();
    p.key();
    p.advance(stall);
    p.inbound();
    p.advance(30000);
    assert.ok(p.dials.length <= 1, 'more than one new socket during a ' + stall + ' ms stall: ' + p.dials);
    assert.deepEqual(p.closed, [], 'the stalled socket closed');
    assert.deepEqual(p.notes, []);
    assert.ok(p.pings.length >= 1, 'a light ping went meanwhile: ' + p.pings.length);
  });
  test(`with no hedge allowed, a ${stall / 1000} s stall is waited out: no redial, pinged, learnt`, () => {
    const p = page();
    noHedge(p);
    p.key();
    p.advance(stall);
    p.inbound();
    p.advance(30000);
    assert.deepEqual(p.dials, []);
    assert.deepEqual(p.notes, []);
    assert.ok(p.pings.length >= 2, 'light pings went meanwhile: ' + p.pings.length);
    assert.ok(p.ctx.linkStalls.includes(stall), 'the stall that came back is learnt: ' + JSON.stringify(p.ctx.linkStalls));
  });
}

test('a socket really gone: a new one is dialled alongside within about a second, the old one never closed', () => {
  const p = page();
  p.key();
  p.advance(30000);
  assert.equal(p.dials.length, 1, 'dialled once');
  assert.ok(p.dials[0] >= 1000 && p.dials[0] <= 1500, 'dialled at ' + p.dials[0] + ' ms');
  assert.deepEqual(p.closed, [], 'the judge closed a socket');
  assert.deepEqual(p.notes, [], 'a hedge says nothing lost (the old may yet answer)');
});

test('with no hedge allowed, the judge never gives a silent socket up: it pings on', () => {
  const p = page();
  noHedge(p);
  p.key();
  p.advance(30000);
  assert.deepEqual(p.dials, []);
  assert.deepEqual(p.closed, []);
  assert.ok(p.pings.length >= 6, 'pinged on: ' + p.pings.length);
});

test('a busy session: keys answered by output already streaming are not round trips (the link not taken as steady)', () => {
  const p = page();
  for (let i = 0; i < 12; i++) { p.inbound(); p.advance(50); p.key(); p.advance(30); p.inbound(); p.advance(400); }
  assert.ok(!p.ctx.linkRtts.some((x) => x <= 30), 'busy samples learnt as round trips: ' + JSON.stringify(p.ctx.linkRtts));
});

test('a link that stalled and came back gets a longer wait: a 7 s stall after a 6 s one is waited out', () => {
  const p = page();
  noHedge(p);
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
  noHedge(p);
  p.key(); p.advance(7000); p.inbound(); p.advance(500);  // a late answer, under the 8 s floor
  assert.ok(p.ctx.linkRtts.includes(7000), 'learnt: ' + JSON.stringify(p.ctx.linkRtts));
  p.key(); p.advance(12000); p.inbound();                // the wait it learnt (3 x 7 s) covers it
  assert.deepEqual(p.dials, [], 'the 12 s stall was given up');
  assert.ok(Math.max(...p.ctx.linkRtts) === 10000, 'a sample capped at 10 s: ' + JSON.stringify(p.ctx.linkRtts));
});
