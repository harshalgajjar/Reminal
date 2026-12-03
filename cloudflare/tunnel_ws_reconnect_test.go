// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package cloudflare

import (
	"strings"
	"testing"
)

// A tunnel socket that drops while the agent has already connected again (it
// reconnects within a second or two, often before the room handles the old
// socket's close): the visitor WebSockets that rode the old socket close at
// once, and a handshake still waiting on it is settled, rather than hanging
// until the browser gives up. The new socket's visitors go on, and every
// frame goes only between a visitor and the tunnel it rides.
func TestATunnelReplacedBeforeItsCloseEndsItsOwnVisitorSockets(t *testing.T) {
	got := runWorkerTS(t, `
globalThis.WebSocketRequestResponsePair = class { constructor() {} };
const { SessionRoom } = await import("SRC/session.ts");
const sock = (att) => ({ att, sent: [], closed: null, readyState: WebSocket.OPEN,
  deserializeAttachment() { return this.att; }, serializeAttachment(a) { this.att = a; },
  send(m) { if (this.readyState !== WebSocket.OPEN) throw new Error("closed"); this.sent.push(typeof m === "string" ? m : "<binary>"); },
  close(code, reason) { this.readyState = WebSocket.CLOSED; this.closed = code; } });
const old = sock({ role: "tunnel", authed: true, tunnelId: "T-old" });
const neu = sock({ role: "tunnel", authed: true, tunnelId: "T-new" });
const v1 = sock({ role: "visitor", authed: true, streamId: "s1", tunnelId: "T-old" });
const v2 = sock({ role: "visitor", authed: true, streamId: "s2", tunnelId: "T-new" });
const state = { setWebSocketAutoResponse() {}, getWebSockets: () => [old, neu, v1, v2],
  storage: { get: async () => undefined, put: async () => {}, getAlarm: async () => null, setAlarm: async () => {} } };
const room = new SessionRoom(state, {});
const out = [];
const frames = (ws) => ws.sent.map((m) => { try { return JSON.parse(m); } catch { return {}; } }).filter((m) => m.type === "tunnel_ws_data").map((m) => JSON.parse(m.data).stream_id);
// A handshake waiting on each tunnel's answer.
let p1 = "waiting", p2 = "waiting";
room.pendingWSOpens.set("s1", { resolve: (s) => { p1 = s; }, timeout: setTimeout(() => {}, 60000), tunnelId: "T-old" });
room.pendingWSOpens.set("s2", { resolve: (s) => { p2 = s; }, timeout: setTimeout(() => {}, 60000), tunnelId: "T-new" });

// The old socket drops; before its close is handled, v1 sends a frame.
old.readyState = WebSocket.CLOSED;
await room.webSocketMessage(v1, "hello from v1");
out.push("v1 frame not to new " + (frames(neu).filter((s) => s === "s1").length === 0));
await room.webSocketClose(old, 1006, "");
out.push("v1 closed " + (v1.closed === 1011) + " open settled " + (p1 === null));
out.push("v2 open " + (v2.readyState === WebSocket.OPEN) + " its open waits " + (p2 === "waiting"));
// v2's frames go to its own tunnel; a frame for v2 from the old socket is not delivered.
await room.webSocketMessage(v2, "hello from v2");
out.push("v2 frame to new " + (frames(neu).filter((s) => s === "s2").length === 1));
const before = v2.sent.length;
room.handleTunnelWSDataFromAgent(old, JSON.stringify({ stream_id: "s2", data: Buffer.from("x").toString("base64"), binary: false }));
room.handleTunnelWSDataFromAgent(neu, JSON.stringify({ stream_id: "s2", data: Buffer.from("y").toString("base64"), binary: false }));
out.push("v2 takes only its tunnel " + (v2.sent.length === before + 1 && v2.sent.at(-1) === "y"));
clearTimeout(room.pendingWSOpens.get("s2")?.timeout);
console.log(out.join("\n"));
process.exit(0);
`)
	for _, want := range []string{
		"v1 frame not to new true",
		"v1 closed true open settled true",
		"v2 open true its open waits true",
		"v2 frame to new true",
		"v2 takes only its tunnel true",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}
