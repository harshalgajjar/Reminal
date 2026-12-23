// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The viewer's leg to the relay, as from a phone on 5G: DELAY ms each way;
// every EVERY ms both directions freeze for FOR ms (the socket stays open,
// nothing moves); and per chunk a chance PM (per mille) of a 1-3 s stall.
// In order: what follows waits behind. DROP=1: during a freeze what comes is
// thrown away and the connection is cut when the freeze ends (a socket that
// died holding what was sent into it). CTL (a file path): while that file
// exists, every connection is cut and what it carried thrown away, and new
// ones are refused (the test makes one tab's socket die, at will). HOLD (a file
// path): while it exists, what the relay sends this way is kept, and when it
// goes, all of it is written at once (one burst: stage2.mjs case p).
import net from 'node:net';
import { existsSync } from 'node:fs';
const [listen, target, delay, every = 0, dur = 0, pm = 0, drop = 0] = process.argv.slice(2, 9).map(Number);
const ctl = process.argv[9] || '';
const cut = () => !!ctl && existsSync(ctl);
const holdFile = process.argv[10] || '';
const held = () => !!holdFile && existsSync(holdFile);
const freezing = (at) => { if (!every) return false; const k = Math.floor((at - t0) / every); const s = t0 + k * every + every - dur; return at >= s && at < s + dur; };
const t0 = Date.now();
const frozenUntil = (at) => { if (!every) return at; const k = Math.floor((at - t0) / every); const s = t0 + k * every + every - dur; return at >= s && at < s + dur ? s + dur : at; };
// Open connections, cut as soon as CTL appears (an idle one carries no data
// to notice it by: a machine's relay socket between its pings).
const live = new Set();
if (ctl) setInterval(() => { if (cut()) for (const [x, y] of live) { x.destroy(); y.destroy(); } }, 200);
net.createServer((a) => {
  if (cut()) { a.destroy(); return; }
  // From the loopback address the page reached (stage2.mjs: 127.0.0.N, a
  // phone per case), so the relay tells the pages of one case from another's.
  const src = /^127\./.test(a.localAddress || '') ? a.localAddress : '127.0.0.1';
  const b = net.connect({ port: target, host: '127.0.0.1', localAddress: src });
  const pair = [a, b]; live.add(pair); a.on('close', () => live.delete(pair));
  a.setNoDelay(true); b.setNoDelay(true);
  const pipe = (from, to, down) => {
    const q = []; let running = false, ended = false, last = 0, wasHeld = false;
    const drain = () => {
      // Held (down only): kept, then all of it in one write when let go.
      if (down && held()) { wasHeld = true; running = true; setTimeout(drain, 20); return; }
      if (wasHeld) { wasHeld = false; const all = Buffer.concat(q.splice(0).map((e) => e.d)); if (!to.destroyed) to.write(all); drain(); return; }
      if (!q.length) { running = false; if (ended) to.destroy(); return; }
      running = true;
      const wait = Math.max(0, q[0].at - Date.now());
      setTimeout(() => { const e = q.shift(); if (!to.destroyed) to.write(e.d); drain(); }, wait);
    };
    from.on('data', (d) => {
      if (cut()) { a.destroy(); b.destroy(); return; }
      if (drop && freezing(Date.now())) { if (!from.__cut) { from.__cut = true; setTimeout(() => { a.destroy(); b.destroy(); }, Math.max(0, frozenUntil(Date.now()) - Date.now())); } return; }
      const stall = Math.random() * 1000 < pm ? 1000 + Math.random() * 2000 : 0;
      const at = Math.max(last, frozenUntil(Date.now() + delay)) + stall; last = at;
      q.push({ d, at }); if (!running) drain();
    });
    from.on('close', () => { ended = true; if (!running) to.destroy(); }); from.on('error', () => {});
  };
  pipe(a, b, false); pipe(b, a, true);
}).listen(listen, '0.0.0.0'); // every 127.0.0.N (in the rig's container, nothing published)
