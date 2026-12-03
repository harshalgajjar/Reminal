// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// Typing while the relay's socket freezes (and, in the second case, the
// direct channel closes now and then too). The bars: no key over 1 s while
// a path works, every key received by the shell once and in order (a cat
// into a file, read after: the screen's own count is said beside it, for a
// drawing fault), nothing the shell got offered again by the chip, and no
// socket the page closes itself.
import { chromium, devices } from 'playwright';
const url = process.env.URL, label = process.env.LABEL;
const browser = await chromium.launch({ args: ['--disable-background-timer-throttling', '--disable-renderer-backgrounding'] });
const TEXT = 'abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ!%+,-./:=?@^_{}~;abcdefghijklmnopqrstuvwxyz'.slice(0, Number(process.env.KEYS || 90));
let missed = 0;  // cases that missed a bar: the run fails
async function run(name, query, flap, replace) {
  const ctx = await browser.newContext({ ...devices['Pixel 7'] });
  await ctx.addInitScript({ path: '/e2e/td.js' });
  const page = await ctx.newPage();
  await page.goto(query ? url.replace('?', '?' + query + '&') : url);
  await page.waitForFunction(() => window.__term && (() => { const b = window.__term.buffer.active; for (let i = 0; i < b.length; i++) if (b.getLine(i).translateToString(true).trim()) return true; return false; })(), null, { timeout: 60000 });
  await page.getByText('Skip', { exact: true }).click({ timeout: 2000 }).catch(() => {});
  await page.waitForTimeout(4000);
  if (replace) {
    // The machine has shown it numbers input (the channel opened); then the
    // channel goes, and stays gone: the relay socket is the only path.
    await page.waitForFunction(() => { try { return rtcTerm && rtcTerm.readyState === 'open'; } catch (_) { return false; } }, null, { timeout: 20000 }).catch(() => {});
    await page.evaluate(() => { try { retryWebRTC('rig', 600000); } catch (_) {} window.RTCPeerConnection = undefined; window.webkitRTCPeerConnection = undefined; });
    await page.waitForTimeout(500);
  }
  await page.evaluate(() => { const t = window.__term; t.input('\x15', true); t.input('c', true); t.input('l', true); t.input('e', true); t.input('a', true); t.input('r', true); t.input('\r', true); });
  await page.waitForTimeout(1500);
  if (replace) {
    // Something confirmed first: the socket dies in the middle of typing,
    // not before anything of this stream came back.
    await page.evaluate(() => { const t = window.__term; for (const c of 'echo RDY7\r') t.input(c, true); });
    await page.waitForFunction(() => { const b = window.__term.buffer.active; for (let i = 0; i < b.length; i++) if (b.getLine(i).translateToString(true).trim() === 'RDY7') return true; return false; }, null, { timeout: 30000 }).catch(() => {});
    await page.evaluate(() => { const t = window.__term; t.input('\x15', true); });
    await page.waitForTimeout(300);
  }
  // What the shell receives is what is judged, not what the screen shows: the
  // keys go to a cat into a file (the session runs here, in this container),
  // and the file is read after a Return and an end of input. A screen can draw
  // a received key wrongly (a key typed ahead while a command runs is echoed
  // where the shell then draws its prompt after it, and the line's wrap paints
  // over one), which is no key lost. The command is typed at a person's pace:
  // the page drops an exact repeat inside 5 ms (only a script types one), and
  // a name with a doubled letter would lose one.
  const got = '/tmp/typed-' + Math.random().toString(36).slice(2, 10);
  await page.evaluate(async (cmd) => { const t = window.__term; for (const c of cmd) { t.input(c, true); await new Promise((res) => setTimeout(res, 30)); } }, 'cat > ' + got + '\r');
  await page.waitForTimeout(1500);
  const wsBefore = await page.evaluate(() => window.__td.log.filter((x) => x.k === 'ws-new').length);
  const r = await page.evaluate(async ({ TEXT, flap }) => {
    const t = window.__term, sent = [], seen = [];
    let typed = '';
    const screen = () => { const b = t.buffer.active; let s = ''; for (let y = 0; y < b.length; y++) { const l = b.getLine(y); if (l) s += l.translateToString(true); } return s; };
    const look = () => { const line = screen(); const at = performance.now(); for (let k = typed.length; k > 0; k--) { if (seen[k - 1] != null) break; if (line.includes(typed.slice(0, k))) { for (let i = 0; i < k; i++) if (seen[i] == null) seen[i] = at; break; } } };
    t.onWriteParsed(look);
    let flaps = 0;
    for (let i = 0; i < TEXT.length; i++) {
      if (flap && i % 15 === 7) { try { retryWebRTC('flap', 0); flaps++; } catch (_) {} }
      sent.push(performance.now()); typed += TEXT[i]; t.input(TEXT[i], true);
      await new Promise((res) => setTimeout(res, 110));
    }
    await new Promise((res) => setTimeout(res, 12000));
    look();
    const s = screen();
    const rows = []; { const b = t.buffer.active; for (let y = 0; y < b.length; y++) { const l = b.getLine(y); if (l) rows.push(l.translateToString(true)); } }
    return { lat: sent.map((x, i) => (seen[i] == null ? null : seen[i] - x)), flaps, once: s.split(TEXT).length - 1, screen: s, tail: rows.filter((x) => x.trim()).slice(-8) };
  }, { TEXT, flap });
  // The line ended and the input closed: the cat writes what the shell got.
  await page.evaluate(async () => { const t = window.__term; t.input('\r', true); await new Promise((res) => setTimeout(res, 30)); t.input('\x04', true); });
  // Up to 30 s: a key held past a gap on the machine waits for the piece
  // before it, which a freezing socket can hold for seconds.
  const fs = await import('node:fs');
  let received = '';
  for (let i = 0; i < 120 && !received; i++) {
    await page.waitForTimeout(250);
    try { received = fs.readFileSync(got, 'utf8'); } catch (_) {}
  }
  if (!received) {
    let there = '';
    try { there = fs.readdirSync('/tmp').filter((f) => f.startsWith('typed-')).join(', '); } catch (_) {}
    console.log(`     nothing came to ${got} (typed files here: ${there || 'none'})`);
  }
  received = received.replace(/\r?\n$/, '');
  // once: what the shell received is exactly the keys, once and in order; the
  // screen's own count is said beside it, for a drawing fault.
  r.screenOnce = r.once;
  r.once = received === TEXT ? 1 : received.split(TEXT).length - 1;
  r.received = received;
  const td = await page.evaluate((n) => { const L = window.__td.log; const closes = L.filter((x) => x.k === 'ws-close'); return { wsNew: L.filter((x) => x.k === 'ws-new').length - n, closes: closes.map((x) => x.code).join(','), termOpens: L.filter((x) => x.k === 'dc-open' && x.label === 'term').length }; }, wsBefore);
  const ok = r.lat.filter((x) => x != null).sort((a, b) => a - b);
  const q = (p) => (ok.length ? Math.round(ok[Math.min(ok.length - 1, Math.floor(p * ok.length))]) : -1);
  console.log(`${label} | ${name.padEnd(38)} | shell got them once in order: ${r.once === 1 ? 'yes' : 'NO (' + r.once + ')'}${r.screenOnce === 1 ? '' : ' (screen: ' + r.screenOnce + ')'} | p50 ${q(0.5)} p90 ${q(0.9)} max ${q(1)} ms | keys >1s ${r.lat.filter((x) => x == null || x > 1000).length}/${TEXT.length} | sockets opened ${td.wsNew} (closes ${td.closes || '-'}) | term opens ${td.termOpens}${flap ? ' | channel closed ' + r.flaps + 'x' : ''}`);
  if (r.once !== 1 || r.screenOnce !== 1) console.log('     the shell got: ' + JSON.stringify(r.received) + ' | the screen ended: ' + JSON.stringify(r.tail));
  // The bars: every key once and in order, always; with the direct channel
  // healthy, no key over 1 s and no socket opened anew.
  const over = r.lat.filter((x) => x == null || x > 1000).length;
  // A socket that died holding keys: they are on screen once and in order
  // (sent again on the same machine process), or the ones missing are
  // exactly what the chip holds as undelivered, nothing typed twice.
  let kept = '';
  if (replace && r.once !== 1) {
    const u = await page.evaluate(() => { try { return { text: typedLedger().undelivered.map((p) => p.text).join(''), chip: !document.getElementById('held-chip').hidden }; } catch (_) { return { text: '', chip: false }; } });
    // The keys the shell did not get are one run of what was typed, the
    // rest once and in order around it, and that run is among what the chip
    // holds (which may hold more: keys it cannot tell were typed).
    let gap = null;
    for (let i = 0; i < TEXT.length && !gap; i++) for (let j = TEXT.length; j > i && !gap; j--) {
      const seen = TEXT.slice(0, i) + TEXT.slice(j);
      if (r.received === seen && u.text.includes(TEXT.slice(i, j))) gap = TEXT.slice(i, j);
    }
    if (gap && u.chip) { r.once = 1; kept = ` | ${gap.length} keys not delivered, held in the chip (the rest once, in order)`; }
  }
  if (kept) console.log('     ' + kept.slice(3));
  if (r.once !== 1 || (!query && !flap && !replace && (over || td.wsNew))) missed++;
  // And nothing the shell got is offered again: with every key received,
  // the chip holds none as "may not have been delivered" (Send would type
  // them twice). The page knows what was typed from the machine's acks.
  if (r.once === 1 && r.received === TEXT) {
    const offered = await page.evaluate(() => { try { return undeliveredChars(); } catch (_) { return -1; } });
    if (offered !== 0) { missed++; console.log(`     the shell got every key, yet the chip offers ${offered} characters to send again`); }
  }
  if (r.once !== 1 && replace) console.log('     orphans: ' + JSON.stringify(await page.evaluate(() => { try { return { ledger: typedLedger().undelivered.map((p) => p.text).join(''), chip: document.getElementById('held-chip').hidden ? '' : document.getElementById('held-chip-text').textContent, groups: liveOrphans.map((g) => ({ state: g.state, unconf: g.unconf.length, n: g.pieces.map((p) => p.n).join(','), inAt: g.st.inAt, at: g.pieces.map((p) => p.at - (g.st.inAt || 0)).join(',') })) }; } catch (e) { return String(e); } })));
  await ctx.close();
}
// The undelivered chip (stage1b): a run the page could not send again (it
// began at the stream's piece 1) is put in the ledger as a lost socket would;
// the chip says how many characters, never which, and Send types them once.
// A page-level check: the network path into it is the replace case.
async function chip() {
  const ctx = await browser.newContext({ ...devices['Pixel 7'] });
  const page = await ctx.newPage();
  await page.goto(url);
  await page.waitForFunction(() => window.__term && window.__term.buffer.active.getLine(0).translateToString(true).trim(), null, { timeout: 60000 });
  await page.getByText('Skip', { exact: true }).click({ timeout: 2000 }).catch(() => {});
  await page.waitForTimeout(3000);
  await page.evaluate(() => { const t = window.__term; t.input('\x15', true); for (const c of 'echo ') t.input(c, true); });
  await page.waitForTimeout(800);
  const shown = await page.evaluate(() => {
    liveOrphans.push({ st: {}, sid: sessionId, pieces: [], unconf: [{ n: 1, at: Date.now(), plain: btoa('zq9') }], at: Date.now(), state: 'undelivered' });
    typedLedgerChanged();
    const c = document.getElementById('held-chip');
    return { hidden: c.hidden, text: document.getElementById('held-chip-text').textContent, send: !document.getElementById('held-send').hidden, ledger: typedLedger().undelivered.length };
  });
  await page.click('#held-send');
  await page.waitForTimeout(800);
  await page.evaluate(() => window.__term.input('\r', true));
  await page.waitForTimeout(1200);
  const after = await page.evaluate(() => { const b = window.__term.buffer.active; const rows = []; for (let i = 0; i < b.length; i++) rows.push(b.getLine(i).translateToString(true).trim()); return { tail: rows.filter((x) => x).slice(-4), sent: window.__td ? window.__td.log.filter((x) => x.k === 'ws-out' && /data/.test((x.type || '') + (x.inner || ''))).length : -1, printed: rows.filter((x) => x === 'zq9').length, hidden: document.getElementById('held-chip').hidden, left: typedLedger().undelivered.length }; });
  const ok = !shown.hidden && shown.send && /^3 characters (typed may not have reached the session|not delivered|may not have been delivered)$/.test(shown.text) && !shown.text.includes('zq9') && after.printed === 1 && after.hidden && after.left === 0;
  console.log(`${label} | undelivered chip | chip ${shown.hidden ? 'hidden' : 'shown'}: "${shown.text}", Send ${shown.send ? 'shown' : 'hidden'} | after Send: typed ${after.printed}x (want 1), chip ${after.hidden ? 'gone' : 'still shown'}, ledger ${after.left} left | ${ok ? 'OK' : 'FAIL'}`);
  if (!ok) missed++;
  if (!ok) console.log('     screen: ' + JSON.stringify(after.tail));
  await ctx.close();
}
// The send path never drops a key (stage 1c), page-level checks:
// late: keys held past the hold limit while not connected are not discarded
// but kept as undelivered (the chip), and Send types them once;
// rehold: a key whose frame did not go out (its socket or handshake changed
// while it was sealed) is held again and goes once, not counted as sent.
async function sendPath(kind) {
  const ctx = await browser.newContext({ ...devices['Pixel 7'] });
  const page = await ctx.newPage();
  await page.goto(url);
  await page.waitForFunction(() => window.__term && window.__term.buffer.active.getLine(0).translateToString(true).trim(), null, { timeout: 60000 });
  await page.getByText('Skip', { exact: true }).click({ timeout: 2000 }).catch(() => {});
  await page.waitForTimeout(3000);
  await page.evaluate(() => { const t = window.__term; t.input('\x15', true); for (const c of 'echo ') t.input(c, true); });
  await page.waitForTimeout(800);
  let mid = '';
  if (kind === 'late') {
    mid = await page.evaluate(() => {
      holdInput('lt5', 1e9); heldSince = Date.now() - INPUT_HOLD_MS - 5000;
      flushHeldInput();
      return JSON.stringify({ chip: document.getElementById('held-chip-text').textContent, undelivered: typedLedger().undelivered.length });
    });
    await page.waitForTimeout(800);
    await page.click('#held-send', { timeout: 3000 }).catch(() => {});
  } else {
    mid = await page.evaluate(async () => {
      const realSend = send; let refused = 0;
      send = async (m) => { if (m.type === 'data' && !refused) { refused++; return false; } return realSend(m); };
      for (const c of 'rh7') sendInput(c);
      await new Promise((r) => setTimeout(r, 800));
      send = realSend;
      return JSON.stringify({ refused, held: heldInput.length });
    });
  }
  await page.waitForTimeout(1000);
  await page.evaluate(() => window.__term.input('\r', true));
  await page.waitForTimeout(1500);
  const want = kind === 'late' ? 'lt5' : 'rh7';
  const after = await page.evaluate((w) => { const b = window.__term.buffer.active; const rows = []; for (let i = 0; i < b.length; i++) rows.push(b.getLine(i).translateToString(true).trim()); return { printed: rows.filter((x) => x === w).length, tail: rows.filter((x) => x).slice(-3), left: typedLedger().undelivered.length, held: heldInput.length }; }, want);
  const ok = after.printed === 1 && after.left === 0 && after.held === 0;
  if (!ok) missed++;
  console.log(`${label} | send path: ${kind} | midway ${mid} | "${want}" printed ${after.printed}x (want 1), undelivered left ${after.left}, held ${after.held} | ${ok ? 'OK' : 'FAIL'}`);
  if (!ok) console.log('     screen: ' + JSON.stringify(after.tail));
  await ctx.close();
}
// Orphans of a lost socket (page-level checks, against a live session; the
// injected group is what liveLost leaves):
// order: once they are sent again on the relay, the next key goes on the
// relay alone (no channel copy), and the one after it on the channel again;
// the line typed stays in order.
// scope: they are never sent again for a handshake that did not show its
// machine numbers input, nor to another machine process (a stream number
// not past theirs): kept as undelivered.
async function orphans(kind) {
  const ctx = await browser.newContext({ ...devices['Pixel 7'] });
  await ctx.addInitScript({ path: '/e2e/td.js' });
  const page = await ctx.newPage();
  await page.goto(url);
  await page.waitForFunction(() => window.__term && window.__term.buffer.active.getLine(0).translateToString(true).trim(), null, { timeout: 60000 });
  await page.getByText('Skip', { exact: true }).click({ timeout: 2000 }).catch(() => {});
  await page.waitForFunction(() => { try { return rtcTerm && rtcTerm.readyState === 'open'; } catch (_) { return false; } }, null, { timeout: 20000 }).catch(() => {});
  await page.waitForTimeout(1500);
  await page.evaluate(() => { const t = window.__term; t.input('\x15', true); for (const c of 'echo ') t.input(c, true); });
  await page.waitForTimeout(800);
  let ok = false, line = '';
  if (kind === 'order') {
    const r = await page.evaluate(async () => {
      const fake = Object.assign({}, sealState, { stream: 0, outCtr: 0, inLast: 0, numbers: true, termCh: rtcTerm, termSent: [] });
      const grp = { st: fake, sid: sessionId, pieces: [{ n: 5, at: Date.now(), data: '', plain: '' }], unconf: [], at: 0, state: 'pending' };
      liveOrphans.push(grp);
      liveOrphansFlush();
      const flagged = !!sealState.relayFirst, mark = window.__td.log.length;
      sendInput('o'); await new Promise((r) => setTimeout(r, 400));
      const afterFirst = window.__td.log.length;
      sendInput('k'); await new Promise((r) => setTimeout(r, 400));
      const L = window.__td.log;
      const direct = (a, b) => L.slice(a, b).filter((x) => x.k === 'dc-out' && x.label === 'term').length;
      return { flagged, firstDirect: direct(mark, afterFirst), secondDirect: direct(afterFirst, L.length), state: grp.state };
    });
    await page.evaluate(() => window.__term.input('\r', true));
    await page.waitForTimeout(1200);
    const printed = await page.evaluate(() => { const b = window.__term.buffer.active; const rows = []; for (let i = 0; i < b.length; i++) rows.push(b.getLine(i).translateToString(true).trim()); return rows.filter((x) => x === 'ok').length; });
    ok = r.flagged && r.firstDirect === 0 && r.secondDirect >= 1 && r.state === 'resent' && printed === 1;
    line = `resent and relay-first set: ${r.flagged} | next key on the channel: ${r.firstDirect} (want 0) | the key after: ${r.secondDirect} (want 1) | "ok" printed ${printed}x (want 1)`;
  } else {
    const r = await page.evaluate(() => {
      // Counts of a machine that does not ack (stage 1): the rule these test. One of a machine that acks is
      // proven by its process tag instead (stage 2), so a copy of this tab's live handshake would pass.
      const mk = (over) => ({ st: Object.assign({}, sealState, { acks: false, termEpoch: '' }, over), sid: sessionId, pieces: [{ n: 5, at: Date.now(), data: '', plain: btoa('zz') }], unconf: [{ n: 5, at: Date.now(), plain: btoa('zz') }], at: Date.now(), state: 'pending' });
      const notProven = mk({ stream: 0, inLast: 0, numbers: false, termCh: rtcTerm });
      // No direct channel under it (?p2p=0, or it never opened): no proof.
      const noChannel = mk({ stream: 0, inLast: 0, numbers: true, termCh: null });
      // Its channel closed since: the process may have restarted.
      const closedChannel = mk({ stream: 0, inLast: 0, numbers: true, termCh: { __closed: true, readyState: 'closed' } });
      // The same channel, but a stream number not past its own: refused too.
      const otherProcess = mk({ stream: sealState.stream, inLast: 0, numbers: true, termCh: rtcTerm });
      // The channel open, but nothing came on it since the loss: no proof of life.
      const silent = mk({ stream: 0, inLast: 0, numbers: true, termCh: rtcTerm }); silent.at = Date.now() + 60000;
      // A machine that acks, but another process (its tag differs): never sent again either.
      // Everything the stage-1 proof asks for holds (the channel, numbering, a stream past its own): only the tag decides.
      const otherTag = mk({ stream: 0, inLast: 0, numbers: true, termCh: rtcTerm, acks: true, termEpoch: '0000000000000000' }); otherTag.at = 0; // lost before anything came on the channel
      liveOrphans.push(notProven, noChannel, closedChannel, otherProcess, silent, otherTag);
      liveOrphansFlush();
      return { notProven: notProven.state, noChannel: noChannel.state, closedChannel: closedChannel.state, otherProcess: otherProcess.state, silent: silent.state, otherTag: otherTag.state, chip: document.getElementById('held-chip-text').textContent };
    });
    ok = [r.notProven, r.noChannel, r.closedChannel, r.otherProcess, r.silent, r.otherTag].every((s) => s === 'undelivered') && /^12 characters (typed may not|not delivered|may not have been delivered)/.test(r.chip);
    line = `never showed numbering: ${r.notProven} | no channel: ${r.noChannel} | its channel closed: ${r.closedChannel} | stream not past its own: ${r.otherProcess} | nothing on the channel since the loss: ${r.silent} | another process (tag): ${r.otherTag} | chip "${r.chip}"`;
  }
  if (!ok) missed++;
  console.log(`${label} | orphans: ${kind} | ${line} | ${ok ? 'OK' : 'FAIL'}`);
  await ctx.close();
}
// twoviewers: two tabs on one session (a phone and a laptop). Tab A's socket
// dies holding a whole line (its direct channel blocked too), the machine
// restarts, tab B reconnects first and A after it. Nothing of A's is typed
// by itself (it would land in B's count on a stream number A once had): A's
// chip holds it; and B's typing goes on intact.
async function twoViewers() {
  const { writeFileSync, rmSync } = await import('node:fs');
  const open = async (u) => {
    const ctx = await browser.newContext({ ...devices['Pixel 7'] });
    const page = await ctx.newPage();
    await page.goto(u);
    await page.waitForFunction(() => window.__term && window.__term.buffer.active.getLine(0).translateToString(true).trim(), null, { timeout: 60000 });
    await page.getByText('Skip', { exact: true }).click({ timeout: 2000 }).catch(() => {});
    await page.waitForFunction(() => { try { return rtcTerm && rtcTerm.readyState === 'open'; } catch (_) { return false; } }, null, { timeout: 20000 }).catch(() => {});
    return { ctx, page };
  };
  const keys = (p, s) => p.evaluate(async (s) => { for (const c of s) { window.__term.input(c, true); await new Promise((r) => setTimeout(r, 30)); } }, s);
  const rows = (p) => p.evaluate(() => { const b = window.__term.buffer.active; const r = []; for (let i = 0; i < b.length; i++) r.push(b.getLine(i).translateToString(true).trim()); return r; });
  const A = await open(process.env.URL_A), B = await open(url);
  await B.page.waitForTimeout(2000);
  await keys(B.page, '\x15');
  // A's socket dies holding a line: its channel sends blocked, its relay leg cut.
  await A.page.evaluate(() => { RTCDataChannel.prototype.send = function () {}; });
  writeFileSync('/tmp/cut-a', '');
  await keys(A.page, 'echo AQ7\r');
  await A.page.waitForTimeout(1500);
  // The machine restarts (from B); B reconnects first.
  await keys(B.page, process.env.BIN + ' restart\r');
  await B.page.waitForTimeout(12000);
  // Then A's leg comes back, and A reconnects after B.
  rmSync('/tmp/cut-a', { force: true });
  await A.page.waitForTimeout(12000);
  await keys(B.page, '\x15echo BQ2\r');
  await B.page.waitForTimeout(2500);
  const a = await A.page.evaluate(() => ({ chip: document.getElementById('held-chip').hidden ? '' : document.getElementById('held-chip-text').textContent }));
  const b = await rows(B.page);
  const aq = b.filter((x) => x === 'AQ7').length, bq = b.filter((x) => x === 'BQ2').length;
  const ok = aq === 0 && bq === 1 && /delivered|may not have reached/.test(a.chip);
  if (!ok) missed++;
  console.log(`${label} | twoviewers | A's lost line typed by itself: ${aq}x (want 0) | A's chip: "${a.chip}" | B's next line printed ${bq}x (want 1) | ${ok ? 'OK' : 'FAIL'}`);
  if (!ok) console.log('     B screen: ' + JSON.stringify(b.filter((x) => x).slice(-6)));
  await A.ctx.close(); await B.ctx.close();
}
const only = process.env.CASES || 'stall,flap,p2p0';
if (only.includes('stall')) await run('relay freezes, channel healthy', '', false);
if (only.includes('flap')) await run('relay freezes + channel closing', '', true);
if (only.includes('p2p0')) await run('relay freezes, ?p2p=0', 'p2p=0', false);
if (only.includes('replace')) await run('socket dies holding keys, channel gone', '', false, true);
if (only.includes('chip')) await chip();
if (only.includes('late')) await sendPath('late');
if (only.includes('order')) await orphans('order');
if (only.includes('twoviewers')) await twoViewers();
if (only.includes('scope')) await orphans('scope');
if (only.includes('rehold')) await sendPath('rehold');
await browser.close();
process.exit(missed ? 1 : 0);
