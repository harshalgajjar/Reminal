// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The Host menu's "Connection" readout: how long a round trip takes to the
// relay and to the computer, and which way keys go.
//
//   Connection                                  84 ms
//   [#### green ####|  ##### grey #####                 ]
//   ▪ Your computer to the relay                37 ms
//   ▪ The relay to this device                  47 ms
//   Keys go                         through the relay
//
// The bar: the Memory and CPU meter's, in sections, each at its own width
// on a scale of 250 ms (stepping to 500, then 1000, while the menu is open).
// Through the relay, the computer to the relay (c - r) then the relay to
// this device (r); direct or through a helper server, one section (c). The
// top value is c. Drawn only when what it shows changes.
//
// About one sample every 2 s, each line the median of its last 5, and only
// while the menu is open with the page shown and focused, on a live
// connection (rttSync starts and stops it):
//   - the relay: a ping, timed to the next pong. Pongs carry no id, so no
//     ping goes while the page's own probe (or a key's silence, which pings
//     too) is out;
//   - the computer: on the path keys go now. On the relay a sealed term_ack
//     whose data is {"p": nonce}; the computer answers it at once with the
//     nonce (p). On the direct channel {"p": nonce}, answered {"pong": nonce},
//     only to a computer whose offer says rtt;
//   - a computer that answers without the nonce (or whose offer does not say
//     rtt) is older: "update reminal there to see this";
//   - "measuring" until the first sample, "no answer" after 5 s without one;
//   - reconnecting: the readings cleared, the track empty, no rows.
//
// The page's own functions run here (lifted from app.js) against stand-in
// sockets, a stand-in document and direct channel, on a clock of the test's own.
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
const line = (re, what) => { const m = app.match(re); assert.ok(m, what + ' is in app.js'); return m[1]; };
// The computer-to-relay leg (rttRelayLeg), lifted into a page.
const leg = (p) => { vm.runInContext(need('rttRelayLeg'), p.ctx); return p.ctx.rttRelayLeg(); };

const PAGE = ['rttFresh', 'rttWanted', 'rttSync', 'rttTick', 'rttAskComputer', 'rttKeysGo', 'rttPong', 'rttOnAck', 'rttOnDirect',
  'rttAdd', 'rttMedian', 'rttRowsHTML', 'renderRtt', 'rttConnected', 'rttRelayLeg', 'rttScaleFor', 'rttView', 'rttTopHTML', 'rttPatch', 'directCarries', 'relayPing', 'relayPingsOut'];
// The page's own probe, with what it reads (test 7).
const BEAT = ['probeSocket', 'noteInbound', 'silenceOver', 'linkNote',
  'probeDeadline', 'linkDeadAfter', 'linkP99', 'linkStable'];
const BEAT_CONSTS = ['LINK_SAMPLES', 'LINK_FLOOR_STABLE_MS', 'LINK_RTT_K'];

// A stand-in for #host-rtt and the parts of the readout inside it: every
// write is counted (writes), and the parts with an id are found again by
// getElementById, as the page draws them, then changes them in place.
function readoutDom() {
  const writes = [];
  let parts = {};
  const part = (id, attrs, inner) => {
    const n = { id, attrs };
    let html = inner, width = ((attrs.style || '').match(/width:([^;]*)/) || [])[1] || '';
    n.style = {};
    Object.defineProperty(n.style, 'width', { get: () => width, set: (v) => { writes.push(id + ' width'); width = v; } });
    Object.defineProperty(n, 'innerHTML', { get: () => html, set: (v) => { writes.push(id + ' html'); html = String(v); } });
    Object.defineProperty(n, 'textContent', { get: () => html.replace(/<[^>]+>/g, ''), set: (v) => { writes.push(id + ' text'); html = String(v); } });
    n.setAttribute = (k, v) => { writes.push(id + ' ' + k); attrs[k] = String(v); };
    n.getAttribute = (k) => attrs[k];
    return n;
  };
  let html = '';
  const rows = {
    get innerHTML() { return html; },
    set innerHTML(v) {
      writes.push('host-rtt html');
      html = String(v);
      parts = {};
      for (const m of html.matchAll(/<(\w+)((?:\s+[\w-]+="[^"]*")*)>/g)) {
        const attrs = Object.fromEntries([...m[2].matchAll(/([\w-]+)="([^"]*)"/g)].map((a) => [a[1], a[2]]));
        if (!attrs.id) continue;
        const from = m.index + m[0].length, end = html.indexOf('</' + m[1] + '>', from);
        parts[attrs.id] = part(attrs.id, attrs, m[1] === 'span' ? html.slice(from, end) : '');
      }
    },
  };
  return { rows, writes, get: (id) => parts[id] || null };
}

function page({ beat = false } = {}) {
  let clock = 1_000_000, tid = 0;
  const timers = [];
  const host = { open: false };
  const dom = readoutDom(), rows = dom.rows;
  const doc = { hidden: false, focused: true, hasFocus: () => doc.focused,
    getElementById: (id) => (id === 'host' ? host : id === 'host-rtt' ? rows : dom.get(id)) };
  const mkSock = () => { const s = { readyState: 1, sent: [], send(t) { s.sent.push(JSON.parse(t)); } }; return s; };
  const ctx = {
    console, Math, JSON, Number, String, Array, Object, Promise, btoa, atob,
    Date: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f, id: ++tid }; timers.push(t); return t.id; },
    clearTimeout: (id) => { const i = timers.findIndex((t) => t.id === id); if (i >= 0) timers.splice(i, 1); },
    document: doc, WebSocket: { OPEN: 1 },
    ws: mkSock(), authed: true, cryptoKey: 'K', sessionId: 'S1', sealState: { stream: 1 },
    probe: null, silence: null, rtcTerm: null, rtcRelayed: false, termInAt: 0, wsRtt: 0,
    lastHostInfo: { hostname: 'box' }, termAcking: () => true,
    encrypt: async (_k, d) => 'sealed:' + btoa(d),
    escHTML: (s) => String(s),
    rtt: null, rttTimer: 0,
  };
  let glue = 'var ' + line(/\n\s*const (RTT_[^\n]*;)/, 'the readout\'s numbers') + '\n';
  for (const n of PAGE) glue += need(n) + '\n';
  if (beat) {
    Object.assign(ctx, {
      deaths: [],
      socketDead: (why) => { ctx.deaths.push(why); },
      chipRefreshThrottled: () => {}, notShownTimer: 0,
      manualClose: false, fatal: false,
      lastInAt: 0, linkRtts: [], linkStalls: [], echoWatch: 0, unechoed: 0,
    });
    for (const c of BEAT_CONSTS) glue += 'var ' + line(new RegExp('\\n\\s*const (' + c + ' [^\\n]*;)'), c) + '\n';
    for (const n of BEAT) glue += need(n) + '\n';
  }
  vm.createContext(ctx);
  vm.runInContext(glue, ctx);
  ctx.rtt = ctx.rttFresh('');
  const settle = async () => { for (let i = 0; i < 6; i++) await new Promise((r) => setImmediate(r)); };
  const p = {
    ctx, host, doc, rows, dom, mkSock, settle,
    // The readout as the page shows it now (drawn whole, then changed in
    // place): the top value, the sections' widths, the rows' values, the
    // way keys go, the bar's label, and the rows' labels.
    shown() {
      const g = (id) => dom.get('host-rtt-' + id), t = (id) => (g(id) ? g(id).textContent : undefined);
      const labels = [...rows.innerHTML.matchAll(/<span class="l">(.*?)<\/span>/g)].map((m) => m[1].replace(/<[^>]+>/g, ''));
      return {
        top: t('top'), w1: g('s1') ? g('s1').style.width : undefined, w2: g('s2') ? g('s2').style.width : undefined,
        v1: t('v1'), v2: t('v2'), keys: t('k'), aria: g('bar') ? g('bar').getAttribute('aria-label') : undefined, labels,
      };
    },
    now: () => clock,
    timers: () => timers.length,
    async advance(ms) {
      const end = clock + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at || a.id - b.id);
        const t = timers[0];
        if (!t || t.at > end) break;
        timers.shift(); clock = Math.max(clock, t.at); t.f();
        await settle();
      }
      clock = end;
      await settle();
    },
    // The menu opened (its toggle handler).
    async open() { host.open = true; ctx.rttSync(); await settle(); },
    pings: (s = ctx.ws) => s.sent.filter((m) => m.type === 'ping').length,
    asks: (s = ctx.ws) => s.sent.filter((m) => m.type === 'term_ack'),
    // The nonce of the last request on the relay.
    lastNonce(s = ctx.ws) { const a = p.asks(s); return JSON.parse(atob(a[a.length - 1].data.slice(7))).p; },
    // A direct channel, carrying (its computer's offer said rtt, or not).
    direct({ rttFlag = true, relayed = false } = {}) {
      const ch = { readyState: 'open', __rtt: rttFlag, sent: [], send(t) { ch.sent.push(JSON.parse(t)); } };
      ctx.rtcTerm = ch; ctx.rtcRelayed = relayed; ctx.termInAt = clock;
      return ch;
    },
    // One round: what went out at this tick answered after relayMs and compMs.
    async round(relayMs, compMs) {
      const s = ctx.ws, nonce = p.lastNonce();
      const t0 = clock;
      const a = [[relayMs, () => ctx.rttPong(s)], [compMs, () => ctx.rttOnAck({ s: 1, n: 0, e: 'e1', p: nonce })]].sort((x, y) => x[0] - y[0]);
      await p.advance(a[0][0]); a[0][1]();
      await p.advance(a[1][0] - a[0][0]); a[1][1]();
      await p.advance(2000 - (clock - t0)); // to the next tick
    },
  };
  return p;
}

test('1. open, shown and focused: one ping and one nonced term_ack about every 2 s; nothing while closed', async () => {
  const p = page();
  await p.advance(10000);
  p.ctx.rttSync();
  await p.advance(10000);
  assert.equal(p.ctx.ws.sent.length, 0, 'nothing sent while the menu is closed');
  await p.open();
  assert.equal(p.pings(), 1, 'a ping at once');
  assert.equal(p.asks().length, 1, 'a request to the computer at once');
  const ask = p.asks()[0];
  assert.ok(/^sealed:/.test(ask.data), 'the request is sealed');
  const n1 = p.lastNonce();
  assert.ok(typeof n1 === 'string' && n1.length >= 6, 'the request carries a nonce: ' + n1);
  for (let i = 0; i < 4; i++) await p.round(40, 120);
  assert.equal(p.pings(), 5, 'one ping every 2 s');
  assert.equal(p.asks().length, 5, 'one request every 2 s');
  const nonces = p.asks().map((a) => JSON.parse(atob(a.data.slice(7))).p);
  assert.equal(new Set(nonces).size, 5, 'a new nonce each time');
  assert.equal(p.timers(), 1, 'one timer, no more');
});

test('2. closed, blurred, hidden, another session or a disconnect: no more sends, the timer cleared', async () => {
  for (const [what, stop] of [
    ['closed', (p) => { p.host.open = false; }],
    ['blurred', (p) => { p.doc.focused = false; }],
    ['hidden', (p) => { p.doc.hidden = true; }],
    ['another session', (p) => { p.ctx.sessionId = 'S2'; p.host.open = false; }],
    ['disconnected', (p) => { p.ctx.ws = null; p.ctx.authed = false; }],
    ['socket closed', (p) => { p.ctx.ws.readyState = 3; p.ctx.ws = null; }],
  ]) {
    const p = page();
    await p.open();
    await p.round(40, 120);
    const s = p.ctx.ws;
    const before = s.sent.length;
    stop(p);
    p.ctx.rttSync();
    assert.equal(p.ctx.rttTimer, 0, what + ': the timer cleared');
    assert.equal(p.timers(), 0, what + ': nothing left running');
    await p.advance(20000);
    assert.equal(s.sent.length, before, what + ': nothing more sent');
  }
  // A tick that finds the page hidden (its event missed) stops by itself.
  const p = page();
  await p.open();
  p.doc.hidden = true;
  await p.advance(10000);
  assert.equal(p.pings(), 1, 'no ping once hidden');
  assert.equal(p.timers(), 0, 'nothing left running');
});

test('2. a sample whose session or socket changed in flight is dropped', async () => {
  const p = page();
  await p.open();
  const s = p.ctx.ws, nonce = p.lastNonce();
  p.ctx.ws = p.mkSock(); // a new socket (a reconnect)
  await p.advance(40);
  p.ctx.rttPong(s);
  p.ctx.rttOnAck({ s: 1, n: 0, e: 'e1', p: nonce });
  assert.equal(p.ctx.rtt.relay.length, 0, 'no relay sample across a new socket');
  assert.equal(p.ctx.rtt.comp.length, 0, 'no computer sample across a new socket');
  const q = page();
  await q.open();
  const n2 = q.lastNonce();
  q.ctx.sessionId = 'S2';
  await q.advance(40);
  q.ctx.rttPong(q.ctx.ws);
  q.ctx.rttOnAck({ s: 1, n: 0, e: 'e1', p: n2 });
  assert.equal(q.ctx.rtt.relay.length, 0, 'no relay sample across another session');
  assert.equal(q.ctx.rtt.comp.length, 0, 'no computer sample across another session');
});

const RELAY_LABELS = ['Connection', 'Your computer to the relay', 'The relay to this device', 'Keys go'];
const DIRECT_LABELS = ['Connection', 'Your computer to this device', 'Keys go'];

test('3. through the relay: a bar in two sections, its rows, their medians, in the exact words', async () => {
  const p = page();
  await p.open();
  assert.deepEqual(p.shown(), { top: 'measuring', w1: '0%', w2: '0%', v1: 'measuring', v2: 'measuring', keys: 'through the relay',
    aria: 'Your computer to the relay measuring, the relay to this device measuring', labels: RELAY_LABELS },
  'just opened: measuring, the track empty');
  // Another tab's answer (another nonce) is not this page's.
  p.ctx.rttOnAck({ s: 7, n: 0, e: 'e1', p: 'other-tab' });
  assert.equal(p.ctx.rtt.comp.length, 0);
  const relay = [40, 50, 30, 60, 45], comp = [120, 130, 110, 140, 125];
  for (let i = 0; i < 5; i++) await p.round(relay[i], comp[i]);
  // r 45, c 125: section 1 is c - r, 80 ms (32% of 250), section 2 is r (18%).
  assert.deepEqual(p.shown(), { top: '125 ms', w1: '32%', w2: '18%', v1: '80 ms', v2: '45 ms', keys: 'through the relay',
    aria: 'Your computer to the relay 80 ms, the relay to this device 45 ms, 125 ms in all', labels: RELAY_LABELS });
  assert.ok(/<b>125 ms<\/b>/.test(p.dom.get('host-rtt-top').innerHTML), 'the top value in bold');
  const bar = p.dom.get('host-rtt-bar');
  assert.equal(bar.getAttribute('role'), 'img', 'the bar is an image to a screen reader');
  assert.ok(/class="s1"/.test(p.rows.innerHTML) && /class="s2"/.test(p.rows.innerHTML), 'two sections, in order');
  assert.ok(p.rows.innerHTML.indexOf('id="host-rtt-s1"') < p.rows.innerHTML.indexOf('id="host-rtt-s2"'), 'the computer\'s first');
  assert.ok(/<i class="sq s1"><\/i>Your computer to the relay/.test(p.rows.innerHTML), 'row 1 has section 1\'s square');
  assert.ok(/<i class="sq s2"><\/i>The relay to this device/.test(p.rows.innerHTML), 'row 2 has section 2\'s square');
  assert.ok(!/Relay to your computer/.test(p.rows.innerHTML), 'the hint line is gone');
  await p.round(100, 200); // the last 5 only
  assert.deepEqual([p.shown().top, p.shown().v1, p.shown().v2], ['130 ms', '80 ms', '50 ms']);
  assert.ok(!/#f85149|#d29922|red|amber|style="[^"]*color/i.test(p.rows.innerHTML), 'no colour of its own: the page\'s CSS colours it');
});

test('3. the computer\'s own round trip to the relay (rr on its answer) is kept beside the others; an answer without it keeps c - r', async () => {
  const p = page();
  await p.open();
  // The computer's answer says its own leg: kept as a median list (compRelay).
  const relay = [40, 50, 30, 60, 45], comp = [120, 130, 110, 140, 125], said = [70, 90, 60, 85, 75];
  for (let i = 0; i < 5; i++) {
    const s = p.ctx.ws, nonce = p.lastNonce(), t0 = p.now();
    await p.advance(relay[i]); p.ctx.rttPong(s);
    await p.advance(comp[i] - relay[i]); p.ctx.rttOnAck({ s: 1, n: 0, e: 'e1', p: nonce, rr: said[i] });
    await p.advance(2000 - (p.now() - t0));
  }
  assert.deepEqual([...p.ctx.rtt.compRelay], said, 'each answer\'s rr is kept');
  assert.equal(p.ctx.rttMedian(p.ctx.rtt.compRelay), 75, 'its median');
  assert.equal(leg(p), 75, 'the leg is the measured one, not c - r (80)');
  // Another tab's answer carries another nonce: its rr is not this page's.
  p.ctx.rttOnAck({ s: 7, n: 0, e: 'e1', p: 'other-tab', rr: 999 });
  assert.equal(p.ctx.rtt.compRelay.length, 5, 'another tab\'s rr is not kept');
  // The last 5 only.
  const s = p.ctx.ws, nonce = p.lastNonce();
  await p.advance(40); p.ctx.rttPong(s);
  await p.advance(80); p.ctx.rttOnAck({ s: 1, n: 0, e: 'e1', p: nonce, rr: 500 });
  assert.deepEqual([...p.ctx.rtt.compRelay], [90, 60, 85, 75, 500], 'the last 5 only');

  // An older computer answers with the nonce but no rr: the leg stays
  // unknown, and the page falls back to c - r, as before.
  const q = page();
  await q.open();
  for (let i = 0; i < 5; i++) await q.round(relay[i], comp[i]);
  assert.equal(q.ctx.rtt.compRelay.length, 0, 'no rr: nothing kept');
  assert.equal(leg(q), 80, 'c - r: 125 - 45');
  // Nothing that is not a number of ms is kept.
  for (const bad of ['70', -5, NaN, null, Infinity]) {
    const t = page();
    await t.open();
    const n = t.lastNonce();
    await t.advance(30); t.ctx.rttPong(t.ctx.ws);
    await t.advance(60); t.ctx.rttOnAck({ s: 1, n: 0, e: 'e1', p: n, rr: bad });
    assert.equal(t.ctx.rtt.compRelay.length, 0, 'rr ' + String(bad) + ' is not kept');
    assert.equal(leg(t), 60, 'and the fallback is c - r: 90 - 30');
  }
  // Keys going another way: the computer's numbers start again, its leg too.
  p.direct();
  await p.advance(2000);
  assert.equal(p.ctx.rtt.compRelay.length, 0, 'a new path: the leg starts again');
  // Neither known: no leg.
  const u = page();
  await u.open();
  assert.equal(leg(u), null, 'nothing known yet');
});

test('3. the bar\'s section 1 is the computer\'s measured leg when it says it, else c - r; each at its own width, the top c', async () => {
  // One round: the relay answers after relayMs, the computer after compMs,
  // its answer saying rr (or not, rr undefined).
  const said = async (p, relayMs, compMs, rr) => {
    const s = p.ctx.ws, nonce = p.lastNonce(), t0 = p.now();
    await p.advance(relayMs); p.ctx.rttPong(s);
    await p.advance(compMs - relayMs); p.ctx.rttOnAck(rr === undefined ? { s: 1, n: 0, e: 'e1', p: nonce } : { s: 1, n: 0, e: 'e1', p: nonce, rr });
    await p.advance(2000 - (p.now() - t0));
  };
  // Measured: rr 100, r 60, c 120. Section 1 is 100 (not c - r, 60), at
  // its own width: the two run past c (160 > 120), not fitted to it.
  const p = page();
  await p.open();
  for (let i = 0; i < 5; i++) await said(p, 60, 120, 100);
  assert.deepEqual(p.shown(), { top: '120 ms', w1: '40%', w2: '24%', v1: '100 ms', v2: '60 ms', keys: 'through the relay',
    aria: 'Your computer to the relay 100 ms, the relay to this device 60 ms, 120 ms in all', labels: RELAY_LABELS });
  // The relay stops answering the page: its row says so, the top too; the
  // computer's own measure is not the relay's silence, and stays (the
  // computer still answers).
  for (let i = 0; i < 4; i++) {
    const n = p.lastNonce();
    await p.advance(120); p.ctx.rttOnAck({ s: 1, n: 0, e: 'e1', p: n, rr: 100 });
    await p.advance(1880);
  }
  const s = p.shown();
  assert.equal(s.v2, 'no answer');
  assert.equal(s.top, 'no answer');
  assert.equal(s.v1, '100 ms', 'the measured leg is not the relay\'s silence');
  assert.equal(s.w1, '40%');
  assert.equal(s.w2, '0%');
  // An older computer that does not say rr: c - r, as before (60).
  const q = page();
  await q.open();
  for (let i = 0; i < 5; i++) await said(q, 60, 120);
  assert.deepEqual([q.shown().v1, q.shown().w1, q.shown().w2, q.shown().top], ['60 ms', '24%', '24%', '120 ms']);
});

test('3. each section at its own width on the scale, not fitted to c: together they may run past it', async () => {
  const p = page();
  await p.open();
  // c - r is the leg here, so force the case: a relay leg that, with r,
  // runs past c (rttRelayLeg is the leg as the page knows it).
  p.ctx.rttRelayLeg = () => 100;
  for (let i = 0; i < 5; i++) await p.round(60, 120);
  const s = p.shown();
  assert.equal(s.top, '120 ms', 'the top value stays c');
  assert.equal(s.v1, '100 ms');
  assert.equal(s.w1, '40%', 'section 1 at its own width: 100 of 250');
  assert.equal(s.w2, '24%', 'section 2 at its own width: 60 of 250, not squeezed to fit c');
});

test('3. the scale: 250 ms, stepping up to 500 then 1000 while open, never back; over 1000, full', async () => {
  const p = page();
  await p.open();
  for (let i = 0; i < 5; i++) await p.round(50, 200);
  assert.deepEqual([p.shown().w1, p.shown().w2], ['60%', '20%'], '200 ms on 250');
  for (let i = 0; i < 5; i++) await p.round(100, 400);
  assert.deepEqual([p.shown().w1, p.shown().w2], ['60%', '20%'], '400 ms: the scale steps to 500');
  for (let i = 0; i < 5; i++) await p.round(20, 60);
  assert.deepEqual([p.shown().w1, p.shown().w2], ['8%', '4%'], 'back to 60 ms: still on 500, never shrinking while open');
  for (let i = 0; i < 5; i++) await p.round(200, 800);
  assert.deepEqual([p.shown().w1, p.shown().w2], ['60%', '20%'], '800 ms: on 1000');
  for (let i = 0; i < 5; i++) await p.round(500, 1500);
  assert.deepEqual([p.shown().w1, p.shown().w2], ['100%', '0%'], 'over 1000: full width');
  assert.equal(p.ctx.rtt.scale, 1000, 'no step past 1000');
  // Small numbers again: still 1000 while open; once the menu closes, the
  // scale starts again from 250 (and steps only as far as they need).
  p.ctx.rtt.relay = [20, 20, 20, 20, 20]; p.ctx.rtt.comp = [60, 60, 60, 60, 60];
  p.ctx.renderRtt();
  assert.equal(p.ctx.rtt.scale, 1000, 'never shrinks while open');
  assert.deepEqual([p.shown().w1, p.shown().w2], ['4%', '2%']);
  p.host.open = false; p.ctx.rttSync();
  assert.equal(p.ctx.rtt.scale, 250, 'a closed menu starts its scale again');
  assert.equal(p.ctx.rtt.relay.length, 5, 'and keeps its last reading');
  assert.deepEqual([p.shown().w1, p.shown().w2], ['16%', '8%'], 'drawn on 250 again');
});

test('3. the same medians never touch the page; a changed one changes only its own parts', async () => {
  const p = page();
  await p.open();
  for (let i = 0; i < 5; i++) await p.round(40, 120);
  p.dom.writes.length = 0;
  for (let i = 0; i < 5; i++) await p.round(40, 120);
  p.ctx.renderRtt();
  assert.deepEqual(p.dom.writes, [], 'the same numbers: not one write');
  // A new median: only what differs, in place (the widths transition).
  await p.round(40, 140); await p.round(40, 140); await p.round(40, 140);
  assert.ok(!p.dom.writes.includes('host-rtt html'), 'not drawn whole again: ' + p.dom.writes.join(', '));
  assert.ok(p.dom.writes.includes('host-rtt-s1 width'), 'section 1\'s width changes in place');
  assert.ok(!p.dom.writes.includes('host-rtt-s2 width') && !p.dom.writes.includes('host-rtt-v2 text'), 'r did not change: its parts untouched');
  assert.equal(p.shown().top, '140 ms');
  assert.equal(p.shown().w1, '40%');
});

test('3. one side known: only its section, in its own place; no answer after 5 s, grey', async () => {
  // The relay answered, the computer not yet: section 2 alone, second, with
  // section 1 empty before it.
  const p = page();
  await p.open();
  await p.advance(40); p.ctx.rttPong(p.ctx.ws);
  assert.deepEqual(p.shown(), { top: 'measuring', w1: '0%', w2: '16%', v1: 'measuring', v2: '40 ms', keys: 'through the relay',
    aria: 'Your computer to the relay measuring, the relay to this device 40 ms', labels: RELAY_LABELS });
  // The computer never answers: "no answer" in its row and at the top.
  await p.advance(6000);
  const s = p.shown();
  assert.equal(s.top, 'no answer');
  assert.equal(s.v1, 'no answer');
  assert.equal(s.w1, '0%');
  assert.ok(!/#f85149|#d29922|red|amber|style="[^"]*color/i.test(p.rows.innerHTML), 'grey');
});

test('3. reconnecting: the top says so, the track empty, no rows, the readings cleared', async () => {
  const p = page();
  await p.open();
  for (let i = 0; i < 5; i++) await p.round(40, 120);
  p.ctx.ws.readyState = 3; p.ctx.ws = null; p.ctx.authed = false;
  p.ctx.rttSync();
  const s = p.shown();
  assert.equal(s.top, 'reconnecting');
  assert.deepEqual(s.labels, ['Connection'], 'no rows');
  assert.equal(s.w1, undefined, 'the track empty');
  assert.equal(p.ctx.rtt.relay.length + p.ctx.rtt.comp.length, 0, 'the readings cleared');
});

test('3. keys going direct, or through a helper server: one section, the computer to this device', async () => {
  for (const [relayed, words] of [[false, 'direct'], [true, 'through a helper server']]) {
    const p = page();
    await p.open();
    let ch = p.direct({ relayed });
    // From the next tick the computer is asked on the direct channel.
    p.ctx.rttPong(p.ctx.ws);
    await p.advance(2000);
    const asksBefore = p.asks().length;
    for (let i = 0; i < 5; i++) {
      p.ctx.termInAt = p.now(); // the direct channel carrying
      ch = p.ctx.rtcTerm;
      const o = ch.sent[ch.sent.length - 1];
      assert.ok(o && typeof o.p === 'string' && Object.keys(o).length === 1, 'a {"p"} on the direct channel: ' + JSON.stringify(o));
      const s = p.ctx.ws;
      await p.advance(20); p.ctx.rttPong(s);
      await p.advance(40); p.ctx.rttOnDirect(o.p, ch);
      await p.advance(1940);
    }
    assert.equal(p.asks().length, asksBefore, 'no request on the relay while keys go direct');
    assert.deepEqual(p.shown(), { top: '60 ms', w1: '24%', w2: undefined, v1: '60 ms', v2: undefined, keys: words,
      aria: 'Your computer to this device 60 ms', labels: DIRECT_LABELS }, words + ': one section, c on 250');
    assert.ok(!/class="s2"/.test(p.rows.innerHTML), words + ': no relay part');
  }
});

test('4. an older computer: an ack without p, or no rtt in its offer, says "update reminal there to see this"', async () => {
  const p = page();
  await p.open();
  await p.advance(30);
  p.ctx.rttPong(p.ctx.ws);
  p.ctx.rttOnAck({ s: 1, n: 0, e: 'e1' }); // the request answered, as a computer from before p answers it
  // The relay's section alone; row 1 says to update; no top value (r alone
  // is not the whole trip).
  assert.deepEqual(p.shown(), { top: '', w1: '0%', w2: '12%', v1: 'update reminal there to see this', v2: '30 ms', keys: 'through the relay',
    aria: 'Your computer to the relay update reminal there to see this, the relay to this device 30 ms', labels: RELAY_LABELS });
  assert.ok(/class="v long" id="host-rtt-v1"/.test(p.rows.innerHTML), 'the long value may wrap');
  await p.advance(10000);
  assert.equal(p.shown().v1, 'update reminal there to see this', 'not "no answer"');
  assert.equal(p.shown().top, '', 'still no top value');
  // Keys going direct to a computer whose offer says nothing of rtt: nothing
  // is sent on its channel, and it is older too.
  const q = page();
  const ch = q.direct({ rttFlag: false });
  await q.open();
  assert.deepEqual(ch.sent, [], 'nothing on the direct channel of a computer that cannot answer');
  assert.deepEqual([q.shown().top, q.shown().v1, q.shown().labels], ['', 'update reminal there to see this', DIRECT_LABELS]);
  // A computer that answers with p is not taken as older for an ack without
  // p that crossed it (a batched ack of typing).
  const r = page();
  await r.open();
  await r.round(40, 120);
  r.ctx.rttOnAck({ s: 1, n: 3, e: 'e1' });
  assert.equal(r.shown().top, '120 ms');
});

test('5. no ping while the page\'s own probe (or a key\'s silence) is out', async () => {
  const p = page();
  p.ctx.probe = { sock: p.ctx.ws, at: p.now() };
  await p.open();
  await p.advance(6000);
  assert.equal(p.pings(), 0, 'no ping while the probe is out');
  assert.ok(p.asks().length >= 2, 'the computer is still asked');
  p.ctx.probe = null;
  p.ctx.silence = { sock: p.ctx.ws, since: p.now() };
  await p.advance(4000);
  assert.equal(p.pings(), 0, 'no ping while a key\'s silence pings');
  p.ctx.silence = null;
  await p.advance(2000);
  assert.equal(p.pings(), 1, 'pings again once both are over');
});

test('6. no reply for 5 s: "no answer", in grey', async () => {
  const p = page();
  await p.open();
  await p.advance(4900);
  const vals = () => { const s = p.shown(); return [s.top, s.v1, s.v2]; };
  assert.deepEqual(vals(), ['measuring', 'measuring', 'measuring']);
  await p.advance(1100); // to the tick at 6 s
  assert.deepEqual(vals(), ['no answer', 'no answer', 'no answer']);
  assert.deepEqual([p.shown().w1, p.shown().w2], ['0%', '0%'], 'the track empty');
  assert.ok(!/#f85149|#d29922|red|amber|style="[^"]*color/i.test(p.rows.innerHTML), 'no colour of its own');
  // An answer brings the number back.
  await p.round(40, 120);
  assert.deepEqual(vals(), ['120 ms', '80 ms', '40 ms']);
});

test('7. the readout shares the socket with the probe, a key\'s silence and the keepalive: no sample from a pong that may be theirs, and the probe always gets its answer', async () => {
  const p = page({ beat: true });
  const c = p.ctx;
  // A message in, as the page takes it: noteInbound (wireSocket's onmessage),
  // then handleMessage, whose first line hands a pong to rttPong.
  const pong = (s = c.ws) => { c.noteInbound(s); c.rttPong(s); };

  // A. The readout's ping out, then the probe's: the first pong answers
  // the probe, and is no sample (it may be either's); nor the second.
  await p.open();
  assert.equal(p.pings(), 1, 'the readout pings');
  c.probeSocket('back');
  assert.equal(p.pings(), 2, 'the probe pings with the readout\'s out');
  assert.ok(c.probe, 'the probe waits for its answer');
  await p.advance(30); pong();
  assert.equal(c.probe, null, 'the first pong answers the probe');
  assert.equal(c.rtt.relay.length, 0, 'no sample from a pong that may be the probe\'s');
  await p.advance(10); pong();
  assert.equal(c.rtt.relay.length, 0, 'nor from the second');
  assert.equal(c.rtt.relayOut, null, 'every pong in: the readout\'s ping is over');
  // The next round (2 s after the first), nothing else out: a sample again
  // (the control).
  await p.advance(1960);
  assert.equal(p.pings(), 3, 'the readout pings again');
  assert.ok(c.rtt.relayOut && c.rtt.relayOut.seq === c.ws.__pingN, 'nothing else went with it');
  await p.advance(25); pong();
  assert.deepEqual([...c.rtt.relay], [25], 'a clean round is a sample');
  await p.advance(10000);
  assert.deepEqual(c.deaths, [], 'the probe was answered: the socket is not given up');

  // B. The probe's ping out first: the readout sends no ping, and takes no
  // sample from its pong; the probe gets it.
  const q = page({ beat: true });
  const d = q.ctx;
  d.probeSocket('back');
  assert.equal(q.pings(), 1, 'the probe pings');
  await q.open();
  assert.equal(q.pings(), 1, 'no readout ping while the probe\'s is out');
  assert.equal(q.asks().length, 1, 'the computer is still asked');
  await q.advance(40); d.noteInbound(d.ws); d.rttPong(d.ws);
  assert.equal(d.probe, null, 'the probe has its answer');
  assert.equal(d.rtt.relay.length, 0, 'the probe\'s pong is no sample');
  await q.advance(10000);
  assert.deepEqual(d.deaths, [], 'not given up');

  // C. The keepalive (or a key's silence) pinging while the readout's is out:
  // the same, no sample.
  const r = page({ beat: true });
  await r.open();
  r.ctx.relayPing(r.ctx.ws);
  await r.advance(30); r.ctx.rttPong(r.ctx.ws);
  await r.advance(5); r.ctx.rttPong(r.ctx.ws);
  assert.equal(r.ctx.rtt.relay.length, 0, 'no sample with the keepalive\'s ping out too');

  // D. A relay that stopped answering: the readout's ping out does not hold
  // the probe back, and the socket is given up at the probe's deadline.
  const s = page({ beat: true });
  await s.open();
  s.ctx.probeSocket('back');
  assert.equal(s.pings(), 2, 'the probe pings, the readout\'s ping unanswered');
  await s.advance(s.ctx.probeDeadline(true) + 100);
  assert.deepEqual(s.ctx.deaths, ['back'], 'the silent socket is given up');
  assert.equal(s.ctx.rtt.relay.length, 0);
});

test('8. a round trip\'s answer is an ack of what it covers, but times nothing: termAckCheck judges as with the menu closed', async () => {
  const run = (quickEvery) => {
    let clock = 5_000_000;
    const st = { stream: 1, acks: true, lastAckAt: clock - 1, termSent: [{ n: 5, at: clock, acked: false }] };
    const st2 = { stream: 2, acks: true, lastAckAt: clock, termSent: [] };
    const ctx = {
      Date: { now: () => clock }, Number, Math, Set,
      termProcTag: () => {}, termEpochOK: () => true, termCaps: {}, termCapsForget: () => {}, termProcGone: () => {},
      sealState: st, sessionId: 'S1', termLastAckAt: 0, liveOrphans: [],
      termCountsFor: (s) => (s === 1 ? [st] : s === 2 ? [st2] : []),
      termLinkRelease: () => {}, termSendWanted: () => {}, typedLedgerChanged: () => {}, flushHeldInput: () => {},
      termCapUndelivered: () => {}, termMergedPieces: () => new Set(),
    };
    let glue = 'var ' + line(/\n\s*const (TERM_ACK_STALE_MS[^\n]*;)/, 'TERM_ACK_STALE_MS') + '\n';
    glue += 'var ' + line(/\n\s*const (TERM_LINK_WAIT_MS[^\n]*;)/, 'TERM_UNACKED_MAX') + '\n';
    for (const n of ['termAckQuick', 'onTermAck', 'termAckCheck']) glue += need(n) + '\n';
    vm.createContext(ctx);
    vm.runInContext(glue, ctx);
    const relayAck = (o) => ctx.onTermAck(o.s, o.n, o.e, o.w, o.f, ctx.termAckQuick(o));
    return {
      st, ctx, relayAck,
      // The menu open for ms: an answer of stream 1 every 2 s, typed up to 4.
      async wait(ms) { for (let t = 0; t < ms; t += 2000) { clock += 2000; if (quickEvery) relayAck({ s: 1, n: 4, e: 'e1', p: 'n' + t }); } },
    };
  };
  // The program reading nothing (a piece of stream 1 not typed), no other
  // count acked: never "may not have been delivered", menu open or closed.
  for (const open of [false, true]) {
    const k = run(open);
    await k.wait(40000);
    k.ctx.termAckCheck(k.st);
    assert.equal(!!k.st.acksDead, false, (open ? 'menu open' : 'menu closed') + ': a count waiting on its program is not given up');
  }
  // Another count acked while this one is stuck past TERM_ACK_STALE_MS:
  // given up, menu open or closed (its answers must not keep it alive).
  for (const open of [false, true]) {
    const k = run(open);
    await k.wait(32000);
    k.relayAck({ s: 2, n: 1, e: 'e1' });
    k.ctx.termAckCheck(k.st);
    assert.equal(!!k.st.acksDead, true, (open ? 'menu open' : 'menu closed') + ': a stuck count is given up');
  }
  // An answer that covers the piece is an ack of it.
  const k = run(true);
  await k.wait(4000);
  k.relayAck({ s: 1, n: 5, e: 'e1', p: 'nX' });
  assert.equal(k.st.termSent[0].acked, true, 'an answer covering a piece acks it');
  assert.equal(k.st.lastAckAt, k.ctx.Date.now(), 'and is this count\'s last ack');
});

test('the page wires it: every place that changes what rttSync looks at calls it, and the answers reach it', () => {
  // Every ping on the page's socket goes through relayPing (pongs carry no
  // id: the readout must know what else is out); only a warm socket's is
  // its own.
  const pings = app.split("JSON.stringify({ type: 'ping' })").length - 1;
  assert.equal(pings, 2, 'a ping is sent in relayPing and for warm sockets only');
  assert.ok(/JSON\.stringify\(\{ type: 'ping' \}\)/.test(need('relayPing')), 'relayPing sends it');
  for (const n of ['silenceStep', 'probeSocket', 'viewerTick', 'rttTick']) assert.ok(/relayPing\(/.test(need(n)), n + ' pings through relayPing');
  assert.ok(/termAckQuick\(o\)/.test(need('onTermAckRelay')), 'an ack on the relay says whether it answers a round trip');
  const has = (re, what) => assert.ok(re.test(app), what);
  const body = (name) => need(name);
  has(/getElementById\('host'\)\.addEventListener\('toggle', \(e\) => \{[\s\S]*?rttSync\(\)[\s\S]*?\n    \}\);/, 'the Host menu toggle calls rttSync');
  assert.ok(/rttSync\(\)/.test(body('hostWatch')), 'visibilitychange, blur and focus (hostWatch) call rttSync');
  assert.ok(/rttSync\(\)/.test(body('userDisconnect')), 'userDisconnect calls rttSync');
  assert.ok(/rttSync\(\)/.test(body('connectToSession')), 'connectToSession calls rttSync');
  assert.ok(/onclose = \(e\) => \{[\s\S]*?rttSync\(\)/.test(body('wireSocket')), 'the socket\'s close calls rttSync');
  // handleMessage's start (its whole body has regular expressions the lift does not read).
  const hm = app.indexOf('async function handleMessage(msg) {');
  assert.ok(hm >= 0 && /'pong'[\s\S]{0,80}rttPong\(/.test(app.slice(hm, hm + 400)), 'a pong reaches rttPong');
  assert.ok(/rttOnAck\(o\)/.test(body('onTermAckRelay')), 'an ack on the relay reaches rttOnAck');
  has(/o\.pong[\s\S]{0,80}rttOnDirect\(/, 'a pong on the direct channel reaches rttOnDirect');
  has(/__rtt = !!payload\.rtt/, 'the direct channel knows whether its computer answers {"p"}');
  // Inside the Host menu, after the stats, before its actions.
  const rh = body('renderHost');
  const at = rh.indexOf('rttRowsHTML()'), foot = rh.indexOf("'<div class=\"host-foot\">'"), act = rh.indexOf('host-new');
  assert.ok(at > foot && at < act, 'the readout sits after the stats and before the actions');
});

test('the readout\'s rows: the stats\' size, numbers right-aligned in tabular figures, grey, one line each', () => {
  const html = readFileSync(new URL('../internal/client/web/index.html', import.meta.url), 'utf8');
  const rule = (sel) => { const m = html.match(new RegExp('\\n\\s*' + sel.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + ' \\{([^}]*)\\}')); assert.ok(m, sel + ' is styled'); return m[1]; };
  const r = rule('.host-rtt-r');
  assert.ok(/font-size: 11px/.test(r), 'the stats\' size: ' + r);
  assert.ok(/color: #8b949e/.test(r), 'grey');
  assert.ok(/white-space: nowrap/.test(r), 'one line each');
  const v = rule('.host-rtt-r .v');
  assert.ok(/font-variant-numeric: tabular-nums/.test(v) && /text-align: right/.test(v), 'numbers right-aligned in tabular figures: ' + v);
  // The bar: the meter's (3px, its .4s width transition), in sections side
  // by side, green then grey, a 2px gap of track between; 6px squares.
  assert.ok(/display: flex/.test(rule('.host-rtt .host-m .bar')), 'sections side by side');
  assert.ok(/#3fb950/.test(rule('.host-rtt .host-m .bar > .s1, .host-rtt-r .sq.s1')), 'section 1 and its square green');
  assert.ok(/#8b949e/.test(rule('.host-rtt .host-m .bar > .s2, .host-rtt-r .sq.s2')), 'section 2 and its square grey');
  assert.ok(/margin-left: 2px/.test(rule('.host-rtt .host-m .bar > .s2')), 'a 2px gap');
  const sq = rule('.host-rtt-r .sq');
  assert.ok(/width: 6px/.test(sq) && /height: 6px/.test(sq) && /border-radius: 2px/.test(sq), 'a 6px square, radius 2: ' + sq);
  assert.ok(/transition: width \.4s ease/.test(rule('.host-m .bar > span')), 'the meter\'s width transition');
  assert.ok(/height: 3px/.test(rule('.host-m .bar')), 'the meter\'s 3px bar');
});
