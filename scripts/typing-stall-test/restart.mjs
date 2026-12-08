// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// An agent hot restart within 15 s of typing: after the page reconnects and
// the direct channel opens again, nothing typed before is typed a second time.
// CASES=during: a line typed while the session moves to the new process runs
// whole and once (the process hands its input over: restart_term.go).
import { chromium, devices } from 'playwright';
const url = process.env.URL, label = process.env.LABEL, BIN = process.env.BIN;
const browser = await chromium.launch({ args: ['--disable-background-timer-throttling', '--disable-renderer-backgrounding'] });
const ctx = await browser.newContext({ ...devices['Pixel 7'] });
await ctx.addInitScript({ path: '/e2e/td.js' });
const page = await ctx.newPage();
await page.goto(url);
await page.waitForFunction(() => window.__term && (() => { const b = window.__term.buffer.active; for (let i = 0; i < b.length; i++) if (b.getLine(i).translateToString(true).trim()) return true; return false; })(), null, { timeout: 60000 });
await page.getByText('Skip', { exact: true }).click({ timeout: 2000 }).catch(() => {});
await page.waitForFunction(() => { try { return rtcTerm && rtcTerm.readyState === 'open'; } catch (_) { return false; } }, null, { timeout: 20000 }).catch(() => {});
await page.waitForTimeout(2000);
const keys = (s) => page.evaluate(async (s) => { for (const c of s) { window.__term.input(c, true); await new Promise((r) => setTimeout(r, 30)); } }, s);
if (process.env.CASES === 'during') {
  // Typed while the session moves to the new process: keys sent as the old
  // process stops reading, while no process is on the relay, and before the
  // page's handshake with the new one. The line has to run whole, once.
  const word = 'RK' + 'abcdefghijklmnopqrstuvwxyz0123456789'.repeat(2) + 'Z';
  await keys(BIN + ' restart\r');
  await keys('echo ' + word + '\r');
  await page.waitForTimeout(25000);
  const r = await page.evaluate((word) => {
    const b = window.__term.buffer.active, rows = [];
    // Logical lines: a wrapped row goes on the line before it.
    for (let i = 0; i < b.length; i++) { const l = b.getLine(i), s = l.translateToString(true); if (l.isWrapped && rows.length) rows[rows.length - 1] += s; else rows.push(s); }
    for (let i = 0; i < rows.length; i++) rows[i] = rows[i].trimEnd();
    const L = window.__td.log;
    return { whole: rows.filter((x) => x === word).length, near: rows.filter((x) => x !== word && /RK[0-9]*[a-z]/.test(x) && !x.includes('echo')).slice(0, 3), // output only: the command's own line is redrawn by the shell as the session moves, and a lost key fails whole; a piece of the word has a lowercase letter, a session id (RKD99N9A in "Asked reminal ... session RKD99N9A") has none
      agentEvents: L.filter((x) => x.k === 'ws-in' && /agent_(on|off)line/.test(x.type || '')).map((x) => x.type).join(','),
      handshakes: L.filter((x) => x.k === 'ws-out' && /kex_init|owner_init|pake/.test(x.type || '')).length,
      undelivered: (() => { try { return undeliveredHere().reduce((n, g) => n + g.unconf.length, 0); } catch (_) { return -1; } })(),
      tail: rows.filter((x) => x).slice(-6),
      trace: L.filter((x) => (x.k === "ws-out" && (/data|term_link|term_ack/.test(x.inner || x.type || "") || /kex_init|pake/.test(x.type || ""))) || (x.k === "dc-out" && x.label === "term") || (x.k === "ws-in" && (/term_ack|term_link/.test(x.inner || "") || /agent_|auth_ok|pake_resp|kex/.test(x.type || ""))) || x.k === "ws-new" || x.k === "ws-close" || (x.k === "dc-open" && x.label === "term")).map((x) => Math.round(x.t) + " " + x.k + " " + (x.inner || x.type || x.label || "") + (x.seq !== undefined ? " s" + x.seq : "") + (x.n !== undefined ? " n" + x.n : "")).slice(-160) };
  }, word);
  const restarted = /agent_online/.test(r.agentEvents) && r.handshakes >= 2;
  // OLDPAGE=1: a page from before restarts carried input over. It takes the
  // next process as another one, so what it held may not run, but it must be
  // said undelivered, never dropped unsaid, and never typed twice.
  const ok = restarted && (process.env.OLDPAGE ? r.whole === 1 || (r.whole === 0 && r.undelivered > 0) : r.whole === 1 && r.near.length === 0);
  console.log(`${label} | keys typed during a hot restart | the line ran whole ${r.whole}x (want 1) ${process.env.OLDPAGE ? '(page from before: lost keys must be said undelivered) ' : ''}${ok ? 'OK' : !restarted ? 'NO RESTART SEEN' : r.whole > 1 ? 'TYPED TWICE' : r.undelivered > 0 ? 'KEYS LOST, SAID' : 'KEYS LOST UNSAID'} | broken copies ${JSON.stringify(r.near)} | pieces said undelivered ${r.undelivered} | agent events ${r.agentEvents || '-'} | handshakes ${r.handshakes}`);
  if (!ok) console.log('     the screen ended: ' + JSON.stringify(r.tail)); if (!ok && process.env.TRACE) console.log(r.trace.join('\n'));
  await browser.close();
  process.exit(ok ? 0 : 1);
}
await keys('echo QX7\r');
await page.waitForTimeout(800);
await keys(BIN + ' restart\r');
// The restart, the page's reconnect, the channel opening again.
await page.waitForTimeout(25000);
const r = await page.evaluate(() => {
  const b = window.__term.buffer.active, rows = [];
  for (let i = 0; i < b.length; i++) rows.push(b.getLine(i).translateToString(true).trimEnd());
  const L = window.__td.log;
  return { printed: rows.filter((x) => x === 'QX7').length, restarts: rows.filter((x) => /restart\s*$/.test(x) && x.includes(' restart')).length,
    wsNew: L.filter((x) => x.k === 'ws-new').length, termOpens: L.filter((x) => x.k === 'dc-open' && x.label === 'term').length,
    resent: L.filter((x) => x.k === 'dc-out' && x.label === 'term').length, tail: rows.filter((x) => x).slice(-5),
    agentEvents: L.filter((x) => x.k === 'ws-in' && /agent_(on|off)line/.test(x.type || '')).map((x) => x.type).join(','),
    handshakes: L.filter((x) => x.k === 'ws-out' && /kex_init|owner_init|pake/.test(x.type || '')).length, streams: [...new Set(L.filter((x) => x.k === 'st').map((x) => x.stream))].join(',') };
});
// The restart must be real: the page saw the agent come back and did its
// handshake again (a hot restart keeps the pid, so that is no proof).
const restarted = /agent_online/.test(r.agentEvents) && r.handshakes >= 2;
const ok = r.printed === 1 && restarted;
console.log(`${label} | hot restart within 15 s of typing | "echo QX7" ran ${r.printed}x (want 1) ${ok ? 'OK' : !restarted ? 'NO RESTART SEEN' : 'TYPED TWICE'} | restart lines ${r.restarts} | sockets ${r.wsNew} | term opens ${r.termOpens} | channel pieces out ${r.resent} | agent events ${r.agentEvents || '-'} | handshakes ${r.handshakes} | streams seen ${r.streams}`);
if (!ok) console.log('     the screen ended: ' + JSON.stringify(r.tail));
await browser.close();
process.exit(ok ? 0 : 1);
