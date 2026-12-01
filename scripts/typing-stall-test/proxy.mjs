// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// The viewer's leg to the relay, as from a phone on 5G: DELAY ms each way;
// every EVERY ms both directions freeze for FOR ms (the socket stays open,
// nothing moves); and per chunk a chance PM (per mille) of a 1-3 s stall.
// In order: what follows waits behind. DROP=1: during a freeze what comes is
// thrown away and the connection is cut when the freeze ends (a socket that
// died holding what was sent into it).
import net from 'node:net';
const [listen, target, delay, every = 0, dur = 0, pm = 0, drop = 0] = process.argv.slice(2).map(Number);
const freezing = (at) => { if (!every) return false; const k = Math.floor((at - t0) / every); const s = t0 + k * every + every - dur; return at >= s && at < s + dur; };
const t0 = Date.now();
const frozenUntil = (at) => { if (!every) return at; const k = Math.floor((at - t0) / every); const s = t0 + k * every + every - dur; return at >= s && at < s + dur ? s + dur : at; };
net.createServer((a) => {
  const b = net.connect(target, '127.0.0.1');
  a.setNoDelay(true); b.setNoDelay(true);
  const pipe = (from, to) => {
    const q = []; let running = false, ended = false, last = 0;
    const drain = () => {
      if (!q.length) { running = false; if (ended) to.destroy(); return; }
      running = true;
      const wait = Math.max(0, q[0].at - Date.now());
      setTimeout(() => { const e = q.shift(); if (!to.destroyed) to.write(e.d); drain(); }, wait);
    };
    from.on('data', (d) => {
      if (drop && freezing(Date.now())) { if (!from.__cut) { from.__cut = true; setTimeout(() => { a.destroy(); b.destroy(); }, Math.max(0, frozenUntil(Date.now()) - Date.now())); } return; }
      const stall = Math.random() * 1000 < pm ? 1000 + Math.random() * 2000 : 0;
      const at = Math.max(last, frozenUntil(Date.now() + delay)) + stall; last = at;
      q.push({ d, at }); if (!running) drain();
    });
    from.on('close', () => { ended = true; if (!running) to.destroy(); }); from.on('error', () => {});
  };
  pipe(a, b); pipe(b, a);
}).listen(listen, '127.0.0.1');
