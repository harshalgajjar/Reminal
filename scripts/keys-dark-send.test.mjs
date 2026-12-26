// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A machine whose link goes dark for longer than INPUT_HOLD_MS (75 s, then
// back as the same process, the same session key): every key typed reaches
// its program once, in order, whatever the person does with the chip.
//
// Found in a live test (a real browser, a machine's link blackholed 75 s, no
// direct channel): the page's socket stayed open, the keys went on it
// numbered and unacked, and at 512 unacked the count was taken as dead
// (termAckCheck's cap): its pieces left the count for the chip, so the
// machine's gap could never be filled again. Send, pressed while still dark,
// typed them as one new piece into the dark socket; agent_online then judged
// that socket's pieces by what came back after them (the count was no longer
// acked), so they counted as arrived; an empty group was left "undelivered",
// and every key typed after agent_online queued behind it. Typed 666, the
// program got 138.
//
// The page's own functions run here (lifted from app.js), on a stand-in
// socket and a stand-in machine that applies termOrder's rules
// (termchannel.go): a piece at or under its count's last is dropped, one
// past a gap is held (the page is asked for the missing one) and released
// over the gap after termHoldMax.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const app = readFileSync(new URL('../internal/client/web/app.js', import.meta.url), 'utf8');
const plain = (x) => JSON.parse(JSON.stringify(x));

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
const line = (name) => { const m = app.match(new RegExp('\\n\\s*(const ' + name + ' = [^\\n]*;)')); assert.ok(m, name + ' is in app.js'); return m[1]; };
const num = (name) => { const m = app.match(new RegExp('\\b' + name + ' = (\\d+)')); assert.ok(m, name + ' is in app.js'); return Number(m[1]); };
const onlineSrc = (() => {
  const from = '// next handshake, and an ask still open is sent again after it.';
  const a = app.indexOf(from);
  assert.ok(a > 0, 'agent_online puts the key aside');
  const b = app.indexOf('// Only when the kex_init auth_ok already sent cannot serve.', a);
  assert.ok(b > a, 'then handshakes again');
  return app.slice(a + from.length, b);
})();

const FUNCS = ['u8ToBase64', 'base64ToU8', 'send', 'deliverInput', 'holdInput', 'dropHeldInput', 'keepHeldFor', 'flushHeldInput', 'reholdRetry',
  'undeliveredWaitsHere', 'queueBehindUndelivered', 'sendWakeGated', 'discardHeld', 'heldCount',
  'termNumber', 'termRemember', 'termRekey', 'termResend', 'liveLost', 'liveSameProcess', 'liveOrphansFlush', 'undeliveredHere', 'typedLedger',
  'typedLedgerTake', 'typedLedgerChanged', 'undeliveredChars', 'termCapsSeen', 'termCapsForget', 'termRetag', 'termEpochOK', 'termSameProcess',
  'termAskAcks', 'termKeepPeer', 'termCountsFor', 'onTermAck', 'termSendWanted', 'termOnHandshake', 'termLinkWatch', 'termLinkSend', 'termLinkOk',
  'termLinkFail', 'termLinkRelease', 'termContinue', 'termResendOld', 'termLinkHold', 'termLinkFlush', 'termProcGone', 'termProcWaiting',
  'termProcWaitStart', 'termProcTag', 'termProcWaitEnd', 'termAckCheck', 'termMergedPieces', 'termMergedDrop', 'termCapUndelivered'];
const CONSTS = ['TERM_RESEND_MS', 'TERM_RESEND_MAX', 'LIVE_RESEND_MARGIN_MS', 'TERM_LINK_WAIT_MS', 'TERM_LINK_CAP_MS', 'TERM_LINK_DRAIN_MS',
  'TERM_UNACKED_MAX', 'TERM_PROC_WAIT_MS', 'TERM_ACK_STALE_MS', 'TERM_UNDELIVERED_GROUPS', 'INPUT_HOLD_MS', 'INPUT_HOLD_BYTES', 'REHOLD_TRIES',
  'KEY_SETTLE_CAP_MS'];
const TERM_HOLD_MAX = 30000; // termchannel.go's termHoldMax

// A stand-in machine process with termOrder's rules (termchannel.go place,
// keep, nextHeld, releaseHeld): its tag, its session key (kid), its counts
// (stream -> last typed), the pieces it holds past a gap, and what its
// program was given.
class Machine {
  constructor(at) {
    this.at = at; // (fn, ms): a timer on the page's clock
    this.epoch = 'e1'; this.from = []; this.last = new Map(); this.root = new Map(); this.held = new Map();
    this.holdGen = new Map(); this.program = ''; this.nextStream = 0; this.kid = ''; this.log = [];
  }
  count(s) { return this.root.get(s) || s; }
  // One piece on stream s: what place() says, and the ack it sends back
  // ({n, w}: how far the count is typed, and the piece wanted after a gap).
  take(s, n, text) {
    if (!n) { this.program += text; return null; }
    const c = this.count(s), known = this.last.has(c), last = this.last.get(c) || 0;
    if (n <= last) return { n: last };
    if (known && n > last + 1) {
      let h = this.held.get(c);
      if (!h) { h = new Map(); this.held.set(c, h); }
      const first = h.size === 0;
      h.set(n, text);
      if (first) {
        const gen = (this.holdGen.get(c) || 0) + 1;
        this.holdGen.set(c, gen);
        this.at(() => this.release(c, gen), TERM_HOLD_MAX);
      }
      return { n: last, w: last + 1 };
    }
    this.last.set(c, n);
    this.program += text;
    this.typeHeldNext(c);
    return { n: this.last.get(c) };
  }
  typeHeldNext(c) {
    const h = this.held.get(c);
    while (h && h.has(this.last.get(c) + 1)) {
      const n = this.last.get(c) + 1;
      this.program += h.get(n); h.delete(n); this.last.set(c, n);
    }
    if (h && !h.size) this.held.delete(c);
  }
  release(c, gen) {
    if (this.holdGen.get(c) !== gen) return;
    const h = this.held.get(c);
    if (!h || !h.size) return;
    this.held.delete(c);
    const ns = [...h.keys()].filter((n) => n > (this.last.get(c) || 0)).sort((a, b) => a - b);
    if (ns.length) this.log.push('typed ' + ns.length + ' piece(s) past a gap that did not fill (from ' + ns[0] + ')');
    for (const n of ns) this.program += h.get(n);
    if (ns.length) this.last.set(c, ns[ns.length - 1]);
  }
  ack(s) { return this.last.get(this.count(s)) || 0; }
}

function page(sid = 'AAAA1111') {
  let clock = 1_000_000;
  const timers = [];
  const net = { lose: false };
  const ctx = {
    console, TextEncoder, TextDecoder, Uint8Array, Promise, Math, JSON, btoa, atob, Set, Map, Array, Number, String, Object,
    Date: { now: () => clock },
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f }; timers.push(t); return t; },
    clearTimeout: (t) => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); },
    document: { dispatchEvent() {}, getElementById() { return null; } },
    window: {}, WebSocket: { OPEN: 1 }, Event: class {},
    sessionId: sid, viewerId: 'v1', authed: true, cryptoKey: null, sealState: null, ws: null,
    live: true, agentLive: true, rtcTerm: null, rtcPc: null, termInAt: 0, typeDiag: null,
    heldInput: [], heldBytes: 0, heldSince: 0, heldOverflow: false, heldLateTimer: 0, reholdTries: 0, reholdTimer: 0,
    sendChain: Promise.resolve(), bytesSent: 0, termLive: false, termStream: 0, termN: 0, inputSerial: 0,
    liveOrphans: [], termCaps: { sid: '', link: false, acks: false, epoch: '', from: [] }, termHs: { sid: '', kid: '' }, termLastSt: null, termLastSid: '',
    termProcWait: null, termProc: 1, termLastAckAt: 0, term: { cols: 80, rows: 24, focus() {} },
    kexAttempts: new Set(), ownerAttempts: new Set(), kexExID: '', ownerCheckingSock: null, earlyResume: null,
    sealKept: null, winStreamsNeedRestart: false, keyAskReset() {}, retryWebRTC() {},
    notes: [],
    wakeGate: null, // no session waking here
    updateHeldChip() {}, heldWaitSettle() {}, busyWaitEnd() {}, viewerNote: (s) => ctx.notes.push(s), dbg() {}, noteKeySent() {},
    encrypt: async (_k, d) => 'sealed:' + (typeof d === 'string' ? btoa(d) : ctx.u8ToBase64(d)),
  };
  const m = new Machine((f, ms) => ctx.setTimeout(f, ms));
  for (const c of CONSTS) ctx[c] = num(c);
  let glue = 'function inputLive() { return !!(live && agentLive && authed && cryptoKey && ws && ws.readyState === 1); }\n';
  for (const n of ['termCapable', 'termAcking', 'termRunResendable', 'heldChars']) glue += line(n).replace(/^const /, 'var ') + '\n';
  for (const n of FUNCS) glue += need(n) + '\n';
  for (const n of ['sealKeepStart', 'sealKeptDrop', 'sealDrop', 'sealSettle', 'sealKeptResend']) glue += need(n) + '\n';
  glue += 'function agentOnline(msg) {\n' + onlineSrc + '\n}\n';
  // sendInput's own part for a key (past its IME filters): numbered as
  // typed, held while not live or behind what is held, else delivered.
  glue += 'function sendInput(data) { const n = ++inputSerial; if (!inputLive() || heldInput.length) { holdInput(data, n); flushHeldInput(); return; } return deliverInput(data, n); }\n';
  // The page's 3 s look at the acks (setInterval(termAckCheck)).
  glue += 'function ackTick() { try { termAckCheck(sealState); } catch (_) {} setTimeout(ackTick, 3000); }\nsetTimeout(ackTick, 3000);\n';
  glue += 'var mbbPrev = null;\n';
  for (const n of ['mbbKeysGo', 'mbbTypeKey', 'mbbLinkAnswered']) glue += fnSrc(app, n) + '\n';
  vm.runInNewContext(glue, ctx);

  const text = (data) => { try { return new TextDecoder().decode(ctx.base64ToU8(data.slice(7))); } catch (_) { return '?'; } };
  // A piece reaching the machine: typed or not by its rules, and its ack
  // back on the relay to the page (lost too while dark).
  const deliver = (stream, f) => {
    const a = m.take(stream, f.seq || 0, text(f.data));
    if (a && !p.noAcks) p.later(() => { if (!net.lose) ctx.onTermAck(stream, a.n, m.epoch, a.w || 0, m.from.slice()); });
  };
  const sock = () => {
    const s = {
      readyState: 1,
      send: (raw) => {
        const f = JSON.parse(raw);
        if (net.lose || s.dead) return;
        const st = ctx.sealState;
        if (f.type === 'data') deliver(st.stream, f);
        if (f.type === 'term_ack' && !p.noAcks) p.later(() => { if (ctx.sealState === st && !net.lose) ctx.onTermAck(st.stream, m.ack(st.stream), m.epoch, 0, m.from.slice()); });
        if (f.type === 'term_link') p.later(() => {
          if (ctx.sealState !== st || !st.linkPending || net.lose) return;
          m.root.set(st.stream, m.count(st.linkPending.prev.stream));
          ctx.termLinkOk(st);
        });
      },
      sendAs: (raw, st) => {
        const f = JSON.parse(raw);
        if (net.lose || s.dead) return;
        if (f.type === 'data' && st.kid === m.kid) deliver(st.stream, f);
      },
    };
    return s;
  };
  const p = {
    ctx, m, net, pend: [], typed: '', k: 0,
    later(f) { p.pend.push(f); },
    async settle() {
      for (let i = 0; i < 8; i++) {
        await ctx.sendChain; await new Promise((r) => setImmediate(r));
        const fs = p.pend.splice(0); for (const f of fs) f();
      }
    },
    async advance(ms) {
      const end = clock + ms;
      for (;;) {
        timers.sort((a, b) => a.at - b.at);
        const t = timers[0];
        if (!t || t.at > end) break;
        timers.shift(); clock = Math.max(clock, t.at); t.f();
        await p.settle();
      }
      clock = end;
      await p.settle();
    },
    async handshake({ sameKey = false } = {}) {
      const stream = ++m.nextStream;
      if (!sameKey || !m.kid) m.kid = 'k' + stream;
      ctx.ws = sock();
      ctx.authed = true; ctx.agentLive = true;
      // Installed as completeKex does (sealSettle): a socket of its own here,
      // so a state kept over agent_online is never this one's.
      ctx.sealSettle({ stream, numbers: true, inAt: 0, inLast: 0, agentAt: 0, kid: m.kid }, 'K' + stream);
      await p.settle();
      return stream;
    },
    offer() { ctx.termCapsSeen({ termLink: true, termAck: true, termEpoch: m.epoch, termFrom: m.from.slice() }); },
    inbound() { if (ctx.sealState) ctx.sealState.inAt = clock; },
    // n keys, one every gap ms (a person typing), each a letter of its own
    // place in the run, so the program's text shows order and doubles.
    async typeFor(n, gap = 130, onKey) {
      for (let i = 0; i < n; i++) {
        const c = String.fromCharCode(97 + (p.k++ % 26));
        p.typed += c;
        ctx.sendInput(c);
        await p.settle();
        if (onKey) await onKey();
        await p.advance(gap);
      }
    },
    // The machine's link is back (agent_online on the page's socket), and
    // the page handshakes again with the same process (its key the same).
    // keysWhile: keys typed between agent_online and the handshake (a busy
    // PIN handshake answered again: about 6 s in a live test).
    async online(keysWhile = 0) {
      p.inbound(); // agent_online came on the socket
      ctx.agentOnline({ type: 'agent_online' });
      net.lose = false;
      await p.advance(100);
      if (keysWhile) await p.typeFor(keysWhile);
      await p.handshake({ sameKey: true });
    },
    chars: () => ctx.undeliveredChars(),
    held: () => ctx.heldInput.map((h) => h.data).join(''),
    undelivered: () => plain(ctx.typedLedger().undelivered).map((x) => x.text).join(''),
    async send() { ctx.sendWakeGated(); await p.settle(); },
    async discard() { ctx.discardHeld(); await p.settle(); },
  };
  return p;
}

async function joined() {
  const p = page();
  await p.handshake();
  p.offer();
  await p.settle();
  return p;
}

// The live-test case: the page's socket stays open through the dark (the
// relay keeps it), its keys go on it and are lost, no ack comes; the chip
// is acted on as soon as it shows, while still dark (sendDark), and again
// after agent_online if it shows then.
for (const act of ['send', 'discard']) {
  test(`75 s dark on an open socket, the chip ${act === 'send' ? 'sent' : 'discarded'} while dark, keys typed after agent_online: every key not discarded reaches the program once, in order`, async () => {
    const p = await joined();
    await p.typeFor(20); // before the dark: typed and acked
    assert.equal(p.m.program, p.typed);
    p.net.lose = true;
    let discarded = '', at = 0; // at: how much was typed when Discard was last pressed (it lets go of the whole queue, the keys typed since included)
    const onChip = async () => {
      if (!p.chars()) return;
      if (act === 'send') await p.send();
      else { discarded += p.undelivered() + p.held(); await p.discard(); at = p.typed.length; }
    };
    await p.typeFor(Math.round(91300 / 130), 130, onChip); // dark for 75 s, the machine back on the relay at +91 s
    await p.online();
    await p.typeFor(60, 130, onChip); // after agent_online
    await p.advance(70000);
    await onChip();
    await p.advance(70000);
    if (act === 'send') assert.equal(p.m.program, p.typed, 'every key once, in order (machine log: ' + p.m.log.join('; ') + ')');
    else {
      // Discarded: let go, by the person; every other key once, in order.
      assert.ok(p.typed.startsWith(p.m.program.slice(0, 20)), 'the keys before the dark');
      assert.equal(p.m.program.length + discarded.length, p.typed.length, 'nothing lost but what was discarded (machine log: ' + p.m.log.join('; ') + ')');
      const after = p.typed.slice(at);
      assert.ok(p.m.program.endsWith(after), 'every key typed after the Discard reaches the program, in order');
    }
    assert.equal(p.chars(), 0, 'nothing left in the chip');
    assert.equal(p.held(), '', 'nothing left held');
  });
}

// The same dark, with no chip action at all: nothing typed is lost; what
// waits for the person is in the chip, and keys typed after it wait behind
// it (never typed ahead of it).
test('75 s dark on an open socket, the chip never acted on: every key is typed or in the chip, none twice', async () => {
  const p = await joined();
  await p.typeFor(20);
  p.net.lose = true;
  await p.typeFor(Math.round(91300 / 130));
  await p.online();
  await p.typeFor(60);
  await p.advance(70000);
  assert.equal(p.m.program + p.undelivered() + p.held(), p.typed, 'typed, or waiting in the chip, in order, once');
});

// The page knew: it gave up its socket at +1 s and made another, which
// could not handshake while the machine was dark (Reconnecting, "N
// characters typed, waiting for it to connect").
async function darkNotLive(p, onChip, before = 8, ms = 90300) {
  p.net.lose = true;
  await p.typeFor(before, 130, onChip);
  p.ctx.liveLost(p.ctx.sealState); // socketDead
  p.ctx.ws.dead = true;
  p.ctx.authed = false; p.ctx.agentLive = false;
  p.ctx.ws = { readyState: 1, send() {}, sendAs() {} }; // the new socket: authed, no handshake answered
  p.ctx.sealState = null; p.ctx.cryptoKey = null; p.ctx.authed = true; p.ctx.agentLive = true;
  await p.typeFor(Math.round(ms / 130), 130, onChip);
}

for (const act of ['send', 'discard', 'none']) {
  test(`75 s dark, the page not live (a new socket, no handshake), chip ${act}: nothing lost, none twice, keys after agent_online in order`, async () => {
    const p = await joined();
    await p.typeFor(20);
    let discarded = '', at = 0; // at: how much was typed when Discard was last pressed (it lets go of the whole queue, the keys typed since included)
    const onChip = async () => {
      if (!p.chars()) return;
      if (act === 'send') await p.send();
      else if (act === 'discard') { discarded += p.undelivered(); await p.discard(); at = p.typed.length; }
    };
    await darkNotLive(p, onChip);
    await p.online();
    await p.typeFor(60, 130, onChip);
    await p.advance(70000);
    await onChip();
    await p.advance(70000);
    if (act === 'send') assert.equal(p.m.program, p.typed, 'every key once, in order');
    else if (act === 'none') assert.equal(p.m.program + p.undelivered() + p.held(), p.typed, 'typed, or waiting in the chip, in order, once');
    else {
      assert.equal(p.m.program.length + discarded.length, p.typed.length, 'nothing lost but what was discarded');
      assert.ok(p.m.program.endsWith(p.typed.slice(at)), 'every key typed after the Discard reaches the program, in order');
    }
  });
}

// Send pressed while the page is not live: what it sends is kept until the
// page is live, then typed once, in order, however long that took (the
// person said send: never set aside again as "waited too long").
test('Send while not live: held until live, then typed once, in order, however long it waited', async () => {
  const p = await joined();
  await p.typeFor(5);
  // An earlier group in the chip: keys a restarted machine never acked.
  p.net.lose = true;
  await p.typeFor(3);
  p.m.epoch = 'e2'; p.m.last = new Map(); p.m.root = new Map(); // a new process
  p.ctx.agentOnline({ type: 'agent_online' });
  p.net.lose = false;
  await p.handshake();
  p.offer();
  await p.settle();
  assert.equal(p.chars(), 3, 'its 3 unacked keys are in the chip');
  // Then the page loses its socket and cannot handshake (dark).
  p.ctx.liveLost(p.ctx.sealState);
  p.ctx.ws.dead = true;
  p.ctx.ws = { readyState: 1, send() {}, sendAs() {} };
  p.ctx.sealState = null; p.ctx.cryptoKey = null;
  await p.typeFor(10); // queued behind the chip's
  await p.send(); // pressed while not live
  await p.advance(45000); // longer than INPUT_HOLD_MS
  await p.online();
  await p.advance(1000);
  await p.typeFor(10);
  await p.advance(70000);
  assert.equal(p.m.program, p.typed, 'every key once, in order');
  assert.equal(p.chars(), 0);
  assert.equal(p.held(), '');
});

// A group the page judged with nothing in it (every piece had something come
// back after it) holds nothing for the person: keys typed after it go.
test('a lost socket whose keys all came back, on a machine that does not ack: keys typed after go straight, never behind an empty chip', async () => {
  const p = page();
  await p.handshake();
  p.ctx.termCapsSeen({ termLink: false, termAck: false, termEpoch: '', termFrom: [] }); // an older machine: no acks, no tag
  await p.settle();
  p.net.lose = false;
  await p.typeFor(5);
  p.inbound(); // their echo
  p.ctx.agentOnline({ type: 'agent_online' });
  await p.handshake({ sameKey: true });
  await p.typeFor(5);
  assert.equal(p.chars(), 0, 'nothing in the chip');
  assert.equal(p.m.program, p.typed, 'the keys after went straight');
});

// Controls: short darks the page rode out before.
test('control: a 61 s dark on an open socket (a NAT rebind): every key once, in order, no chip', async () => {
  const p = await joined();
  await p.typeFor(20);
  p.net.lose = true;
  let chip = false;
  await p.typeFor(Math.round(61400 / 130), 130, async () => { if (p.chars()) chip = true; });
  await p.online();
  await p.typeFor(30, 130, async () => { if (p.chars()) chip = true; });
  await p.advance(70000);
  assert.equal(chip, false, 'no chip');
  assert.equal(p.m.program, p.typed);
});

test('control: a reset of the machine\'s socket (back in 1.5 s): every key once, in order, no chip', async () => {
  const p = await joined();
  await p.typeFor(20);
  p.net.lose = true;
  await p.typeFor(12);
  await p.online();
  await p.typeFor(30);
  await p.advance(70000);
  assert.equal(p.chars(), 0);
  assert.equal(p.m.program, p.typed);
});

test('control: the doubled "o" (typed and echoed, its ack not due, then the reset): typed once', async () => {
  const p = await joined();
  await p.typeFor(3);
  // The last key reached the machine, its ack did not come back.
  const c = 'o';
  p.typed += c;
  p.ctx.sendInput(c);
  await p.ctx.sendChain; await new Promise((r) => setImmediate(r));
  p.pend.length = 0; // its ack lost
  await p.settle();
  p.net.lose = true;
  await p.online();
  await p.advance(p.ctx.TERM_PROC_WAIT_MS + 100);
  if (p.chars()) await p.send();
  await p.typeFor(3);
  await p.advance(70000);
  assert.equal(p.m.program, p.typed);
});

// The same key is known on a fresh page's first flap even when nothing was
// typed on its handshake: the key recorded is the last handshake's (termHs),
// not that of the last handshake a key was numbered on (none here). Not
// known, the page waited TERM_PROC_WAIT_MS for a tag that never comes with
// no direct channel, every key held meanwhile, and then took the machine for
// a new process. A dark shorter than INPUT_HOLD_MS, typing only during it.
test('a fresh page, nothing typed before a 20 s dark (not live through it), the same key back: known at once, every key once, in order, no chip', async () => {
  const p = await joined();
  let chip = false;
  const seen = async () => { if (p.chars()) chip = true; };
  await darkNotLive(p, seen, 0, 20000);
  await p.online();
  assert.equal(p.ctx.termProcWaiting(), false, 'the same key: no wait for a tag');
  await p.advance(1000);
  assert.equal(p.m.program, p.typed, 'what was held is typed at once, in order');
  await p.typeFor(30, 130, seen);
  await p.advance(70000);
  await seen();
  assert.equal(chip, false, 'no chip');
  assert.equal(p.m.program, p.typed, 'every key once, in order');
});

// Longer than INPUT_HOLD_MS: what was held while not connected waits for
// the person (the screen may have changed: a password prompt, another
// program), as on a released viewer, the same process back or not. Nothing is lost:
// Send types all of it, and what was typed since, once, in order.
for (const before of [true, false]) {
  test(`a fresh page, its first flap a 75 s dark (not live through it), typing ${before ? 'from before' : 'only during'} the dark, the same key back: the held keys wait for Send (INPUT_HOLD_MS), then every key once, in order`, async () => {
    const p = await joined();
    if (before) await p.typeFor(20);
    await darkNotLive(p, async () => {}, before ? 8 : 0);
    await p.online(Math.round(6000 / 130));
    assert.equal(p.ctx.termProcWaiting(), false, 'the same key: known at once');
    await p.typeFor(10);
    assert.ok(p.chars() > 0, 'the chip: held longer than INPUT_HOLD_MS');
    assert.equal(p.m.program + p.undelivered() + p.held(), p.typed, 'nothing lost, nothing typed ahead of the chip');
    await p.send();
    await p.typeFor(10);
    await p.advance(70000);
    assert.equal(p.chars(), 0);
    assert.equal(p.m.program, p.typed, 'every key once, in order');
  });
}
