// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package cloudflare

import (
	"strings"
	"testing"
)

// roomRig is the start of a script that drives a SessionRoom with stand-in
// sockets: sock(att) makes one, room(list) a room over them, and accept()
// a viewer socket request (status, and the socket the room took, if any).
const roomRig = `
globalThis.WebSocketRequestResponsePair = class { constructor() {} };
const made = [];
globalThis.WebSocketPair = class { constructor() { const c = sock({}), s = sock({}); made.push(s); this[0] = c; this[1] = s; } };
const BaseResponse = Response;
globalThis.Response = class extends BaseResponse {
  constructor(body, init) { const up = init?.status === 101; super(body, up ? { ...init, status: 200 } : init); this.up = up; }
  get code() { return this.up ? 101 : this.status; }
};
const { SessionRoom, MAX_VIEWER_SOCKETS } = await import("SRC/session.ts");
const sock = (att) => ({ att, sent: [], closed: null, readyState: WebSocket.OPEN,
  deserializeAttachment() { return this.att; }, serializeAttachment(a) { this.att = a; },
  send(m) { if (this.readyState !== WebSocket.OPEN) throw new Error("closed"); this.sent.push(m); },
  close(code) { this.readyState = WebSocket.CLOSED; this.closed = code; } });
const store = new Map([["agentAuthed", true]]);
let sockets = [];
const room = (list) => {
  sockets = list;
  const state = { setWebSocketAutoResponse() {}, getWebSockets: () => sockets.filter((s) => s.readyState === WebSocket.OPEN),
    acceptWebSocket(s) { sockets.push(s); },
    storage: { get: async (k) => store.get(k), put: async (k, v) => { if (typeof k === "object") { for (const [a, b] of Object.entries(k)) store.set(a, b); } else store.set(k, v); },
      delete: async (k) => store.delete(k), list: async ({ prefix }) => new Map([...store].filter(([k]) => k.startsWith(prefix))), getAlarm: async () => null, setAlarm: async () => {} } };
  return new SessionRoom(state, {});
};
const accept = async (r, ip = "203.0.113.9") => {
  const res = await r.fetch(new Request("https://do/ws/ABC123/viewer", { headers: { Upgrade: "websocket", "cf-connecting-ip": ip } }));
  return res.code;
};
const types = (ws) => ws.sent.map((m) => { try { return JSON.parse(m).type; } catch { return "<raw>"; } });
`

// A viewer socket says to the agent only what the Go relay would let it say
// (forwardableTypes). Nothing in the room checks a PIN, so anything else a
// viewer sends — the relay's own messages above all ("error", "connected",
// "closed"), or text that is not a message at all — goes no further.
func TestAViewerSaysToTheAgentOnlyWhatTheGoRelayForwards(t *testing.T) {
	got := runWorkerTS(t, roomRig+`
const agent = sock({ role: "agent", authed: true });
const viewer = sock({ role: "viewer", authed: true, src: "s1" });
const r = room([agent, viewer]);
for (const m of [
  { type: "error", error: "\u001b]0;owned\u0007" }, { type: "connected", count: 9 }, { type: "closed", count: 0 },
  { type: "agent_online" }, { type: "auth_ok" }, { type: "register" }, { type: "tunnel_resp", data: "x" }, {},
]) await r.webSocketMessage(viewer, JSON.stringify(m));
await r.webSocketMessage(viewer, "not json at all");
console.log("refused reached " + JSON.stringify(types(agent)));
agent.sent = [];
for (const m of [{ type: "data", data: "aGk=" }, { type: "sealed", data: "x" }, { type: "resize", cols: 80, rows: 24 }, { type: "pake_init", ex_id: "e1", data: "x" }])
  await r.webSocketMessage(viewer, JSON.stringify(m));
console.log("allowed reached " + JSON.stringify(types(agent)));
`)
	if !strings.Contains(got, `refused reached []`) {
		t.Errorf("a viewer's relay-only or unknown messages reached the agent: %s", got)
	}
	// The control: the room still forwards what a viewer does send.
	if !strings.Contains(got, `allowed reached ["data","sealed","resize","pake_init"]`) {
		t.Errorf("the room no longer forwards a viewer's real messages: %s", got)
	}
}

// placesRig adds to roomRig: open(ws) is whether a socket is still open, and
// by(src) the open viewer sockets one address tag holds.
const placesRig = roomRig + `
const S = await import("SRC/session.ts");
const open = (s) => s.readyState === WebSocket.OPEN && s.closed === null;
const viewersOpen = () => sockets.filter((s) => s.att.role === "viewer" && open(s));
const unprovenOpen = () => viewersOpen().filter((s) => !s.att.proven && !s.att.paced);
const v = (att) => sock({ role: "viewer", authed: true, ...att });
const out = [];
`

// Sockets that never do a handshake cannot hold a session's viewer places:
// they have a few places of their own, one address only a share of those,
// and a new socket takes the place of one that has sat there for a while.
func TestSocketsThatNeverHandshakeCannotFillASession(t *testing.T) {
	got := runWorkerTS(t, placesRig+`
const agent = sock({ role: "agent", authed: true });
{ // 64 that never did a handshake: the next one still gets in.
  const idle = Array.from({ length: MAX_VIEWER_SOCKETS }, (_, i) => v({ src: "x" + (i % 32), at: Date.now() - 60000 + i }));
  const r = room([agent, ...idle]);
  out.push("all idle: next " + (await accept(r)) + " oldest closed " + !open(idle[0]) + " unproven " + unprovenOpen().length);
}
{ // Every place held by a viewer the machine confirmed: refused, as before.
  const real = Array.from({ length: MAX_VIEWER_SOCKETS }, (_, i) => v({ src: "r" + i, proven: true, at: 1 }));
  const r = room([agent, ...real]);
  out.push("all proven: next " + (await accept(r)) + " none closed " + real.every(open));
}
{ // One address opening socket after socket holds only its share.
  const r = room([agent]);
  for (let i = 0; i < 40; i++) await accept(r, "203.0.113.50");
  out.push("one address holds " + viewersOpen().length);
}
console.log(out.join("\n"));
`)
	for _, want := range []string{
		"all idle: next 101 oldest closed true unproven 8",
		"one address holds 2",
		// The control: a session full of confirmed viewers is still full.
		"all proven: next 503 none closed true",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}

// A handshake the room let through proves nothing about the PIN, so a
// socket that only sent one keeps its place only until it is needed, and one
// address holds only a share of the session. A socket the machine confirmed
// (viewer_proven, or own_resp to an owner) keeps its place.
func TestAHandshakeAloneDoesNotKeepAPlace(t *testing.T) {
	got := runWorkerTS(t, placesRig+`
const agent = sock({ role: "agent", authed: true });
{ // All 64 held by sockets that only did a paced handshake.
  const paced = Array.from({ length: MAX_VIEWER_SOCKETS }, (_, i) => v({ src: "p" + (i % 7), paced: true, at: 1000 + i }));
  const r = room([agent, ...paced]);
  out.push("all paced: next " + (await accept(r)) + " one let go " + (paced.filter((s) => !open(s)).length === 1));
}
{ // Half confirmed, half paced: only a paced one makes way.
  const real = Array.from({ length: 32 }, (_, i) => v({ src: "r" + i, proven: true, at: 1 }));
  const paced = Array.from({ length: 32 }, (_, i) => v({ src: "p" + i, paced: true, at: 2 + i }));
  const r = room([agent, ...real, ...paced]);
  out.push("mixed: next " + (await accept(r)) + " confirmed kept " + real.every(open) + " paced let go " + paced.filter((s) => !open(s)).length);
}
{ // One address, each socket doing a paced handshake: only its share.
  const r = room([agent]);
  for (let i = 0; i < MAX_VIEWER_SOCKETS; i++) { await accept(r, "203.0.113.60"); made.at(-1).att.paced = true; }
  out.push("one address paced holds " + viewersOpen().length + " of " + S.ADDRESS_VIEWERS);
}
{ // The machine says which exchange completed: that socket, and only the
  // first that sent it, is confirmed; a socket that only sent a handshake
  // is paced; nobody is told the agent's word.
  const a = v({ src: "a", at: Date.now() });
  const copy = v({ src: "b", at: Date.now() });
  const r = room([agent, a, copy]);
  await r.webSocketMessage(a, JSON.stringify({ type: "pake_init", ex_id: "AB12cd", data: "x" }));
  await r.webSocketMessage(copy, JSON.stringify({ type: "pake_init", ex_id: "ab12CD", data: "x" }));
  out.push("after handshake proven " + !!a.att.proven + " paced " + !!a.att.paced);
  await r.webSocketMessage(agent, JSON.stringify({ type: "viewer_proven", ex_id: "ab12cd" }));
  out.push("after agent proven " + !!a.att.proven + " copy " + !!copy.att.proven + " told " + JSON.stringify(types(a).filter((t) => t === "viewer_proven")));
  // An owner: confirmed when the machine answers its own_init.
  const o = v({ src: "o", at: Date.now() });
  room([agent, o]);
  await r.webSocketMessage(o, JSON.stringify({ type: "own_init", ex_id: "ee11", data: "x" }));
  out.push("own before " + !!o.att.proven);
  await r.webSocketMessage(agent, JSON.stringify({ type: "own_resp", ex_id: "ee11", data: "y" }));
  out.push("own after " + !!o.att.proven);
}
{ // A confirmed viewer begins another exchange (as a page does when the
  // machine comes back); a second socket naming the same id after it is not
  // confirmed by the machine's word for it.
  const real = v({ src: "real", proven: true, at: Date.now() });
  const other = v({ src: "other", at: Date.now() });
  const r = room([agent, real, other]);
  await r.webSocketMessage(real, JSON.stringify({ type: "pake_init", ex_id: "cc33", data: "x" }));
  await r.webSocketMessage(other, JSON.stringify({ type: "pake_init", ex_id: "cc33", data: "x" }));
  await r.webSocketMessage(agent, JSON.stringify({ type: "viewer_proven", ex_id: "cc33" }));
  out.push("again: other proven " + !!other.att.proven + " real still proven " + !!real.att.proven + " real paced " + !!real.att.paced);
}
{ // A paced-out handshake does not even make a socket paced.
  const busy = v({ src: "spent", at: Date.now() });
  store.set("hs:spent", { t: 0, at: Date.now() });
  const r = room([agent, busy]);
  await r.webSocketMessage(busy, JSON.stringify({ type: "pake_init", ex_id: "e2", data: "x" }));
  out.push("busy paced " + !!busy.att.paced + " told " + JSON.stringify(types(busy)));
}
console.log(out.join("\n"));
`)
	for _, want := range []string{
		"all paced: next 101 one let go true",
		"mixed: next 101 confirmed kept true paced let go 1",
		"one address paced holds 16 of 16",
		"after handshake proven false paced true",
		`after agent proven true copy false told []`,
		"own before false",
		"own after true",
		`busy paced false told ["pake_busy"]`,
		"again: other proven false real still proven true real paced false",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}

// A real viewer is not let go before it can do its handshake, however many
// fresh sockets arrive from however many addresses: a socket is taken only
// from an address holding more than its share, from the address holding
// most, or once it has sat past a short grace. A socket that sat there idle
// gives way to it.
func TestARealViewerOutlastsAFloodOfFreshSockets(t *testing.T) {
	got := runWorkerTS(t, placesRig+`
const agent = sock({ role: "agent", authed: true });
const r = room([agent]);
await accept(r, "198.51.100.7");
const viewer = made.at(-1);
for (let i = 0; i < 40; i++) await accept(r, "203.0.113." + (1 + (i % 10)));
out.push("flood: viewer open " + open(viewer) + " unproven " + unprovenOpen().length);
// While the machine is away nobody can do a handshake: several devices
// behind one address, all waiting for it, keep their places.
const home = room([]);
for (let i = 0; i < 3; i++) await accept(home, "198.51.100.20");
out.push("machine away: one address keeps " + viewersOpen().length);
// Idle sockets from seven addresses fill the places; a viewer comes.
const idle = Array.from({ length: S.MAX_UNPROVEN_VIEWERS }, (_, i) => v({ src: "i" + i, at: Date.now() - 10000 }));
const r2 = room([agent, ...idle]);
out.push("idle: viewer gets in " + (await accept(r2, "198.51.100.8")) + " one idle let go " + (idle.filter((s) => !open(s)).length === 1));
console.log(out.join("\n"));
`)
	for _, want := range []string{
		"flood: viewer open true unproven 8",
		"idle: viewer gets in 101 one idle let go true",
		"machine away: one address keeps 3",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}

// Sockets that waited through the machine's absence have had no chance to
// do a handshake: their time counts from its return, so the first newcomer
// after a long absence does not let them all go. A socket that has sat past
// the deadline with the machine here still goes.
func TestTheDeadlineCountsFromTheMachinesReturn(t *testing.T) {
	got := runWorkerTS(t, placesRig+`
const long = Date.now() - 3 * S.UNPROVEN_VIEWER_MS;
const waiting = () => ["w1", "w2", "w3"].map((src) => v({ src, at: long }));
{ // the machine is just back
  const ws = waiting();
  const r = room([sock({ role: "agent", authed: true, at: Date.now() }), ...ws]);
  out.push("just back: newcomer " + (await accept(r, "198.51.100.9")) + " waiting kept " + ws.filter(open).length);
}
{ // the machine has been here all along
  const ws = waiting();
  const r = room([sock({ role: "agent", authed: true, at: long }), ...ws]);
  out.push("here all along: newcomer " + (await accept(r, "198.51.100.9")) + " waiting kept " + ws.filter(open).length);
}
console.log(out.join("\n"));
`)
	for _, want := range []string{
		"just back: newcomer 101 waiting kept 3",
		"here all along: newcomer 101 waiting kept 0",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}

// A Durable Object holds every message it sends behind each storage write
// it has not yet confirmed (its output gate), so a write on the way to a
// viewer's auth_ok, or to the handshake it passes on, costs a viewer that
// write's round trip before it sees anything. Neither waits on one; the
// handshake count is still written, and still paces an address.
func TestAViewersAuthAndHandshakeWaitOnNoStorageWrite(t *testing.T) {
	got := runWorkerTS(t, roomRig+`
// Writes the output gate would hold the next message behind: all but those
// marked allowUnconfirmed.
const gating = [];
const spyRoom = (list) => {
  sockets = list;
  const put = async (k, v, o) => {
    const many = typeof k === "object";
    if (many) { o = v; for (const [a, b] of Object.entries(k)) store.set(a, b); } else store.set(k, v);
    if (!o?.allowUnconfirmed) gating.push("put " + (many ? Object.keys(k).join("+") : k));
  };
  const state = { setWebSocketAutoResponse() {}, getWebSockets: () => sockets.filter((s) => s.readyState === WebSocket.OPEN),
    acceptWebSocket(s) { sockets.push(s); },
    storage: { put, get: async (k) => Array.isArray(k) ? new Map(k.filter((x) => store.has(x)).map((x) => [x, store.get(x)])) : store.get(k),
      delete: async (k, o) => { if (!o?.allowUnconfirmed) gating.push("delete"); return store.delete(k); },
      list: async ({ prefix }) => new Map([...store].filter(([k]) => k.startsWith(prefix))),
      getAlarm: async () => null, setAlarm: async () => { gating.push("alarm"); } } };
  return new SessionRoom(state, {});
};
// The occasional sweep of refilled counts is not what this measures; and the
// room's salt is made once, by its first viewer ever.
Math.random = () => 1;
store.set("hsSalt", "00".repeat(16));
const agent = sock({ role: "agent", authed: true });
const r = spyRoom([agent]);
const code = await accept(r);
const viewer = made.at(-1);
await r.webSocketMessage(viewer, JSON.stringify({ type: "auth" }));
console.log("auth: upgrade " + code + " told " + JSON.stringify(types(viewer)) + " held behind " + JSON.stringify(gating));
gating.length = 0;
await r.webSocketMessage(viewer, JSON.stringify({ type: "pake_init", ex_id: "e1", data: "x" }));
console.log("handshake: reached " + types(agent).filter((t) => t === "pake_init").length + " held behind " + JSON.stringify(gating) + " left " + store.get("hs:" + viewer.att.src)?.t);
for (let i = 2; i <= 11; i++) await r.webSocketMessage(viewer, JSON.stringify({ type: "pake_init", ex_id: "e" + i, data: "x" }));
console.log("paced: reached " + types(agent).filter((t) => t === "pake_init").length + " busy " + types(viewer).filter((t) => t === "pake_busy").length);
// The room evicted (its memory gone, its storage kept) and woken by the same
// address: the count is still spent, so the next handshake is still paced.
const woken = spyRoom(sockets);
viewer.sent = [];
await woken.webSocketMessage(viewer, JSON.stringify({ type: "pake_init", ex_id: "e12", data: "x" }));
console.log("after eviction: reached " + types(agent).filter((t) => t === "pake_init").length + " busy " + types(viewer).filter((t) => t === "pake_busy").length);
`)
	for _, want := range []string{
		`auth: upgrade 101 told ["auth_ok","connected"] held behind []`,
		`handshake: reached 1 held behind [] left 9`,
		// The control: ten an address, then pake_busy, as before.
		`paced: reached 10 busy 1`,
		// And across the room's eviction: the count is kept in storage.
		`after eviction: reached 10 busy 1`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}
