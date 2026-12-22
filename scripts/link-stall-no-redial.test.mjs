// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A phone's link stalls for a few seconds with its socket alive (a handover,
// its radio waking): a key typed then gets nothing back for that long. The
// page gave such a socket up after about 3 s of silence (the echo watch,
// then a ping unanswered), dialled again and sent the whole screen down the
// same slow link: "Reconnecting", "the last character you typed may not
// have reached the session", on every stall. A stall of a few seconds is now
// waited out on the socket the key went on; a socket that is really gone is
// still given up, and when the network comes back or the page is shown
// again a dead socket is still given up fast.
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
const constLine = (name) => { const m = app.match(new RegExp('\\n\\s*(const ' + name + ' = [^\\n]*;)')); return m ? m[1] : ''; };

// A page with one live socket; time is the test's.
function page(rtt = 100) {
  let clock = 0, seq = 0;
  const timers = [];
  const sent = [], notes = [];
  let redials = 0;
  const sock = { readyState: 1, send(d) { sent.push(d); } };
  const ctx = {
    console, Math, JSON,
    Date: { now: () => clock },
    WebSocket: { OPEN: 1, CONNECTING: 0 },
    setTimeout: (f, ms) => { const t = { at: clock + ms, f, id: ++seq }; timers.push(t); return t.id; },
    clearTimeout: (id) => { const i = timers.findIndex((t) => t.id === id); if (i >= 0) timers.splice(i, 1); },
    ws: sock, probe: null, echoWatch: 0, unechoed: 0, wsRtt: rtt, manualClose: false, fatal: false,
    rtcTerm: null, termInAt: 0, sealState: null, notShownTimer: 0, chipRefreshThrottled() {},
    authed: true, agentLive: true, helloShown: true, reconnectMessagePending: false, winStreamsNeedRestart: false, backoffMs: 1000,
    liveLost() {}, dbg() {}, cancelReconnect() {},
    viewerNote: (t) => notes.push(t),
    openSocket: () => { redials++; },
  };
  vm.createContext(ctx);
  const consts = ['LINK_STALL_MS', 'WS_RTT_CAP_MS', 'RELAY_SILENT_MAX'].map(constLine).filter(Boolean).join('\n');
  const fns = ['probeDeadline', 'echoDeadline', 'noteInbound', 'directCarries', 'probeSocket', 'noteKeySent', 'socketDead'].map((n) => fnSrc(app, n)).filter(Boolean).join('\n');
  vm.runInContext(consts.replace(/\bconst /g, 'var ') + '\n' + fns + '\nthis.__fns = { noteInbound, probeSocket, noteKeySent };', ctx);
  const f = ctx.__fns;
  return {
    ctx, sent, notes, get redials() { return redials; },
    // Runs every timer due by ms from now, in order, as the clock reaches it.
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
    back() { f.probeSocket('back'); },
  };
}

for (const stall of [3000, 4000, 5000]) {
  test(`a key typed into a ${stall / 1000} s link stall waits it out on its socket: no redial, nothing said lost`, () => {
    const p = page();
    p.key();
    p.advance(stall);      // nothing back for the stall
    p.inbound();           // then its echo (and the ping's answer) arrives
    p.advance(20000);
    assert.equal(p.redials, 0, 'the socket was given up and dialled again during a ' + stall + ' ms stall');
    assert.deepEqual(p.notes, [], 'no "the connection dropped" for a stall');
  });
}

test('a socket that is really gone (nothing ever back) is still given up and dialled again', () => {
  const p = page();
  p.key();
  p.advance(15000);
  assert.equal(p.redials, 1, 'a dead socket was never given up');
  assert.match(p.notes[0] || '', /the last 1 character you typed may not have reached the session/);
});

test('the network back, or the page shown again: a silent socket is given up fast, as before', () => {
  const p = page();
  p.back();
  p.advance(2000);
  assert.equal(p.redials, 1, 'given up within 2 s');
});

test('a late answer is learnt into the round trip, at most WS_RTT_CAP_MS', () => {
  const p = page(100);
  p.key();
  p.advance(7000);       // the ping, answered 5.5 s late
  p.inbound();
  assert.ok(p.ctx.wsRtt > 100, 'the late answer counted: ' + p.ctx.wsRtt);
  assert.ok(p.ctx.wsRtt <= 4000, 'capped: ' + p.ctx.wsRtt);
  assert.equal(p.redials, 0);
});
