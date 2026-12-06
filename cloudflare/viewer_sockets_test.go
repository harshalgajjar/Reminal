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
const accept = async (r) => {
  const res = await r.fetch(new Request("https://do/ws/ABC123/viewer", { headers: { Upgrade: "websocket", "cf-connecting-ip": "203.0.113.9" } }));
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

// Sockets that never did a handshake cannot hold a session's viewer places:
// they are counted apart, and a new socket takes the place of the oldest of
// them. A socket whose handshake the room let through (paced per address),
// or that the machine answered as one of its owners, keeps its place.
func TestSocketsThatNeverHandshakeCannotFillASession(t *testing.T) {
	got := runWorkerTS(t, roomRig+`
const agent = sock({ role: "agent", authed: true });
const out = [];
{ // 64 sockets that never did a handshake: the next one still gets in.
  const idle = Array.from({ length: MAX_VIEWER_SOCKETS }, (_, i) => sock({ role: "viewer", authed: true, src: "x", at: Date.now() - 1000 + i }));
  const r = room([agent, ...idle]);
  const code = await accept(r);
  out.push("all idle: next " + code + " oldest closed " + (idle[0].closed !== null) + " newest open " + (idle.at(-1).closed === null));
  out.push("all idle: at most " + sockets.filter((s) => s.att.role === "viewer" && !s.att.proven && s.readyState === WebSocket.OPEN).length + " unproven");
}
{ // Every place held by a viewer that did its handshake: refused, as before.
  const real = Array.from({ length: MAX_VIEWER_SOCKETS }, () => sock({ role: "viewer", authed: true, src: "x", proven: true, at: 1 }));
  const r = room([agent, ...real]);
  out.push("all proven: next " + (await accept(r)) + " none closed " + real.every((s) => s.closed === null));
}
{ // A viewer's admitted handshake proves its socket; a paced-out one does not.
  const v = sock({ role: "viewer", authed: true, src: "fresh", at: Date.now() });
  const r = room([agent, v]);
  await r.webSocketMessage(v, JSON.stringify({ type: "pake_init", ex_id: "e1", data: "x" }));
  out.push("pake proven " + !!v.att.proven);
  const busy = sock({ role: "viewer", authed: true, src: "spent", at: Date.now() });
  store.set("hs:spent", { t: 0, at: Date.now() });
  const r2 = room([agent, busy]);
  await r2.webSocketMessage(busy, JSON.stringify({ type: "pake_init", ex_id: "e2", data: "x" }));
  out.push("paced proven " + !!busy.att.proven + " told " + JSON.stringify(types(busy)));
}
{ // An owner's socket is proven when the machine answers its own_init, and
  // only the socket that sent it.
  const o = sock({ role: "viewer", authed: true, src: "o", at: Date.now() });
  const other = sock({ role: "viewer", authed: true, src: "p", at: Date.now() });
  const r = room([agent, o, other]);
  await r.webSocketMessage(o, JSON.stringify({ type: "own_init", ex_id: "aa11", data: "x" }));
  await r.webSocketMessage(other, JSON.stringify({ type: "own_init", ex_id: "bb22", data: "x" }));
  out.push("own before answer " + !!o.att.proven);
  await r.webSocketMessage(agent, JSON.stringify({ type: "own_resp", ex_id: "aa11", data: "y" }));
  out.push("own after answer " + !!o.att.proven + " other " + !!other.att.proven);
}
console.log(out.join("\n"));
`)
	for _, want := range []string{
		"all idle: next 101 oldest closed true newest open true",
		"pake proven true",
		`paced proven false told ["pake_busy"]`,
		"own before answer false",
		"own after answer true other false",
		// The control: a session full of real viewers is still full.
		"all proven: next 503 none closed true",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "all idle: at most 8 unproven") {
		t.Errorf("unproven sockets are not held to their own small cap:\n%s", got)
	}
}
