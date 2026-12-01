// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// An agent hot restart within 15 s of typing: after the page reconnects and
// the direct channel opens again, nothing typed before is typed a second time.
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
await keys('echo PIDA $(pgrep -f "reminal new" | tr "\\n" " ")\r');
await page.waitForTimeout(600);
await keys('echo QX7\r');
await page.waitForTimeout(800);
await keys(BIN + ' restart\r');
// The restart, the page's reconnect, the channel opening again.
await page.waitForTimeout(25000);
await keys('echo PIDB $(pgrep -f "reminal new" | tr "\\n" " ")\r');
await page.waitForTimeout(1500);
const r = await page.evaluate(() => {
  const b = window.__term.buffer.active, rows = [];
  for (let i = 0; i < b.length; i++) rows.push(b.getLine(i).translateToString(true).trimEnd());
  const L = window.__td.log;
  return { printed: rows.filter((x) => x === 'QX7').length, restarts: rows.filter((x) => /restart\s*$/.test(x) && x.includes(' restart')).length,
    wsNew: L.filter((x) => x.k === 'ws-new').length, termOpens: L.filter((x) => x.k === 'dc-open' && x.label === 'term').length,
    resent: L.filter((x) => x.k === 'dc-out' && x.label === 'term').length, tail: rows.filter((x) => x).slice(-5),
    pids: rows.filter((x) => /^PID[AB] /.test(x)).join(' | '), agentEvents: L.filter((x) => x.k === 'ws-in' && /agent_(on|off)line/.test(x.type || '')).map((x) => x.type).join(','),
    handshakes: L.filter((x) => x.k === 'ws-out' && /kex_init|owner_init|pake/.test(x.type || '')).length, streams: [...new Set(L.filter((x) => x.k === 'st').map((x) => x.stream))].join(',') };
});
const ok = r.printed === 1;
console.log(`${label} | hot restart within 15 s of typing | "echo QX7" ran ${r.printed}x (want 1) ${ok ? 'OK' : 'TYPED TWICE'} | restart lines ${r.restarts} | sockets ${r.wsNew} | term opens ${r.termOpens} | channel pieces out ${r.resent} | pids ${r.pids} | agent events ${r.agentEvents || '-'} | handshakes ${r.handshakes} | streams seen ${r.streams}`);
if (!ok) console.log('     the screen ended: ' + JSON.stringify(r.tail));
await browser.close();
process.exit(ok ? 0 : 1);
