// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Stage 2 of typing on a slow link (acks and term_link), end to end: the
// tree run.sh builds must carry the machine side (term_link, term_ack, the
// peer's grace) and the page side (stage2). SCRIPT=stage2.mjs, CASES picks:
//   a  the socket replaced while typing, the machine linking and acking:
//      every key on screen once and in order, the new stream linked to the
//      old count, every piece acked, the peer kept (one term channel), and no
//      undelivered chip;
//   b  the link refused (the page's term_link and term_ack dropped on their way, as a relay
//      from before it drops it): the page falls back to a new count, and no
//      key is doubled or lost;
//   c  typing while the page has no relay socket for 6 s, the channel kept
//      (the machine's peer in its grace): every key once, all acked, no chip;
//   d  the machine restarted with keys not delivered: nothing typed twice,
//      and those keys shown in the undelivered chip ("3 characters may not have been delivered"; never acked by the new
//      process);
//   e  the ack and link answers held up past TERM_LINK_WAIT_MS (a slow relay),
//      the machine having linked all the same: the page falls back, goes on
//      numbering where the old count was, and every key is on screen once;
//   f  a slow reader: a program not reading its input for 15 s while it prints,
//      a 6000-character paste into it (the machine's typing blocks, so acks
//      stop while output goes on): no chip, and the paste on screen once;
//   g  the link answer never comes (dropped on its way in, acks still coming):
//      the keys typed meanwhile shown as held ("typed, not sent yet"), then
//      typed once after the wait's cap, numbering going on from the old count;
//   h  a fallback with old keys undelivered, then the channel back: the old keys
//      are not typed by themselves (they would land after newer ones), the chip
//      says how many, and what is on screen is in the exact order typed;
//   i  (page-level) five undelivered groups (one of keys held too long), merged past
//      the cap, then an ack covering them all and the channel reopened: nothing
//      is sent, and the chip's count does not change (only Send or Discard);
//   j  (run with EVERY/FOR: the relay freezing) relay only, typing through a 4 s
//      freeze: the chip says "typed, not shown yet" after about a second, and
//      clears when the echo comes; every key once;
//   k  a normal link: no chip at all while typing; every key once;
//   l  the only viewer, its relay socket down, its peer in its grace: output
//      made meanwhile comes on the direct channel while the socket is down;
//   m  the machine's relay socket lost and made again by the same process (a
//      laptop waking): keys not delivered are typed once, never put in the chip;
//   n  a true restart while a tab waits for the tag, another tab acking on a
//      stream number its old one had: its keys are said in the chip, not lost;
//   o  a true restart, an ack of the old process late on the old direct
//      channel with the old tag: no proof of the same process; keys in the chip;
//   p  a true restart, an old ack and agent_online let go in one burst: the old
//      tag read after agent_online is no proof either; keys in the chip.
// The page is reached through its own top-level names (sealState, termCaps,
// rtcTerm, typedLedger), as mbb.mjs does.
import { chromium, devices } from 'playwright';
import { execSync } from 'node:child_process';
const label = process.env.LABEL, BIN = process.env.BIN;
// Each case is a phone of its own: its pages reach the relay from an address
// of their own (127.0.0.N, which proxy.mjs connects from). The relay paces PIN
// handshakes per address (handshakelimit.go: 10, then one a minute), and the
// cases before m, run in one go, take more than that from one address: m's
// handshake after the machine came back was answered busy, and n's page could
// not open.
let url = process.env.URL, phone = 1;
const SID = (url.match(/[?&]s=([A-Za-z0-9]+)/) || [])[1] || '';
const nextPhone = () => { phone++; url = process.env.URL.replace(/\/\/[^/:]+(?=[:/])/, '//127.0.0.' + phone); };
const browser = await chromium.launch({ args: ['--disable-background-timer-throttling', '--disable-renderer-backgrounding'] });
const TEXT = 'abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ'; // no letter twice in a row (the page drops a repeat within 5 ms)
let missed = 0;

// Rig hooks, before the page's own script: drop sealed frames by inner type
// (window.__dropInner), drop what the page sends on the term channel
// (window.__dropTerm), and refuse new relay sockets until a time
// (window.__wsBlockUntil: they are pointed at a closed port and fail).
const HOOKS = () => {
  window.__dropInner = new Set(); window.__dropTerm = false; window.__wsBlockUntil = 0;
  const W = window.WebSocket;
  function RigWS(u, p) { return new W(Date.now() < window.__wsBlockUntil ? 'ws://127.0.0.1:1/' : u, p); }
  RigWS.prototype = W.prototype; Object.assign(RigWS, { CONNECTING: 0, OPEN: 1, CLOSING: 2, CLOSED: 3 });
  window.WebSocket = RigWS;
  // Incoming, by inner type, until a time (window.__dropInSet, __dropInUntil):
  // a slow relay holding up what the machine answers.
  window.__dropInSet = new Set(); window.__dropInUntil = 0;
  let pr = W.prototype, od;
  while (pr && !(od = Object.getOwnPropertyDescriptor(pr, 'onmessage'))) pr = Object.getPrototypeOf(pr);
  if (od && od.set) Object.defineProperty(W.prototype, 'onmessage', { configurable: true, get() { return od.get.call(this); }, set(fn) {
    od.set.call(this, fn && function (ev) {
      if (Date.now() < window.__dropInUntil && typeof ev.data === 'string' && ev.data[0] === '{') { try { const m = JSON.parse(ev.data); if (window.__dropInSet.has(m.inner || m.type)) return; } catch (_) {} }
      return fn.call(this, ev);
    });
  } });
  const send = W.prototype.send;
  W.prototype.send = function (d) {
    if (window.__dropInner.size && typeof d === 'string' && d[0] === '{') {
      try { const m = JSON.parse(d); if (window.__dropInner.has(m.inner || m.type)) return; } catch (_) {}
    }
    return send.call(this, d);
  };
  if (window.RTCDataChannel) {
    const dsend = RTCDataChannel.prototype.send;
    RTCDataChannel.prototype.send = function (d) { if (window.__dropTerm && this.label === 'term') return; return dsend.call(this, d); };
  }
};

async function open() {
  const ctx = await browser.newContext({ ...devices['Pixel 7'] });
  await ctx.addInitScript({ path: '/e2e/td.js' });
  await ctx.addInitScript(HOOKS);
  const page = await ctx.newPage();
  await page.goto(url);
  await page.waitForFunction(() => window.__term && (() => { const b = window.__term.buffer.active; for (let i = 0; i < b.length; i++) if (b.getLine(i).translateToString(true).trim()) return true; return false; })(), null, { timeout: 60000 });
  await page.getByText('Skip', { exact: true }).click({ timeout: 2000 }).catch(() => {});
  // The direct channel open, and the machine said it links (its offer).
  const ready = await page.waitForFunction(() => { try { return rtcTerm && rtcTerm.readyState === 'open' && termCapable(); } catch (_) { return false; } }, null, { timeout: 30000 }).then(() => true, () => false);
  await page.evaluate(() => { const t = window.__term; t.input('\x15', true); for (const c of 'clear\r') t.input(c, true); });
  await page.waitForTimeout(1500);
  return { ctx, page, ready };
}
// Types TEXT a key every 110 ms; at key `at`, runs `mid` in the page. Then waits
// and reports: on screen once, the screen's last rows. mid: close (the socket), nolink (and term_link/term_ack dropped), gap (and no new socket for 6 s).
async function typeThrough(page, at, mid, wait = 15000) {
  return page.evaluate(async ({ TEXT, at, mid, wait }) => {
    const t = window.__term;
    for (let i = 0; i < TEXT.length; i++) {
      // The page's CSP refuses eval: the action is named, and done here.
      if (i === at) {
        if (mid === 'nolink') { window.__dropInner.add('term_link'); window.__dropInner.add('term_ack'); }
        if (mid === 'gap') window.__wsBlockUntil = Date.now() + 6000;
        if (mid === 'slowack') { window.__dropInSet = new Set(['term_ack', 'term_link']); window.__dropInUntil = Date.now() + 6000; }
        if (mid === 'noanswer') { window.__dropInSet = new Set(['term_link']); window.__dropInUntil = Date.now() + 20000; }
        try { ws.close(); } catch (_) {}
      }
      if (i === at + 20) { const c = document.getElementById('held-chip'); window.__chipMid = c && !c.hidden ? document.getElementById('held-chip-text').textContent : ''; }
      t.input(TEXT[i], true);
      await new Promise((r) => setTimeout(r, 110));
    }
    await new Promise((r) => setTimeout(r, wait));
    const b = t.buffer.active, rows = []; let s = '';
    for (let y = 0; y < b.length; y++) { const l = b.getLine(y); if (l) { const x = l.translateToString(true); rows.push(x); s += x; } }
    return { once: s.split(TEXT).length - 1, chipMid: window.__chipMid || '', tail: rows.filter((x) => x.trim()).slice(-6) };
  }, { TEXT, at, mid, wait });
}
// What the page holds about stage 2 at the end.
const state = (page) => page.evaluate(() => {
  const st = sealState, L = window.__td ? window.__td.log : [];
  return {
    streams: st && st.countStreams ? st.countStreams.size : 0,
    pending: !!(st && st.linkPending),
    acks: !!(st && st.acks),
    unacked: st && st.termSent ? st.termSent.filter((p) => !p.acked).length : -1,
    pieces: st && st.termSent ? st.termSent.length : -1,
    firstN: st && st.termSent && st.termSent.length ? st.termSent[0].n : 0, // over 1: numbering went on from the old count
    undelivered: typedLedger().undelivered.length,
    chip: document.getElementById('held-chip').hidden ? '' : document.getElementById('held-chip-text').textContent,
    termOpens: L.filter((x) => x.k === 'dc-open' && x.label === 'term').length,
    sockets: L.filter((x) => x.k === 'ws-new').length,
    linkOut: L.filter((x) => x.k === 'ws-out' && x.inner === 'term_link').length,
    linkIn: L.filter((x) => x.k === 'ws-in' && x.inner === 'term_link').length,
    ackIn: L.filter((x) => x.k === 'ws-in' && x.inner === 'term_ack').length,
  };
});
function report(name, ok, r, s, extra = '') {
  console.log(`${label} | ${name.padEnd(44)} | ${ok ? 'OK  ' : 'FAIL'} | on screen once: ${r.once === 1 ? 'yes' : 'NO (' + r.once + ')'} | streams in the count ${s.streams} | acks ${s.acks ? 'yes' : 'no'}, unacked ${s.unacked}/${s.pieces} | term_link out ${s.linkOut} in ${s.linkIn} | relay acks ${s.ackIn} | sockets ${s.sockets}, term opens ${s.termOpens} | chip ${s.chip ? '"' + s.chip + '"' : 'none'}${extra}`);
  if (!ok) { missed++; console.log('     the screen ended: ' + JSON.stringify(r.tail)); }
}

// a: the socket replaced while typing, linked and acked.
async function caseA() {
  const { ctx, page, ready } = await open();
  const r = await typeThrough(page, 25, 'close');
  const s = await state(page);
  const ok = ready && r.once === 1 && s.streams >= 2 && !s.pending && s.acks && s.unacked === 0 && s.termOpens === 1 && !s.chip && s.undelivered === 0;
  report('a: socket replaced, link + acks', ok, r, s, ready ? '' : ' | the machine never said it links (termLink)');
  await ctx.close();
}
// b: the link refused: term_link never reaches the machine.
async function caseB() {
  const { ctx, page, ready } = await open();
  // An old relay drops both new types: the ack request goes unanswered too, so
  // the page gives up on the link after TERM_LINK_WAIT_MS (one that answered
  // the request would be waited on for as long as the socket is open).
  const r = await typeThrough(page, 25, 'nolink');
  const s = await state(page);
  const ok = ready && r.once === 1 && s.streams === 1 && !s.pending && s.linkIn === 0 && s.undelivered === 0 && s.firstN > 1;
  report('b: link refused, falls back', ok, r, s);
  await ctx.close();
}
// c: no relay socket for 6 s while typing; the channel kept (the peer in its grace).
async function caseC() {
  const { ctx, page, ready } = await open();
  const r = await typeThrough(page, 20, 'gap');
  const s = await state(page);
  const ok = ready && r.once === 1 && s.acks && s.unacked === 0 && s.termOpens === 1 && !s.chip && s.undelivered === 0;
  report('c: typing in a 6 s relay gap, channel in grace', ok, r, s);
  await ctx.close();
}
// d: the machine restarted in place with three keys not delivered (dropped on
// both paths): the next process carries the input over (restart_term.go),
// so they are sent again to it and typed once, in order, with no chip.
async function caseD() {
  const { ctx, page, ready } = await open();
  const typeKeys = (s) => page.evaluate(async (s) => { for (const c of s) { window.__term.input(c, true); await new Promise((r) => setTimeout(r, 120)); } }, s);
  await typeKeys('echo QX7\r');
  await page.waitForTimeout(2000);
  await page.evaluate(() => { window.__dropInner.add('data'); window.__dropTerm = true; });
  await typeKeys('zq9');
  await page.waitForTimeout(500);
  try { execSync(`${BIN} restart ${SID}`, { stdio: 'ignore', timeout: 20000 }); } catch (_) {}
  // Delivery comes back only once the page has seen the machine come back.
  await page.waitForFunction(() => window.__td.log.some((x) => x.k === 'ws-in' && x.type === 'agent_online'), null, { timeout: 30000 }).catch(() => {});
  await page.evaluate(() => { window.__dropInner.clear(); window.__dropTerm = false; });
  await page.waitForTimeout(15000);
  const r = await page.evaluate(() => {
    const b = window.__term.buffer.active, rows = [];
    for (let i = 0; i < b.length; i++) rows.push(b.getLine(i).translateToString(true).trimEnd());
    return { printed: rows.filter((x) => x === 'QX7').length, zq9: rows.filter((x) => x.includes('zq9')).length, online: window.__td.log.some((x) => x.k === 'ws-in' && x.type === 'agent_online'), tail: rows.filter((x) => x).slice(-6), once: 1 };
  });
  const s = await state(page);
  const ok = ready && r.online && r.printed === 1 && r.zq9 === 1 && !s.chip && s.undelivered === 0;
  report('d: machine restart, keys typed once', ok, r, s, ` | QX7 ran ${r.printed}x (want 1), zq9 typed ${r.zq9}x (want 1) | restart seen: ${r.online}`);
  await ctx.close();
}

// e: the ack and link answers held up 6 s (past TERM_LINK_WAIT_MS) while the
// machine links: the fallback goes on with the old count's numbering.
async function caseE() {
  const { ctx, page, ready } = await open();
  const r = await typeThrough(page, 25, 'slowack');
  const s = await state(page);
  const ok = ready && r.once === 1 && s.streams === 1 && !s.pending && s.firstN > 1 && !s.chip && s.undelivered === 0;
  report('e: answers held past 2.5 s, link applied', ok, r, s, ` | first number on the new stream ${s.firstN}`);
  await ctx.close();
}

// f: a slow reader: raw mode, not reading for 20 s, printing all the while. The
// paste is 96 KB in twelve pieces, past what the terminal's own buffers take,
// so the machine's typing blocks until the program ends, and its acks stop for
// that long while output goes on.
async function caseF() {
  const { ctx, page, ready } = await open();
  const body = 'abcdefghijklmnopqrstuvwxyz0123456789'.repeat(222); // 7992
  const pieces = Array.from({ length: 12 }, (_, i) => 'Q' + String.fromCharCode(65 + i) + body.slice(0, 7994) + (i === 11 ? 'TAILZ9' : ''));
  // Typed a key at a time, a repeated one a few ms after the one before (the page drops a repeat within 5 ms).
  await page.evaluate(async () => { const t = window.__term; let prev = ''; for (const c of "bash -c 'stty raw -echo; for i in $(seq 1 200); do printf \"tick%d\\r\\n\" $i; sleep 0.1; done; stty sane'\r") { if (c === prev) await new Promise((r) => setTimeout(r, 12)); t.input(c, true); prev = c; } });
  await page.waitForTimeout(1500);
  await page.evaluate(async (ps) => { for (const p of ps) { window.__term.input(p, true); await new Promise((r) => setTimeout(r, 30)); } }, pieces);
  // The chip looked at every 500 ms while the program holds its input: it must never say undelivered.
  const seen = await page.evaluate(async () => { let n = 0, text = ''; for (let i = 0; i < 90; i++) { const c = document.getElementById('held-chip'); const t = c && !c.hidden ? document.getElementById('held-chip-text').textContent : ''; if (/delivered/.test(t)) { n++; text = t; } await new Promise((r) => setTimeout(r, 500)); } return { n, text }; });
  const r = await page.evaluate(() => { const b = window.__term.buffer.active, rows = []; let s = ''; for (let y = 0; y < b.length; y++) { const l = b.getLine(y); if (l) { const x = l.translateToString(true); rows.push(x); s += x; } } return { once: s.replace(/\s+/g, '').split('TAILZ9').length - 1, tail: rows.filter((x) => x.trim()).slice(-2).map((x) => x.slice(-40)) }; });
  const s = await state(page);
  const ok = ready && r.once === 1 && !s.chip && s.undelivered === 0 && s.unacked === 0 && s.acks && seen.n === 0;
  report('f: slow reader, 96 KB paste', ok, r, s, ` | chip said undelivered while blocked: ${seen.n ? seen.n + ' looks ("' + seen.text + '")' : 'never'}`);
  await ctx.close();
}
// g: the link answer never comes; its wait is capped.
async function caseG() {
  const { ctx, page, ready } = await open();
  const r = await typeThrough(page, 25, 'noanswer', 25000);
  const s = await state(page);
  const ok = ready && r.once === 1 && /typed, not sent yet/.test(r.chipMid) && s.streams === 1 && !s.pending && s.firstN > 1 && !s.chip && s.undelivered === 0;
  report('g: link answer never comes, wait capped', ok, r, s, ` | chip while waiting: ${r.chipMid ? '"' + r.chipMid + '"' : 'none'} | first number on the new stream ${s.firstN}`);
  await ctx.close();
}

// h: old keys (KLMNO) undelivered across a fallback; the channel then reopens.
async function caseH() {
  const { ctx, page, ready } = await open();
  const typeKeys = (s) => page.evaluate(async (s) => { for (const c of s) { window.__term.input(c, true); await new Promise((r) => setTimeout(r, 120)); } }, s);
  await typeKeys('abcdefghij');
  await page.waitForTimeout(2500);
  await page.evaluate(() => { window.__dropInner.add('data'); window.__dropTerm = true; });
  await typeKeys('KLMNO');
  await page.waitForTimeout(500);
  // The reconnect falls back (no link, no ack answer); the old keys stay undelivered past the drain.
  await page.evaluate(() => { window.__dropInner.add('term_link'); window.__dropInner.add('term_ack'); try { ws.close(); } catch (_) {} });
  // With the drops still on, until the reconnect's handshake is done (a machine whose PIN allowance the
  // cases before used up answers "busy", and the page tries again up to a minute later) and its link wait
  // has ended in the fallback: waited on, not timed, so a slow runner reads the same case as a fast one.
  await page.waitForTimeout(1000);
  await page.waitForFunction(() => { try { return inputLive() && sealState && !sealState.linkPending; } catch (_) { return false; } }, null, { timeout: 120000 }).catch(() => {});
  await page.waitForTimeout(1500);
  await page.evaluate(() => { window.__dropInner.clear(); window.__dropTerm = false; try { retryWebRTC('rig', 0); } catch (_) {} });
  await page.waitForFunction(() => { try { return rtcTerm && rtcTerm.readyState === 'open'; } catch (_) { return false; } }, null, { timeout: 20000 }).catch(() => {});
  await page.waitForTimeout(3000);
  await typeKeys('pqrstuvwxyz');
  await page.waitForTimeout(8000);
  const screen = () => page.evaluate(() => { const b = window.__term.buffer.active, rows = []; let s = ''; for (let y = 0; y < b.length; y++) { const l = b.getLine(y); if (l) { const x = l.translateToString(true); rows.push(x); s += x; } } return { f: s.replace(/\s+/g, ''), tail: rows.filter((x) => x.trim()).slice(-4) }; });
  // The old keys (KLMNO) were never delivered: they wait for the person (Send or Discard), never typed by
  // themselves; the keys typed after them (pqrstuvwxyz) queue BEHIND them, never ahead (the screen would get
  // "abcdefghijpqrstuvwxyz", a hole where KLMNO was, and Send would type KLMNO after them, out of order).
  const w = await screen();
  const s = await state(page);
  const waited = !/[KLMNO]/.test(w.f.replace(/^.*abcdefghij/, '')) && !/pqrstuvwxyz/.test(w.f);
  const chipOK = /^5 characters may not have been delivered\. The 11 typed since wait until you send or discard$/.test(s.chip);
  // Send: all of them, in the order typed, once.
  await page.evaluate(() => { try { document.getElementById('held-send').click(); } catch (_) {} });
  await page.waitForTimeout(6000);
  // Sent: the chip clears once the machine's acks for them come ("typed, not shown yet" until then).
  await page.waitForFunction(() => document.getElementById('held-chip').hidden, null, { timeout: 30000 }).catch(() => {});
  const a = await screen();
  const s2 = await state(page);
  const r = { once: a.f.split('abcdefghijKLMNOpqrstuvwxyz').length - 1, old: (a.f.match(/KLMNO/g) || []).length, tail: a.tail };
  // After Send nothing is left waiting for the person (no "may not have been delivered"); what Send typed may
  // still be counted "typed, not shown yet" until the machine acks it (on this fallen-back stream it may not).
  const ok = ready && waited && chipOK && r.once === 1 && r.old === 1 && !/may not have been delivered|wait until/.test(s2.chip) && s2.undelivered === 0;
  report('h: superseded old keys, channel back', ok, r, s, ` | before Send: newer keys held behind ${waited ? 'yes' : 'NO'} | after Send: in order once ${r.once === 1 ? 'yes' : 'no'}, old keys typed ${r.old}x (want 1, by Send) | chip after ${s2.chip ? '"' + s2.chip + '"' : 'none'} (acks ${s2.acks ? 'yes' : 'no'}, unacked ${s2.unacked}/${s2.pieces}, relay acks ${s2.ackIn}, undelivered ${s2.undelivered})`);
  await ctx.close();
}

// i: page-level. Five undelivered groups: #1 a count of this process (stream
// 901) with two pieces, 'zza' (n=1) and 'zzf' (n=2); #2 the keys-held-too-long
// kind (no count, n=0, 'zzb'); #3-#5 superseded counts (903-905, 'zzc'-'zze').
// The cap merges #1 and #2 into one detached group, each piece keeping its
// own count. Then:
//   - an ack {901, 1}: clears 'zza' only (it was typed); 'zzf' and the
//     held-late 'zzb' stay in the chip (15 characters);
//   - the channel reopened (termResendOld): nothing is sent;
//   - termContinue over #1's count: 'zzf' is in the merged group already, so
//     it is not listed again (still 15);
//   - Send (typedLedgerTake): each key once.
async function caseI() {
  const { ctx, page, ready } = await open();
  const r = await page.evaluate(() => {
    let sent = 0; const real = rtcTerm && rtcTerm.send.bind(rtcTerm);
    if (rtcTerm) rtcTerm.send = (d) => { sent++; return real(d); };
    const chars = () => undeliveredChars();
    const piece = (n, s) => ({ n, at: Date.now(), data: '', plain: btoa(s) });
    const a = piece(1, 'zza'), f = piece(2, 'zzf');
    const st1 = { stream: 901, acks: true, termEpoch: termCaps.epoch, termSent: [a, f] };
    liveOrphans.push({ st: st1, sid: sessionId, pieces: [a, f], unconf: [a, f], at: Date.now(), state: 'undelivered' });
    liveOrphans.push({ st: null, sid: sessionId, pieces: [], unconf: [{ n: 0, at: Date.now(), plain: btoa('zzb') }], at: Date.now() + 1, state: 'undelivered' });
    for (let i = 2; i < 5; i++) {
      const p = piece(1, 'zz' + 'abcde'[i]);
      const st = { stream: 901 + i, acks: true, termEpoch: termCaps.epoch, termSent: [p], termSuperseded: true };
      liveOrphans.push({ st, sid: sessionId, pieces: [p], unconf: [p], at: Date.now() + i, state: 'undelivered' });
    }
    termCapUndelivered();
    const merged = chars(), groups = liveOrphans.filter((g) => g.state === 'undelivered').length;
    const detached = liveOrphans.filter((g) => g.state === 'undelivered' && !g.st).length;
    termLastSt = st1; termLastSid = sessionId; // its count still known, as a recent one is
    onTermAck(901, 1, termCaps.epoch);
    const afterAck = chars();
    termResendOld();
    termContinue({ stream: 999, termEpoch: termCaps.epoch }, st1);
    const afterContinue = chars();
    if (rtcTerm && real) rtcTerm.send = real;
    const text = typedLedgerTake();
    const each = ['zza', 'zzb', 'zzc', 'zzd', 'zze', 'zzf'].map((k) => text.split(k).length - 1).join('');
    return { merged, groups, detached, afterAck, afterContinue, sent, text: text.length, each, once: 1, tail: [] };
  });
  const s = await state(page);
  // each: how many times Send would type zza..zzf: 0 for zza (acked), 1 for the rest.
  const ok = ready && r.merged === 18 && r.groups === 4 && r.detached === 1 && r.afterAck === 15 && r.afterContinue === 15 && r.sent === 0 && r.each === '011111';
  report('i: merged undelivered groups stay put', ok, r, s, ` | chip ${r.merged} then ${r.afterAck} after the ack, ${r.afterContinue} after termContinue (want 18, 15, 15) | sent ${r.sent} (want 0) | groups ${r.groups}, detached ${r.detached} | Send types zza-zzf ${r.each} times (want 011111)`);
  await ctx.close();
}

// l: the only viewer, its relay socket down (no new one for 10 s), its peer in
// its grace: the relay counts no viewer, and the output its machine makes
// meanwhile must still come on the channel while the socket is down, not only
// once it is back. Then, the socket back, on screen once.
async function caseL() {
  const { ctx, page, ready } = await open();
  const r = await page.evaluate(async () => {
    const t = window.__term, sleep = (ms) => new Promise((res) => setTimeout(res, ms));
    const count = (m) => { const b = t.buffer.active; let n = 0; for (let y = 0; y < b.length; y++) { const l = b.getLine(y); if (l) n += l.translateToString(true).split(m).length - 1; } return n; };
    // Output the machine makes with the socket down: a command started first
    // prints M 3 s later (its own line reads lone$((6+1))q, never M). Keys
    // typed with no socket are held by the page, so it is output, not an echo.
    const M = 'lone7q';
    for (const c of 'sleep 3; echo lone$((6+1))q\r') { t.input(c, true); await sleep(60); }
    await sleep(400); // the command line delivered
    window.__wsBlockUntil = Date.now() + 10000;
    try { ws.close(); } catch (_) {}
    const t0 = Date.now(); let seenIn = -1;
    while (Date.now() - t0 < 7000) { if (count(M) > 0) { seenIn = Date.now() - t0; break; } await sleep(100); }
    const socketDown = !(ws && ws.readyState === 1) && Date.now() < window.__wsBlockUntil;
    await sleep(15000); // the socket back, the relay's resume caught up
    const b = t.buffer.active, rows = [];
    for (let y = 0; y < b.length; y++) { const l = b.getLine(y); if (l) rows.push(l.translateToString(true)); }
    return { seenIn, socketDown, onceAfter: count(M), once: 1, tail: rows.filter((x) => x.trim()).slice(-6) };
  });
  const s = await state(page);
  const ok = ready && r.seenIn >= 0 && r.socketDown && r.onceAfter === 1 && s.termOpens === 1 && !s.chip && s.undelivered === 0;
  report('l: lone viewer, relay down, output on the channel', ok, r, s, ` | output seen with the socket down: ${r.seenIn >= 0 ? 'yes, ' + r.seenIn + ' ms after the close' : 'NO (not within 7 s)'} | socket still down then: ${r.socketDown} | on screen after: ${r.onceAfter}x (want 1)`);
  await ctx.close();
}

// m: as d, but the machine's process stays: only its relay socket is lost and
// made again (inside.sh's /tmp/cut-m, a laptop waking), so the page gets
// agent_online from the same process. Three keys not delivered (dropped on
// both paths) must be typed once, after the offer's tag shows the same
// process, and never put in the undelivered chip.
async function caseM() {
  const { ctx, page, ready } = await open();
  const typeKeys = (s) => page.evaluate(async (s) => { for (const c of s) { window.__term.input(c, true); await new Promise((r) => setTimeout(r, 120)); } }, s);
  await typeKeys('echo QM4\r');
  await page.waitForTimeout(2000);
  await page.evaluate(() => { window.__dropInner.add('data'); window.__dropTerm = true; });
  await typeKeys('zm8');
  await page.waitForTimeout(500);
  const ep0 = await page.evaluate(() => termCaps.epoch); // the process tag before
  execSync('touch /tmp/cut-m');
  // Cut (proxy.mjs closes it at once) until the page hears the machine gone.
  const offline = await page.waitForFunction(() => window.__td.log.some((x) => x.k === 'ws-in' && x.type === 'agent_offline'), null, { timeout: 30000 }).then(() => true, () => false);
  await page.waitForTimeout(1000);
  execSync('rm -f /tmp/cut-m');
  await page.waitForFunction(() => window.__td.log.some((x) => x.k === 'ws-in' && x.type === 'agent_online'), null, { timeout: 40000 }).catch(() => {});
  await page.evaluate(() => { window.__dropInner.clear(); window.__dropTerm = false; });
  // Typed at once, while which process is there may not be known yet: held
  // behind zm8 (the chip counts them), then typed after it: the line reads zm8k5.
  await typeKeys('k5');
  const chipMid = await page.evaluate(() => document.getElementById('held-chip').hidden ? '' : document.getElementById('held-chip-text').textContent);
  await page.waitForTimeout(15000);
  const r = await page.evaluate(() => {
    const b = window.__term.buffer.active, rows = [];
    for (let i = 0; i < b.length; i++) rows.push(b.getLine(i).translateToString(true).trimEnd());
    return { printed: rows.filter((x) => x === 'QM4').length, zm8: rows.filter((x) => x.includes('zm8')).length, inOrder: rows.filter((x) => x.includes('zm8k5')).length, online: window.__td.log.some((x) => x.k === 'ws-in' && x.type === 'agent_online'), tail: rows.filter((x) => x).slice(-6), once: 1 };
  });
  const s = await state(page);
  const ep1 = await page.evaluate(() => termCaps.epoch); // the process tag after: the same process
  const ok = ready && offline && r.online && !!ep0 && ep1 === ep0 && r.printed === 1 && r.zm8 === 1 && r.inOrder === 1 && !s.chip && s.undelivered === 0;
  report('m: machine relay socket lost, same process', ok, r, s, ` | QM4 ran ${r.printed}x (want 1), zm8 typed ${r.zm8}x (want 1), then k5 after it: ${r.inOrder === 1 ? "yes" : "NO"} | agent_offline seen: ${offline}, agent_online seen: ${r.online} | process tag ${ep0 ? 'kept: ' + (ep1 === ep0) : 'NOT KNOWN before'} | chip mid-wait ${chipMid ? '"' + chipMid + '"' : 'none'}`);
  await ctx.close();
}

// n: a true restart while a tab waits for the offer's tag, another tab typing
// into the new process within the wait. Tab B opens first and A second (A's
// stream 2), B closes; A's three keys go nowhere (dropped on both paths); the
// machine restarts with A's offers held back (A re-handshakes: stream 1 of the
// new process), and a new tab types on stream 2 of the new process: its acks
// (to every tab, the new process's tag) must not confirm A's old keys. They
// are typed 0x and said in A's chip. A machine that carries its stream
// numbers across the restart issues none again: then the new tab's stream is
// past A's, and the case proves the chip alone.
async function caseN() {
  const b = await open();
  const a = await open();
  await b.ctx.close();
  const typeKeys = (p, s) => p.evaluate(async (s) => { for (const c of s) { window.__term.input(c, true); await new Promise((r) => setTimeout(r, 120)); } }, s);
  await typeKeys(a.page, 'echo QN5\r');
  await a.page.waitForTimeout(2000);
  const oldStream = await a.page.evaluate(() => sealState && sealState.stream);
  await a.page.evaluate(() => { window.__dropInner.add('data'); window.__dropTerm = true; });
  await typeKeys(a.page, 'zn6');
  await a.page.waitForTimeout(500);
  await a.page.evaluate(() => { window.__dropInSet = new Set(['webrtc_offer', 'host_info']); window.__dropInUntil = Date.now() + 40000; });
  try { execSync(`${BIN} restart ${SID}`, { stdio: 'ignore', timeout: 20000 }); } catch (_) {}
  await a.page.waitForFunction(() => window.__td.log.some((x) => x.k === 'ws-in' && x.type === 'agent_online'), null, { timeout: 30000 }).catch(() => {});
  const onlineAt = Date.now();
  await a.page.evaluate(() => { window.__dropInner.clear(); window.__dropTerm = false; });
  const c = await open();
  const newStream = await c.page.evaluate(() => sealState && sealState.stream);
  await typeKeys(c.page, 'abcdefghijklmnopq');
  const typedIn = Date.now() - onlineAt; // within TERM_PROC_WAIT_MS, or the case proves nothing
  await a.page.waitForTimeout(20000);
  const r = await a.page.evaluate(() => {
    const b = window.__term.buffer.active, rows = [];
    for (let i = 0; i < b.length; i++) rows.push(b.getLine(i).translateToString(true).trimEnd());
    return { zn6: rows.filter((x) => x.includes('zn6')).length, tail: rows.filter((x) => x).slice(-6), once: 1 };
  });
  const s = await state(a.page);
  // Equal: the new tab's acks meet A's old count's numbers, and must not
  // confirm them. Greater: the machine carried its stream numbers across the
  // restart (restart_term.go), so none is issued again and they cannot meet.
  const met = oldStream === newStream, carried = newStream > oldStream;
  const ok = a.ready && typedIn < 15000 && (met || carried) && r.zn6 === 0 && /^3 characters may not have been delivered$/.test(s.chip);
  report('n: true restart, another tab acks in the wait', ok, r, s, ` | A's old stream ${oldStream}, the new tab's ${newStream} (${met ? 'equal: the acks meet' : carried ? 'greater: carried, none issued again' : 'NEITHER'}) | the new tab typed ${typedIn} ms after agent_online (want < 15000) | zn6 typed ${r.zn6}x (want 0)`);
  await c.ctx.close();
  await a.ctx.close();
}

// o: a true restart, the tab's new offer and host_info held back (each says
// the new process's tag), and an ack of the old
// process landing late on the old direct channel after agent_online (with
// the old tag): the direct channel is the old process's peer, so its tag is
// no proof the process there now is the same. The tab's three lost keys must
// be said in its chip, typed 0x, never sent again to the new process.
async function caseO() {
  const a = await open();
  const typeKeys = (s) => a.page.evaluate(async (s) => { for (const c of s) { window.__term.input(c, true); await new Promise((r) => setTimeout(r, 120)); } }, s);
  await typeKeys('echo QO1\r');
  await a.page.waitForTimeout(2000);
  const old = await a.page.evaluate(() => { window.__oldTermMsg = rtcTerm && rtcTerm.onmessage; return { stream: sealState && sealState.stream, epoch: termCaps.epoch, handler: !!window.__oldTermMsg }; });
  await a.page.evaluate(() => { window.__dropInner.add('data'); window.__dropTerm = true; });
  await typeKeys('zo3');
  await a.page.waitForTimeout(500);
  await a.page.evaluate(() => { window.__dropInSet = new Set(['webrtc_offer', 'host_info']); window.__dropInUntil = Date.now() + 40000; });
  try { execSync(`${BIN} restart ${SID}`, { stdio: 'ignore', timeout: 20000 }); } catch (_) {}
  await a.page.waitForFunction(() => window.__td.log.some((x) => x.k === 'ws-in' && x.type === 'agent_online'), null, { timeout: 30000 }).catch(() => {});
  await a.page.evaluate(() => { window.__dropInner.clear(); window.__dropTerm = false; });
  await a.page.waitForTimeout(300);
  // The old process's host_info, read late (a poll's answer opened after
  // agent_online): its tag is no proof the process there now is the same, so
  // the wait goes on.
  const staleInfo = await a.page.evaluate((old) => { const before = termProcWaiting(); try { onHostInfo({ termLink: true, termAck: true, termEpoch: old.epoch }); } catch (_) {} return { before, after: termProcWaiting() }; }, old);
  // The old process's late ack, as its channel delivers it (its own handler).
  const injected = await a.page.evaluate((old) => {
    const waiting = termProcWaiting();
    try { window.__oldTermMsg({ data: JSON.stringify({ ack: { s: old.stream, n: 0, e: old.epoch } }) }); } catch (_) { return { waiting, ok: false }; }
    return { waiting, ok: true, stillWaiting: termProcWaiting() };
  }, old);
  await a.page.waitForTimeout(20000);
  const r = await a.page.evaluate(() => {
    const b = window.__term.buffer.active, rows = [];
    for (let i = 0; i < b.length; i++) rows.push(b.getLine(i).translateToString(true).trimEnd());
    return { zo3: rows.filter((x) => x.includes('zo3')).length, tail: rows.filter((x) => x).slice(-6), once: 1 };
  });
  const s = await state(a.page);
  const ok = a.ready && old.handler && !!old.epoch && staleInfo.before && staleInfo.after && injected.ok && injected.waiting && r.zo3 === 0 && /^3 characters may not have been delivered$/.test(s.chip);
  report('o: true restart, old tag late on the old channel', ok, r, s, ` | an old host_info read while waiting kept the wait: ${staleInfo.before && staleInfo.after} | the late ack delivered while waiting: ${injected.ok && injected.waiting} (still waiting after it: ${injected.stillWaiting}) | zo3 typed ${r.zo3}x (want 0)`);
  await a.ctx.close();
}

// p: a true restart, with what the relay sent the tab before it (an ack of
// the old process, with its tag) and agent_online let go in one burst (the
// proxy's /tmp/hold-v): the page opens its messages one after another without
// waiting on the one before, so the old ack can be read after agent_online.
// Let go in one burst, they are mostly opened in the order sent: the ack
// read after agent_online is then given to the page's own ack path just
// after it, as the relay would (onTermAck: its stream, its tag). Its tag is
// the old process's, the tab's new offer held back: it must not count as
// the same process. k7, which the old process typed and acked, leaves the
// note; zp4, which never reached it, is in the note, typed 0x.
async function caseP() {
  const a = await open();
  const typeKeys = (s) => a.page.evaluate(async (s) => { for (const c of s) { window.__term.input(c, true); await new Promise((r) => setTimeout(r, 120)); } }, s);
  await typeKeys('echo QP2\r');
  await a.page.waitForTimeout(2000);
  const { epoch, stream } = await a.page.evaluate(() => ({ epoch: termCaps.epoch, stream: sealState && sealState.stream }));
  await a.page.evaluate(() => { window.__dropTerm = true; }); // the relay alone carries keys and acks from here
  execSync('touch /tmp/hold-v');
  await typeKeys('k7'); // reaches the old process: typed, acked on the relay (held)
  await a.page.waitForTimeout(1000);
  await a.page.evaluate(() => { window.__dropInner.add('data'); });
  await typeKeys('zp4'); // never delivered
  await a.page.waitForTimeout(300);
  await a.page.evaluate(() => { window.__dropInSet = new Set(['webrtc_offer', 'host_info']); window.__dropInUntil = Date.now() + 25000; });
  const idx = await a.page.evaluate(() => window.__td.log.length);
  try { execSync(`${BIN} restart ${SID}`, { stdio: 'ignore', timeout: 20000 }); } catch (_) {}
  await a.page.waitForTimeout(3000); // the restart said on the relay, held
  execSync('rm -f /tmp/hold-v'); // all of it at once
  await a.page.waitForFunction(() => window.__td.log.some((x) => x.k === 'ws-in' && x.type === 'agent_online'), null, { timeout: 30000 }).catch(() => {});
  // The old process's ack, read after agent_online (its tag the old one's).
  const late = await a.page.evaluate((o) => {
    const waiting = termProcWaiting();
    try { onTermAck(o.stream, 0, o.epoch); } catch (_) { return { waiting, ok: false }; }
    return { waiting, ok: true };
  }, { stream, epoch });
  await a.page.evaluate(() => { window.__dropInner.clear(); window.__dropTerm = false; });
  await a.page.waitForTimeout(25000);
  const r = await a.page.evaluate(({ idx }) => {
    const b = window.__term.buffer.active, rows = [];
    for (let i = 0; i < b.length; i++) rows.push(b.getLine(i).translateToString(true).trimEnd());
    const L = window.__td.log.slice(idx), order = L.filter((x) => x.k === 'ws-in' && (x.type === 'agent_online' || x.inner === 'term_ack')).map((x) => x.type === 'agent_online' ? 'online' : 'ack');
    return { k7: rows.filter((x) => x.includes('k7')).length, zp4: rows.filter((x) => x.includes('zp4')).length, burst: order.slice(0, 6).join(','), tail: rows.filter((x) => x).slice(-6), once: 1 };
  }, { idx });
  const s = await state(a.page);
  const ok = a.ready && !!epoch && !!stream && /ack.*online|online.*ack/.test(r.burst) && late.ok && late.waiting && r.k7 >= 1 && r.zp4 === 0 && /^3 characters may not have been delivered$/.test(s.chip);
  report('p: old ack and agent_online in one burst', ok, r, s, ` | relay order after the restart: ${r.burst || 'none'} | the old ack read after agent_online, while waiting: ${late.ok && late.waiting} | k7 on screen ${r.k7}x | zp4 typed ${r.zp4}x (want 0)`);
  await a.ctx.close();
}

// j, k: the chip's "not shown yet" count. A page with no direct channel
// (?p2p=0 for j: the relay alone carries the echo and the acks), typing a key
// every 200 ms, the chip looked at every 250 ms.
async function openPlain(query) {
  const ctx = await browser.newContext({ ...devices['Pixel 7'] });
  await ctx.addInitScript({ path: '/e2e/td.js' });
  const page = await ctx.newPage();
  await page.goto(query ? url.replace('?', '?' + query + '&') : url);
  await page.waitForFunction(() => window.__term && (() => { const b = window.__term.buffer.active; for (let i = 0; i < b.length; i++) if (b.getLine(i).translateToString(true).trim()) return true; return false; })(), null, { timeout: 60000 });
  await page.getByText('Skip', { exact: true }).click({ timeout: 2000 }).catch(() => {});
  await page.waitForTimeout(3000);
  await page.evaluate(() => { const t = window.__term; t.input('\x15', true); for (const c of 'clear\r') t.input(c, true); });
  await page.waitForTimeout(1500);
  return { ctx, page };
}
async function chipCount(freeze) {
  const { ctx, page } = await openPlain(freeze ? 'p2p=0' : '');
  const r = await page.evaluate(async ({ TEXT }) => {
    const t = window.__term, looks = [];
    const chip = () => { const c = document.getElementById('held-chip'); return c && !c.hidden ? document.getElementById('held-chip-text').textContent : ''; };
    const iv = setInterval(() => looks.push(chip()), 250);
    for (let i = 0; i < TEXT.length; i++) { t.input(TEXT[i], true); await new Promise((res) => setTimeout(res, 200)); }
    await new Promise((res) => setTimeout(res, 8000));
    clearInterval(iv);
    const b = t.buffer.active; let s = ''; for (let y = 0; y < b.length; y++) { const l = b.getLine(y); if (l) s += l.translateToString(true); }
    const shown = looks.filter((x) => /typed, not shown yet/.test(x));
    return { once: s.split(TEXT).length - 1, shown: shown.length, sample: shown[0] || '', other: looks.filter((x) => x && !/typed, not shown yet/.test(x)).length, last: chip(), tail: [] };
  }, { TEXT });
  const ok = r.once === 1 && (freeze ? r.shown > 0 && !r.last : r.shown === 0 && r.other === 0);
  console.log(`${label} | ${(freeze ? 'j: relay freezing, the chip counts what is not shown' : 'k: a normal link, no chip').padEnd(44)} | ${ok ? 'OK  ' : 'FAIL'} | on screen once: ${r.once === 1 ? 'yes' : 'NO (' + r.once + ')'} | "not shown yet" seen ${r.shown}x${r.sample ? ' ("' + r.sample + '")' : ''} | other chip ${r.other}x | chip at the end ${r.last ? '"' + r.last + '"' : 'none'}`);
  if (!ok) missed++;
  await ctx.close();
}

// q: what was typed for one session stays that session's, when the tab
// switches between two sessions of the machine. (1) Keys left undelivered in
// A (its machine restarted, its offer held past the wait, as n) are not B's:
// B's chip says nothing of them and Send there types none of them; back in A
// they are there, to send or discard. (2) Keys held for B while its socket is
// down, when the person switches to A, are not dropped unsaid: kept as
// undelivered for B, and said there on coming back.
async function caseQ() {
  let B = '', BP = '';
  try {
    const out = execSync(`${BIN} new "second rig" 2>&1`, { encoding: 'utf8', timeout: 20000 });
    const join = (out.match(/Join:\s*(\S+)/) || [])[1] || '';
    B = (join.match(/[?&]s=([A-Za-z0-9]+)/) || [])[1] || '';
    BP = (join.match(/#p=(\d+)/) || [])[1] || '';
  } catch (_) {}
  const A = SID, AP = (url.match(/#p=(\d+)/) || [])[1] || '';
  const { ctx, page, ready } = await open();
  const typeKeys = (s) => page.evaluate(async (s) => { for (const c of s) { window.__term.input(c, true); await new Promise((r) => setTimeout(r, 120)); } }, s);
  // As the page switches when a session is picked (connectToSession: the
  // session left first, then the new one dialled).
  const switchTo = async (s, p) => {
    await page.evaluate(({ s, p }) => { connectToSession(s, p); }, { s, p });
    return page.waitForFunction((s) => { try { return sessionId === s && inputLive(); } catch (_) { return false; } }, s, { timeout: 30000 }).then(() => true, () => false);
  };
  const typed = async (k) => page.evaluate((k) => { const b = window.__term.buffer.active; let n = 0; for (let i = 0; i < b.length; i++) if (b.getLine(i).translateToString(true).includes(k)) n++; return n; }, k);
  const three = /^3 characters may not have been delivered$/;
  // (1) Undelivered in A.
  await typeKeys('echo QQ1\r');
  await page.waitForTimeout(2000);
  await page.evaluate(() => { window.__dropInner.add('data'); window.__dropTerm = true; });
  await typeKeys('zq7');
  await page.waitForTimeout(500);
  // Its new process's offer held back past the page's wait for it (as n): a
  // restarted machine that carries its input would have them typed (d), so
  // only an unknown process leaves them undelivered.
  await page.evaluate(() => { window.__dropInSet = new Set(['webrtc_offer', 'host_info']); window.__dropInUntil = Date.now() + 18000; });
  try { execSync(`${BIN} restart ${A}`, { stdio: 'ignore', timeout: 20000 }); } catch (_) {}
  await page.waitForFunction(() => window.__td.log.some((x) => x.k === 'ws-in' && x.type === 'agent_online'), null, { timeout: 30000 }).catch(() => {});
  await page.evaluate(() => { window.__dropInner.clear(); window.__dropTerm = false; });
  await page.waitForTimeout(17000); // the wait for its offer, then the note
  const inA = await state(page);
  const toB = await switchTo(B, BP);
  await page.waitForTimeout(2000);
  const onB = await state(page);
  // Send, if B shows it: it must type nothing of A's.
  await page.evaluate(() => { const b = document.getElementById('held-send'); if (b && !b.hidden && !document.getElementById('held-chip').hidden) b.click(); });
  await page.waitForTimeout(3000);
  const zq7OnB = await typed('zq7');
  // (2) Held for B, its socket down, when the person switches to A.
  await page.evaluate(() => { window.__wsBlockUntil = Date.now() + 60000; try { ws.close(); } catch (_) {} });
  await page.waitForTimeout(1500);
  await typeKeys('zr5');
  await page.waitForTimeout(500);
  const heldOnB = await state(page);
  await page.evaluate(() => { window.__wsBlockUntil = 0; });
  const toA = await switchTo(A, AP);
  await page.waitForTimeout(2000);
  const backA = await state(page);
  const zr5OnA = await typed('zr5');
  const toB2 = await switchTo(B, BP);
  await page.waitForTimeout(2000);
  const backB = await state(page);
  const r = { once: 1, tail: [] };
  const ok = ready && !!B && toB && toA && toB2 && three.test(inA.chip) &&
    onB.undelivered === 0 && !/delivered/.test(onB.chip) && zq7OnB === 0 &&
    /typed, waiting for it to connect/.test(heldOnB.chip) && three.test(backA.chip) && zr5OnA === 0 && three.test(backB.chip);
  report('q: a switch keeps what was typed for each session', ok, r, backB,
    ` | in A "${inA.chip}" | on B "${onB.chip}", Send typed A's keys ${zq7OnB}x (want 0) | held on B "${heldOnB.chip}" | back in A "${backA.chip}", B's keys typed there ${zr5OnA}x (want 0) | back in B "${backB.chip}" | switched ${toB}/${toA}/${toB2}`);
  await ctx.close();
}

const only = process.env.CASES || 'a,b,c,d,e,f,g,h,i,k';
const CASES = { a: caseA, b: caseB, c: caseC, d: caseD, e: caseE, f: caseF, g: caseG, h: caseH, i: caseI, j: () => chipCount(true), k: () => chipCount(false), l: caseL, m: caseM, n: caseN, o: caseO, p: caseP, q: caseQ };
for (const [k, run] of Object.entries(CASES)) if (only.includes(k)) { nextPhone(); await run(); }
await browser.close();
process.exit(missed ? 1 : 0);
