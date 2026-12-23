// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The Host menu's "Connection" readout: how long a round trip takes to the
// relay and to the computer, and which way keys go.
//
//   Connection
//   To the relay              42 ms
//   To your computer         118 ms
//   Keys go                  through the relay
//   Relay to your computer: 76 ms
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
//   - the hint line only when keys go through the relay.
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

const PAGE = ['rttFresh', 'rttWanted', 'rttSync', 'rttTick', 'rttAskComputer', 'rttKeysGo', 'rttPong', 'rttOnAck', 'rttOnDirect',
  'rttAdd', 'rttMedian', 'rttRowsHTML', 'renderRtt', 'directCarries'];

function page() {
  let clock = 1_000_000, tid = 0;
  const timers = [];
  const host = { open: false };
  const rows = { innerHTML: '' };
  const doc = { hidden: false, focused: true, hasFocus: () => doc.focused,
    getElementById: (id) => (id === 'host' ? host : id === 'host-rtt' ? rows : null) };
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
  vm.createContext(ctx);
  vm.runInContext(glue, ctx);
  ctx.rtt = ctx.rttFresh('');
  const settle = async () => { for (let i = 0; i < 6; i++) await new Promise((r) => setImmediate(r)); };
  const p = {
    ctx, host, doc, rows, mkSock, settle,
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
    // The readout, as text lines.
    text() { return rows.innerHTML.replace(/<[^>]+>/g, '\n').split('\n').map((x) => x.trim()).filter(Boolean); },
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

test('3. the relay and computer numbers, their medians and the hint, in the exact words', async () => {
  const p = page();
  await p.open();
  assert.deepEqual(p.text(), ['Connection', 'To the relay', 'measuring', 'To your computer', 'measuring', 'Keys go', 'through the relay'],
    'measuring until the first sample');
  // Another tab's answer (another nonce) is not this page's.
  p.ctx.rttOnAck({ s: 7, n: 0, e: 'e1', p: 'other-tab' });
  assert.equal(p.ctx.rtt.comp.length, 0);
  const relay = [40, 50, 30, 60, 45], comp = [120, 130, 110, 140, 125];
  for (let i = 0; i < 5; i++) await p.round(relay[i], comp[i]);
  assert.deepEqual(p.text(), ['Connection', 'To the relay', '45 ms', 'To your computer', '125 ms', 'Keys go', 'through the relay',
    'Relay to your computer: 80 ms']);
  await p.round(100, 200); // the last 5 only
  assert.deepEqual(p.text().slice(0, 5), ['Connection', 'To the relay', '50 ms', 'To your computer', '130 ms']);
  assert.ok(!/#f85149|#d29922|red|amber/i.test(p.rows.innerHTML), 'all grey');
});

test('3. keys going direct: measured on the direct channel, no hint; through a helper server, no hint', async () => {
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
    assert.deepEqual(p.text(), ['Connection', 'To the relay', '20 ms', 'To your computer', '60 ms', 'Keys go', words], words + ': no hint');
  }
});

test('4. an older computer: an ack without p, or no rtt in its offer, says "update reminal there to see this"', async () => {
  const p = page();
  await p.open();
  await p.advance(30);
  p.ctx.rttPong(p.ctx.ws);
  p.ctx.rttOnAck({ s: 1, n: 0, e: 'e1' }); // the request answered, as a computer from before p answers it
  assert.deepEqual(p.text().slice(0, 5), ['Connection', 'To the relay', '30 ms', 'To your computer', 'update reminal there to see this']);
  await p.advance(10000);
  assert.equal(p.text()[4], 'update reminal there to see this', 'not "no answer"');
  // Keys going direct to a computer whose offer says nothing of rtt: nothing
  // is sent on its channel, and it is older too.
  const q = page();
  const ch = q.direct({ rttFlag: false });
  await q.open();
  assert.deepEqual(ch.sent, [], 'nothing on the direct channel of a computer that cannot answer');
  assert.equal(q.text()[4], 'update reminal there to see this');
  // A computer that answers with p is not taken as older for an ack without
  // p that crossed it (a batched ack of typing).
  const r = page();
  await r.open();
  await r.round(40, 120);
  r.ctx.rttOnAck({ s: 1, n: 3, e: 'e1' });
  assert.equal(r.text()[4], '120 ms');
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
  assert.deepEqual(p.text().slice(0, 5), ['Connection', 'To the relay', 'measuring', 'To your computer', 'measuring']);
  await p.advance(1100); // to the tick at 6 s
  assert.deepEqual(p.text().slice(0, 5), ['Connection', 'To the relay', 'no answer', 'To your computer', 'no answer']);
  assert.ok(!/#f85149|#d29922|red|amber|style=/i.test(p.rows.innerHTML), 'no colour of its own');
  // An answer brings the number back.
  await p.round(40, 120);
  assert.deepEqual(p.text().slice(0, 5), ['Connection', 'To the relay', '40 ms', 'To your computer', '120 ms']);
});

test('the page wires it: every place that changes what rttSync looks at calls it, and the answers reach it', () => {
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
});
