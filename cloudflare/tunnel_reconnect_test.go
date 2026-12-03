// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package cloudflare

import (
	"strings"
	"testing"
)

// A tunnel socket that drops while the agent has already connected again (it
// reconnects within a second or two, often before the room handles the old
// socket's close): the requests that went out on the old socket fail at once
// (a streaming one's body errors, one awaiting its head gets a 502), not at
// the stall timer 30 s later, and the new socket's own requests go on. Each
// request is acknowledged, and answered, only on the socket it went out on.
func TestATunnelReplacedBeforeItsCloseFailsItsOwnRequestsAtOnce(t *testing.T) {
	got := runWorkerTS(t, `
globalThis.WebSocketRequestResponsePair = class { constructor() {} };
const { SessionRoom } = await import("SRC/session.ts");
const sock = (name) => {
  const s = { name, sent: [], readyState: WebSocket.OPEN, deserializeAttachment: () => ({ role: "tunnel", authed: true }),
    send(m) { if (this.readyState !== WebSocket.OPEN) throw new Error("closed"); this.sent.push(JSON.parse(m)); },
    close() { this.readyState = WebSocket.CLOSED; } };
  return s;
};
const old = sock("old"), neu = sock("new");
const state = { setWebSocketAutoResponse() {}, getWebSockets: () => [old, neu],
  storage: { get: async () => undefined, put: async () => {}, getAlarm: async () => null, setAlarm: async () => {} } };
const room = new SessionRoom(state, {});
const out = [];
const CH = 700 * 1024;
const piece = Buffer.from(new Uint8Array(CH).fill(7)).toString("base64");
const pend = (id, tunnel) => new Promise((resolve) => room.pendingTunnelReqs.set(id, { resolve, timeout: setTimeout(() => {}, 60000), acks: true, tunnel }));
const resp = (ws, o) => room.handleTunnelResp(ws, JSON.stringify(o));
const acks = (ws, id) => ws.sent.filter((m) => m.type === "tunnel_resp_ack").map((m) => JSON.parse(m.data)).filter((a) => a.req_id === id);

// On the old socket: S streaming (its head and one chunk in), W still awaiting its head.
const ps = pend("S", old);
resp(old, { req_id: "S", status: 200, headers: {}, body: piece, more: true });
const s = await ps;
resp(old, { req_id: "S", body: piece, more: true });
const pw = pend("W", old);
// On the new socket: N streaming.
const pn = pend("N", neu);
resp(neu, { req_id: "N", status: 200, headers: {}, body: piece, more: true });
const n = await pn;

// E, on the old socket too: all of it in (its last chunk has come), none of it read yet.
const pe = pend("E", old);
resp(old, { req_id: "E", status: 200, headers: {}, body: piece, more: true });
const e = await pe;
resp(old, { req_id: "E", body: piece, more: true });
resp(old, { req_id: "E", body: piece, more: false });
// The visitor of S reads what came; then the old socket drops, with the new one already in.
const rs = s.body.getReader();
await rs.read(); await rs.read();
old.readyState = WebSocket.CLOSED;
const t0 = Date.now();
let sErr = "";
const sDone = rs.read().then(() => {}, (e) => { sErr = String(e.message); });
await room.webSocketClose(old, 1006, "");
await Promise.race([sDone, new Promise((r) => setTimeout(r, 2000))]);
const w = await Promise.race([pw, new Promise((r) => setTimeout(() => r(null), 2000))]);
out.push("old stream fails " + /tunnel disconnected/.test(sErr) + " at once " + (Date.now() - t0 < 1000));
out.push("old head " + (w && w.status) + " gone " + (!room.pendingTunnelReqs.has("S") && !room.pendingTunnelReqs.has("W")));
// E needed the old socket no more: its visitor still reads all of it.
{ const re = e.body.getReader(); let eBytes = 0, eErr = "";
  try { for (;;) { const { done, value } = await re.read(); if (done) break; eBytes += value.byteLength; } } catch (x) { eErr = String(x.message); }
  out.push("ended stream whole " + (eBytes === 3 * CH && eErr === "")); }

// N goes on: a chunk on its own socket is taken; one for it on the old socket is not.
resp(old, { req_id: "N", body: piece, more: true });
const heldAfterStray = room.pendingTunnelReqs.get("N").stream.held;
resp(neu, { req_id: "N", body: "", more: false });
const rn = n.body.getReader(); let nBytes = 0;
for (;;) { const { done, value } = await rn.read(); if (done) break; nBytes += value.byteLength; }
out.push("new goes on " + (nBytes === CH) + " stray ignored " + (heldAfterStray === CH));
// Acknowledgements: S's never went to the new socket; N's only to it.
out.push("acks S on new " + acks(neu, "S").length + " N on new " + (acks(neu, "N").length > 0) + " N on old " + acks(old, "N").length);
console.log(out.join("\n"));
process.exit(0);
`)
	for _, want := range []string{
		"old stream fails true at once true",
		"old head 502 gone true",
		"ended stream whole true",
		"new goes on true stray ignored true",
		"acks S on new 0 N on new true N on old 0",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}
