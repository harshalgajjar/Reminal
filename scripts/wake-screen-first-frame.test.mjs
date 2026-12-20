// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A session woken from sleep (wakeOwned) shows its waking screen until the
// first screen of it woken is written (flushPendingChunks' write callback),
// not until the relay first sees its machine ('connected'): the machine
// sends its screen a moment later, and the terminal showed empty for a few
// hundred ms in between. Every other end takes it down: another session
// opened (startConnect), and a cap after its dial (capWakeScreen).
//
// The page's own functions and its 'connected' case run here, lifted from
// app.js; what they call that is not about this is a recording stand-in.
// node --test scripts/wake-screen-first-frame.test.mjs
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const app = readFileSync(new URL("../internal/client/web/app.js", import.meta.url), "utf8");

function fnSrc(name) {
  let start = app.indexOf("async function " + name + "(");
  if (start < 0) start = app.indexOf("function " + name + "(");
  if (start < 0) return "";
  let i = app.indexOf("{", start), depth = 0, q = "";
  for (; i < app.length; i++) {
    const ch = app[i];
    if (q) { if (ch === "\\") i++; else if (ch === q) q = ""; continue; }
    if (ch === "/" && app[i + 1] === "/") { i = app.indexOf("\n", i); continue; }
    if (ch === "/" && app[i + 1] === "*") { i = app.indexOf("*/", i) + 1; continue; }
    if (ch === "'" || ch === '"' || ch === "`") q = ch;
    else if (ch === "{") depth++;
    else if (ch === "}" && --depth === 0) return app.slice(start, i + 1);
  }
  throw new Error(name + ": no end");
}
const caseSrc = (from, to) => {
  const a = app.indexOf(from), b = app.indexOf(to, a);
  assert.ok(a > 0 && b > a, from + " is in app.js");
  return app.slice(a, b);
};
const constNum = (name) => { const m = app.match(new RegExp("const " + name + " = (\\d+);")); return m ? Number(m[1]) : undefined; };

// A page: the state given, the named functions lifted from app.js (those this
// build has), and every other name the code reaches a stand-in that records
// its call. Timers run on a clock moved by advance().
function page(state, fns, extra = "") {
  const calls = [];
  let clock = 0;
  const timers = [];
  const store = {
    calls,
    setTimeout: (f, ms) => { const t = { at: clock + (ms || 0), f }; timers.push(t); return t; },
    clearTimeout: (t) => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); },
    ...state,
  };
  const env = new Proxy(store, {
    has: (t, k) => k in t || (typeof k === "string" && !(k in globalThis)),
    get: (t, k) => {
      if (k in t) return t[k];
      if (k === Symbol.unscopables) return undefined;
      return (...a) => { calls.push([k, ...a]); return undefined; };
    },
    set: (t, k, v) => { t[k] = v; return true; },
  });
  const src = fns.map(fnSrc).filter(Boolean).join("\n") + "\n" + extra;
  const names = fns.filter((n) => fnSrc(n)).concat(extra ? ["onMessage"] : []);
  // eslint-disable-next-line no-new-func
  const lifted = new Function("env", "with (env) {\n" + src + "\nreturn {" + names.join(",") + "};\n}")(env);
  Object.assign(store, lifted);
  return {
    env: store, calls,
    called: (n) => calls.filter((c) => c[0] === n),
    async advance(ms) {
      const end = clock + ms;
      for (;;) {
        await new Promise((r) => setImmediate(r));
        timers.sort((a, b) => a.at - b.at);
        const t = timers[0];
        if (!t || t.at > end) break;
        timers.shift(); clock = t.at; t.f();
      }
      clock = end;
    },
  };
}
const settle = async () => { for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r)); };

const SID = "K4UZRVKT";

// ---- 2. The waking screen stays until the woken session's first frame ----

function wakeEl() {
  return { hidden: true, querySelector: () => ({ textContent: "" }) };
}
const SCREEN_FNS = ["showSleepWakeScreen", "hideSleepWakeScreen", "capWakeScreen"];
const CONNECTED = "async function onMessage(msg) { const msgSock = ws; switch (msg.type) {\n" +
  caseSrc("        case 'connected':", "        case 'unparked':") + "} }";

function connectedPage({ lastSeq = 0, wakeScreenFor = SID, sessionId = SID } = {}) {
  const el = wakeEl();
  el.hidden = false; // up: wakeOwned showed it
  const p = page({
    document: { getElementById: (id) => (id === "wake-screen" ? el : { classList: { remove() {}, add() {}, contains: () => false } }) },
    sessionId, lastSeq, wakeScreenFor, wakeScreenCap: 0, agentLive: false, fatal: false,
    ws: { readyState: 1, send() {} }, WebSocket: { OPEN: 1 }, termProcWaitStart: () => false,
    ownerAttempts: new Map(), kexAttempts: new Map(), cryptoKey: null, handshakeSock: null,
  }, SCREEN_FNS, CONNECTED);
  return { p, el };
}

test("'connected' keeps a woken session's waking screen while nothing of it is drawn", async () => {
  const { p, el } = connectedPage();
  try { await p.env.onMessage({ type: "connected" }); } catch (_) { /* what follows the screen is not this test's */ }
  assert.equal(el.hidden, false, "still up: the machine is seen, its screen not yet sent");
  assert.equal(p.env.wakeScreenFor, SID);
});

test("'agent_online' on the page's old socket before the wake's dial (its last screen drawn, lastSeq > 0) keeps it too", async () => {
  const { p, el } = connectedPage({ lastSeq: 812 });
  try { await p.env.onMessage({ type: "agent_online" }); } catch (_) {}
  assert.equal(el.hidden, false, "the old process's screen is not the woken one's");
});

test("control: with no wake's screen pending, 'connected' takes the screen down at once", async () => {
  const { p, el } = connectedPage({ wakeScreenFor: "", lastSeq: 40 });
  try { await p.env.onMessage({ type: "connected" }); } catch (_) {}
  assert.equal(el.hidden, true);
});

function flushPage({ wakeScreenFor = SID, sessionId = SID } = {}) {
  const el = wakeEl();
  el.hidden = false;
  let cb = null;
  const term = {
    rows: 24,
    buffer: { active: { baseY: 0, viewportY: 0 } },
    write(data, f) { cb = f; },
    scrollLines() {}, scrollToBottom() {},
    _core: { viewport: { syncScrollArea() {} }, _renderService: { _renderRows() {} } },
  };
  const p = page({
    document: { getElementById: (id) => (id === "wake-screen" ? el : { classList: { remove() {} } }) },
    term, pendingChunks: [new Uint8Array([65])], staleScreen: false, typeDiag: null, cleanBaseY: 0, TextEncoder,
    hasWipeSignature: () => false, sessionId, wakeFrameFor: "", wakeScreenFor, wakeScreenCap: 0, heldInput: [], heldWake: "",
    wakeAwaitPrompt: false, screenSwitched: false,
  }, ["flushPendingChunks", "keepAtBottom", "drawSwitchedScreen", ...SCREEN_FNS]);
  return { p, el, written: () => cb };
}

test("the first frame's write takes the waking screen down in its callback, not before", () => {
  const { p, el, written } = flushPage();
  p.env.flushPendingChunks();
  assert.equal(el.hidden, false, "0 hides before the write lands");
  assert.ok(written(), "written");
  written()();
  assert.equal(el.hidden, true, "1 hide once it is written");
  assert.equal(p.env.wakeScreenFor, "", "its wake's screen is over");
});

test("another session's write leaves the waking screen alone", () => {
  const { p, el, written } = flushPage({ wakeScreenFor: "OTHER111" });
  p.env.flushPendingChunks();
  written()();
  assert.equal(el.hidden, false);
});

function startConnectPage(to) {
  const el = wakeEl();
  el.hidden = false;
  const p = page({
    document: { getElementById: (id) => (id === "wake-screen" ? el : null) },
    sessionInput: { value: to }, pinInput: { value: "", focus() {} }, pinTyped: false, pinForSession: "",
    sessionId: "A0000001", switchingTo: SID,
    connectGen: 0, wakeScreenFor: SID, wakeScreenCap: 0, term: { focus() {} },
    loadRistretto: () => Promise.resolve(), loadDeviceKeyPair: () => new Promise(() => {}), // the dial goes no further here
  }, ["startConnect", ...SCREEN_FNS]);
  return { p, el };
}

test("opening another session while one wakes takes its waking screen down", () => {
  const { p, el } = startConnectPage("C0000003");
  p.env.startConnect();
  assert.equal(el.hidden, true, "the other session is not under a waking screen");
  assert.equal(p.env.wakeScreenFor, "");
});

test("control: the wake's own dial keeps it", () => {
  const { p, el } = startConnectPage(SID);
  p.env.startConnect();
  assert.equal(el.hidden, false);
});

test("a woken session that never draws: its waking screen comes down by the cap after its dial", async () => {
  const el = wakeEl();
  const p = page({
    document: { getElementById: (id) => (id === "wake-screen" ? el : null) },
    sessionId: "A0000001", sleepingOwned: new Map(), wakeScreenFor: "", wakeScreenCap: 0, WAKE_SLOW_MS: 60000, DIR_SPAWN_TIMEOUT_MS: 20000,
    WAKE_SCREEN_CAP_MS: constNum("WAKE_SCREEN_CAP_MS"),
    sessionLabelWeb: () => "wh-shell", base64ToU8: (s) => s, b64URLToStd: (s) => s,
    queryDirectory: async () => ({ screen: "wh-hist 0269" }),
  }, ["wakeOwned", ...SCREEN_FNS]);
  await p.env.wakeOwned("M1", { id: SID });
  assert.equal(p.called("connectOwned").length, 1, "dialled");
  assert.equal(el.hidden, false, "up while it comes up");
  await p.advance(14000);
  assert.equal(el.hidden, false, "still up within the cap");
  await p.advance(60000);
  assert.equal(el.hidden, true, "down by the cap: never left over a terminal");
});
