// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar
//
// A session woken from sleep (wakeOwned: the Machines list's asleep row)
// says "Waking <name>", on its waking screen and in the status line, with
// no ellipsis: the waking screen's spinner already shows it goes on.
//
// The page's own functions run here, lifted from app.js; what they call that
// is not about this is a recording stand-in.
// node --test scripts/waking-words.test.mjs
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
function wakePage() {
  const title = { textContent: "" };
  const screen = { hidden: true, querySelector: (q) => (q === ".wake-title" ? title : { textContent: "" }) };
  const p = page({
    sleepingOwned: new Map([[SID, { b64: "M1", s: { id: SID, name: "build-shell", asleep: true } }]]),
    document: { getElementById: (id) => (id === "wake-screen" ? screen : null) },
    sessionId: "", switchingTo: "", heldInput: [], heldOverflow: false, WAKE_SLOW_MS: 60000, DIR_SPAWN_TIMEOUT_MS: 20000,
    wakeScreenOf: () => null, base64ToU8: (x) => x, b64URLToStd: (x) => x,
    queryDirectory: () => new Promise(() => {}), // the wake under way: what is said while it wakes
  }, ["wakeOwned", "showSleepWakeScreen", "wakeIfAsleep", "sessionLabelWeb"]);
  p.title = () => title.textContent;
  p.status = () => p.calls.filter((c) => c[0] === "setStatus").map((c) => c[1]);
  return p;
}

test("a session woken from the Machines list says \"Waking <name>\", no ellipsis, on its waking screen and its status", async () => {
  const p = wakePage();
  assert.equal(p.env.wakeIfAsleep(SID), true);
  await settle();
  assert.equal(p.title(), "Waking build-shell");
  assert.deepEqual(p.status(), ["Waking build-shell"]);
});
