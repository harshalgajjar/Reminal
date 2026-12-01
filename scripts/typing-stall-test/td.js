// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// typediag-init.js: an init script (Playwright addInitScript / CDP
// Page.addScriptToEvaluateOnNewDocument) for the deployed, unmodified viewer
// page. It records what the Typing debug readout (Settings, Typing debug)
// would show, without changing what the
// page does. Only times, paths, lengths, message types and sequence numbers
// are recorded, never content (no typed or drawn text, no keys).
//
//   await ctx.addInitScript({ path: '<this file>' });
//   ... type ...
//   const log = await page.evaluate(() => window.__td.dump());   // JSON string
//   const now = await page.evaluate(() => window.__td.state());  // the page's counters now
//
// Records, each { t (ms since page start), k (kind), ... }:
//   ws-new / ws-open / ws-close {code} / ws-error             the relay socket's life (id: which socket)
//   ws-out {len, type, seq, buf}                              a frame sent; buf = bufferedAmount after
//   ws-in  {len, type, seq}                                   a frame received (type/inner and seq/ctr if JSON)
//   dc-new {label} / dc-open / dc-close                       a WebRTC data channel's life
//   dc-out {label, len, n, buf} / dc-in {label, len, seq}     its traffic (n / seq from the term channel's JSON)
//   pc-state {conn, ice}                                      the peer connection's states as they change
//   pc-pair {local, remote}                                   the selected candidate types (host/srflx/relay), every 5 s
//   ev {type, inputType, keyCode, len}                        the hidden input field's events
//   st {...}                                                  the page's own counters, when any of them changes (sampled every 100 ms)
(() => {
  if (window.__td) return;
  const T0 = performance.now();
  const MAX = 200000;
  const log = [];
  const rec = (k, o) => { log.push({ t: Math.round(performance.now() - T0), k, ...(o || {}) }); if (log.length > MAX) log.splice(0, log.length - MAX); };
  const len = (d) => (typeof d === 'string' ? d.length : d && (d.byteLength ?? d.size ?? d.length)) || 0;
  // The protocol's own fields only: a frame's type (or a sealed frame's inner
  // type and counter) and seq; never data.
  const meta = (d) => {
    if (typeof d !== 'string' || d.length > 4000000 || d[0] !== '{') return {};
    try {
      const m = JSON.parse(d);
      const o = {};
      if (typeof m.type === 'string') o.type = m.type;
      if (typeof m.inner === 'string') o.inner = m.inner;
      if (typeof m.seq === 'number') o.seq = m.seq;
      if (typeof m.ctr === 'number') o.ctr = m.ctr;
      if (typeof m.n === 'number') o.n = m.n;
      if (typeof m.s === 'number') o.s = m.s;
      return o;
    } catch (_) { return {}; }
  };

  // The relay socket.
  const WS = window.WebSocket;
  let wsId = 0;
  class TDWebSocket extends WS {
    constructor(...a) {
      super(...a);
      const id = ++wsId;
      this.__tdId = id;
      rec('ws-new', { id });
      this.addEventListener('open', () => rec('ws-open', { id }));
      this.addEventListener('close', (e) => rec('ws-close', { id, code: e.code }));
      this.addEventListener('error', () => rec('ws-error', { id }));
      this.addEventListener('message', (e) => rec('ws-in', { id, len: len(e.data), ...meta(e.data) }));
    }
    send(d) {
      const r = super.send(d);
      rec('ws-out', { id: this.__tdId, len: len(d), ...meta(d), buf: this.bufferedAmount });
      return r;
    }
  }
  window.WebSocket = TDWebSocket;

  // WebRTC: every channel, the page's own and the peer's.
  const dcSeen = new WeakSet();
  const watchDC = (ch) => {
    if (!ch || dcSeen.has(ch)) return;
    dcSeen.add(ch);
    rec('dc-new', { label: ch.label });
    ch.addEventListener('open', () => rec('dc-open', { label: ch.label }));
    ch.addEventListener('close', () => rec('dc-close', { label: ch.label }));
    ch.addEventListener('message', (e) => {
      const o = { label: ch.label, len: len(e.data) };
      if (ch.label === 'term') Object.assign(o, meta(typeof e.data === 'string' ? e.data : ''));
      rec('dc-in', o);
    });
  };
  const dcSend = RTCDataChannel.prototype.send;
  RTCDataChannel.prototype.send = function (d) {
    watchDC(this);
    const r = dcSend.call(this, d);
    const o = { label: this.label, len: len(d), buf: this.bufferedAmount };
    if (this.label === 'term') Object.assign(o, meta(d));
    rec('dc-out', o);
    return r;
  };
  const PC = window.RTCPeerConnection;
  if (PC) {
    class TDPeer extends PC {
      constructor(...a) {
        super(...a);
        rec('pc-new');
        const states = () => rec('pc-state', { conn: this.connectionState, ice: this.iceConnectionState });
        this.addEventListener('connectionstatechange', states);
        this.addEventListener('iceconnectionstatechange', states);
        this.addEventListener('datachannel', (e) => watchDC(e.channel));
        // Which way it goes: host (same network), srflx (through NAT), relay (TURN).
        const iv = setInterval(async () => {
          if (this.connectionState === 'closed') { clearInterval(iv); return; }
          try {
            const st = await this.getStats();
            let pair = null; const c = {};
            st.forEach((r) => { if (r.type === 'candidate-pair' && r.nominated && r.state === 'succeeded') pair = r; if (r.type === 'local-candidate' || r.type === 'remote-candidate') c[r.id] = r.candidateType; });
            if (pair) rec('pc-pair', { local: c[pair.localCandidateId], remote: c[pair.remoteCandidateId], rtt: pair.currentRoundTripTime });
          } catch (_) {}
        }, 5000);
      }
      createDataChannel(...a) { const ch = super.createDataChannel(...a); watchDC(ch); return ch; }
    }
    window.RTCPeerConnection = TDPeer;
  }

  // The hidden input field's events: kind and length only.
  const onEv = (e) => {
    const tg = e.target;
    if (!tg || !tg.classList || !tg.classList.contains('xterm-helper-textarea')) return;
    rec('ev', { type: e.type, inputType: e.inputType || '', keyCode: e.keyCode || 0, len: (e.data || '').length });
  };
  for (const k of ['keydown', 'beforeinput', 'input', 'compositionstart', 'compositionupdate', 'compositionend']) document.addEventListener(k, onEv, true);

  // The page's own counters (its top-level script variables, read by name
  // when they exist; any missing reads as undefined).
  const read = (f) => { try { return f(); } catch (_) { return undefined; } };
  /* eslint-disable no-undef */
  const state = () => ({
    lastSeq: read(() => lastSeq), termSeq: read(() => termSeq), wsDataStarted: read(() => wsDataStarted),
    termN: read(() => termN), termLive: read(() => termLive), stream: read(() => (sealState ? sealState.stream : null)),
    rtcTerm: read(() => (rtcTerm ? rtcTerm.readyState : null)),
    live: read(() => inputLive()), held: read(() => heldInput.length), unechoed: read(() => unechoed),
    owed: read(() => awaitingSnapshotUntil > Date.now()), gathering: read(() => !!snapAsm),
    agentLive: read(() => agentLive), authed: read(() => authed), key: read(() => !!cryptoKey),
    wsState: read(() => (ws ? ws.readyState : null)), wsBuf: read(() => (ws ? ws.bufferedAmount : null)),
  });
  /* eslint-enable no-undef */
  let lastState = '';
  setInterval(() => {
    const s = state();
    const j = JSON.stringify(s);
    if (j !== lastState) { lastState = j; rec('st', s); }
  }, 100);

  window.__td = { log, state, dump: () => JSON.stringify(log), since: (t) => log.filter((r) => r.t >= t) };
})();
