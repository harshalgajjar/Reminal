// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package cloudflare

import (
	"strings"
	"testing"
)

// An agent socket replaced by a fresh one (the machine reconnecting) is told
// it was superseded and closed; behind a dead path that close may not finish
// for minutes, and the runtime keeps the socket in getWebSockets() until it
// does. Its attachment says so from the moment it is replaced: nothing it
// still says reaches a viewer, its close or error changes nothing, and it is
// not counted as the agent, whatever its readyState, and after the room has
// slept (a new SessionRoom over the same sockets: only attachments carry over).
func TestASupersededAgentSocketIsMarkedAndOutOfTheRoom(t *testing.T) {
	got := runWorkerTS(t, `
globalThis.WebSocketRequestResponsePair = class { constructor() {} };
const { SessionRoom } = await import("SRC/session.ts");
// A stand-in socket: its attachment cloned in and out, as the runtime
// serializes it; close() leaves it CLOSING and still listed, as a close
// frame sent down a dead path does.
const sock = (att) => ({ att: structuredClone(att), sent: [], closed: null, readyState: WebSocket.OPEN,
  deserializeAttachment() { return structuredClone(this.att); }, serializeAttachment(a) { this.att = structuredClone(a); },
  send(m) { if (this.readyState !== WebSocket.OPEN) throw new Error("not open"); this.sent.push(m); },
  close(code) { if (this.closed === null) this.closed = code ?? 1000; if (this.readyState === WebSocket.OPEN) this.readyState = WebSocket.CLOSING; } });
const types = (s) => s.sent.map((m) => { try { return JSON.parse(m).type; } catch { return "<raw>"; } });
// replaced: a room with an authed agent and an authed viewer, then a fresh
// agent socket that authenticates with the room's token.
async function replaced() {
  const old = sock({ role: "agent", authed: true, at: 1 });
  const viewer = sock({ role: "viewer", authed: true, src: "s1", at: 1 });
  const fresh = sock({ role: "agent", authed: false });
  const sockets = [old, viewer, fresh];
  const m = new Map([["agentAuthed", true], ["token", "T0K3N"]]);
  const state = { id: { toString: () => "room" }, getWebSockets: () => sockets, acceptWebSocket(s) { sockets.push(s); }, setWebSocketAutoResponse() {},
    storage: { get: async (k) => m.get(k), put: async (k, v) => { if (typeof k === "object") { for (const [a, b] of Object.entries(k)) m.set(a, b); } else m.set(k, v); },
      delete: async (k) => { for (const x of [].concat(k)) m.delete(x); return true; }, getAlarm: async () => null, setAlarm: async () => {}, deleteAlarm: async () => {} } };
  const wake = () => { const r = new SessionRoom(state, {}); r.place = "TST"; return r; };
  const room = wake();
  await room.webSocketMessage(fresh, JSON.stringify({ type: "auth", token: "T0K3N" }));
  console.log("fresh " + types(fresh)[0] + ", old closed " + old.closed);
  viewer.sent = [];
  return { room, wake, old, viewer, fresh };
}
{
  const { old } = await replaced();
  const a = old.deserializeAttachment();
  console.log("marked " + (a.superseded === true) + " role " + a.role);
}
{
  const { room, old, viewer, fresh } = await replaced();
  old.readyState = WebSocket.OPEN; // a frame it sent before the close reached it
  await room.webSocketMessage(old, JSON.stringify({ type: "data", seq: 1, data: "late" }));
  await room.webSocketMessage(old, new ArrayBuffer(8));
  console.log("late reached " + viewer.sent.length);
  await room.webSocketMessage(fresh, JSON.stringify({ type: "data", seq: 1, data: "now" }));
  console.log("fresh reached " + JSON.stringify(types(viewer)));
}
for (const how of ["close", "error"]) {
  const { room, old, viewer, fresh } = await replaced();
  fresh.readyState = WebSocket.CLOSING; // momentarily not OPEN
  if (how === "close") await room.webSocketClose(old, 1006, ""); else await room.webSocketError(old);
  console.log(how + " told viewers " + JSON.stringify(types(viewer)) + " closed " + viewer.closed);
}
{
  const { room, old, viewer, fresh } = await replaced();
  old.readyState = WebSocket.OPEN; fresh.readyState = WebSocket.CLOSED;
  await room.webSocketMessage(viewer, JSON.stringify({ type: "data", data: "keys" }));
  console.log("viewer frame to old " + old.sent.filter((m) => JSON.parse(m).type === "data").length
    + ", agent " + (room.authedAgent() === null ? "none" : "old") + ", listed " + room.getSockets("agent").includes(old));
}
{
  const { wake, old, viewer, fresh } = await replaced();
  const woken = wake(); // nothing in memory: only the sockets' attachments
  old.readyState = WebSocket.OPEN;
  await woken.webSocketMessage(old, JSON.stringify({ type: "data", seq: 2, data: "late" }));
  fresh.readyState = WebSocket.CLOSING;
  await woken.webSocketClose(old, 1006, "");
  console.log("slept: told viewers " + JSON.stringify(types(viewer)) + ", agent " + (woken.authedAgent() === null ? "none" : "old"));
}
`)
	for _, want := range []string{
		"fresh auth_ok, old closed 4000",
		"marked true role agent",
		"late reached 0",
		`fresh reached ["data"]`,
		"close told viewers [] closed null",
		"error told viewers [] closed null",
		"viewer frame to old 0, agent none, listed false",
		"slept: told viewers [], agent none",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}
