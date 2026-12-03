// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package cloudflare

import (
	"strings"
	"testing"
)

// A streamed response from a forwarded port, through the room's real code:
// the visitor reads it whole; an agent that keeps a window (resp_acks) is told
// what the visitor has taken, an older one is told nothing and still works;
// what the room holds for one response, and for all of them, is bounded;
// and a body that ends short of its length fails for the visitor instead of
// ending as if complete.
//
// FixedLengthStream is the runtime's; here it is a stand-in that fails a body
// longer or shorter than its length, as the runtime's does.
func TestATunnelStreamIsWholeAckedAndBounded(t *testing.T) {
	got := runWorkerTS(t, `
globalThis.WebSocketRequestResponsePair = class { constructor() {} };
globalThis.FixedLengthStream = class extends TransformStream {
  constructor(n) {
    let seen = 0;
    super({
      transform(c, ctl) { seen += c.byteLength; if (seen > n) throw new Error("longer than its length"); ctl.enqueue(c); },
      flush() { if (seen !== n) throw new Error("short of its length: " + seen + " of " + n); },
    });
  }
};
const { SessionRoom, TUNNEL_STREAM_HELD_ACKED, TUNNEL_STREAM_HELD_UNACKED, TUNNEL_ROOM_HELD_MAX } = await import("SRC/session.ts");
const sent = [];
const tunnel = { readyState: WebSocket.OPEN, deserializeAttachment: () => ({ role: "tunnel", authed: true }), send: (m) => sent.push(JSON.parse(m)) };
const state = { setWebSocketAutoResponse() {}, getWebSockets: () => [tunnel],
  storage: { get: async () => undefined, put: async () => {}, getAlarm: async () => null, setAlarm: async () => {} } };
const room = new SessionRoom(state, {});
const out = [];
const CH = 700 * 1024;
const bytes = (n, k) => { const b = new Uint8Array(n); for (let i = 0; i < n; i++) b[i] = (i * 7 + k) & 255; return b; };
const b64 = (u) => Buffer.from(u).toString("base64");
const pend = (id, acks) => new Promise((resolve) => room.pendingTunnelReqs.set(id, { resolve, timeout: setTimeout(() => {}, 0), acks, tunnel }));
const resp = (o) => room.handleTunnelResp(tunnel, JSON.stringify(o));
const acksFor = (id) => sent.filter((m) => m.type === "tunnel_resp_ack").map((m) => JSON.parse(m.data)).filter((a) => a.req_id === id);
const readAll = async (body) => { const r = body.getReader(); const parts = []; let n = 0;
  for (;;) { const { done, value } = await r.read(); if (done) break; parts.push(value); n += value.byteLength; await new Promise((s) => setTimeout(s, 0)); }
  return Buffer.concat(parts); };
// send id's body in chunks after its head; opts.cut: stop that many bytes in, error: as an abort
const stream = async (id, acks, body, opts = {}) => {
  const p = pend(id, acks);
  resp({ req_id: id, status: 200, headers: {}, body: b64(body.subarray(0, CH)), more: true, ...(opts.length !== undefined ? { length: opts.length } : {}) });
  const r = await p;
  const end = opts.cut ?? body.byteLength;
  (async () => {
    for (let off = CH; off < end; off += CH) {
      const last = off + CH >= end;
      resp({ req_id: id, body: b64(body.subarray(off, Math.min(off + CH, end))), more: !last, ...(last && opts.error ? { error: opts.error } : {}) });
      await new Promise((s) => setTimeout(s, 0));
    }
  })();
  return r;
};

{ // an agent keeping a window, with a length
  const body = bytes(5 * 1024 * 1024 + 3, 1);
  const r = await stream("A", true, body, { length: body.byteLength });
  const got = await readAll(r.body);
  const acks = acksFor("A");
  const rising = acks.every((a, i) => i === 0 || a.acked > acks[i - 1].acked);
  out.push("acked whole " + (Buffer.compare(got, Buffer.from(body)) === 0) + " acks " + (acks.length > 1) + " rising " + rising + " last " + (acks.at(-1)?.acked === body.byteLength));
}
{ // an older agent: no window, no acknowledgements, still whole
  const body = bytes(3 * 1024 * 1024, 2);
  const r = await stream("B", false, body);
  const got = await readAll(r.body);
  out.push("unacked whole " + (Buffer.compare(got, Buffer.from(body)) === 0) + " acks " + acksFor("B").length);
}
{ // what one response holds is bounded: an acking agent past it is failed and told to stop
  const p = pend("C", true);
  resp({ req_id: "C", status: 200, headers: {}, body: "", more: true });
  const r = await p;
  const piece = b64(bytes(CH, 3));
  let n = 0;
  while (room.pendingTunnelReqs.has("C") && n < 64) { resp({ req_id: "C", body: piece, more: true }); n++; }
  let err = "";
  try { await readAll(r.body); } catch (e) { err = String(e.message); }
  out.push("bound held " + (n * CH <= TUNNEL_STREAM_HELD_ACKED + CH) + " fails " + /outran/.test(err) + " stop " + acksFor("C").some((a) => a.stop) + " limits " + TUNNEL_STREAM_HELD_ACKED + "/" + TUNNEL_STREAM_HELD_UNACKED);
}
{ // what the room's responses hold together is bounded: the one that would pass it fails, the others go on
  const piece = b64(bytes(CH, 7));
  const rs = [];
  for (let k = 0; k < 7; k++) {
    const id = "G" + k;
    const p = pend(id, true);
    resp({ req_id: id, status: 200, headers: {}, body: "", more: true });
    rs.push(await p);
    for (let i = 0; i < 20 && room.pendingTunnelReqs.has(id); i++) resp({ req_id: id, body: piece, more: true });
  }
  const alive = rs.map((_, k) => room.pendingTunnelReqs.has("G" + k));
  const held = room.tunnelHeld();
  resp({ req_id: "G0", body: "", more: false });
  const first = await readAll(rs[0].body);
  out.push("room held " + (held <= TUNNEL_ROOM_HELD_MAX) + " first " + alive.slice(0, 5).every(Boolean) + " failed " + alive.filter((a) => !a).length + " first whole " + (first.byteLength === 20 * CH));
  for (let k = 1; k < 7; k++) room.pendingTunnelReqs.delete("G" + k);
}
{ // with the room full, a new streamed response is refused before its head goes out: a 503, and the agent stops
  const piece = b64(bytes(CH, 8));
  let full = false;
  for (let k = 0; k < 12 && !full; k++) {
    const id = "H" + k;
    const p = pend(id, true);
    resp({ req_id: id, status: 200, headers: {}, body: "", more: true });
    await p;
    for (let i = 0; i < 20; i++) {
      if (room.tunnelHeld() + CH > TUNNEL_ROOM_HELD_MAX) { full = true; break; }
      resp({ req_id: id, body: piece, more: true });
    }
  }
  const p = pend("HX", true);
  resp({ req_id: "HX", status: 200, headers: {}, body: piece, more: true });
  const r = await p;
  out.push("full head " + r.status + " stop " + acksFor("HX").some((a) => a.stop) + " gone " + !room.pendingTunnelReqs.has("HX"));
  for (let k = 0; k < 12; k++) room.pendingTunnelReqs.delete("H" + k);
}
{ // an upstream that hangs up: the visitor's read fails
  const body = bytes(4 * 1024 * 1024, 4);
  const r = await stream("D", true, body, { length: body.byteLength, cut: 2 * 1024 * 1024, error: "unexpected EOF" });
  let err = "";
  try { await readAll(r.body); } catch (e) { err = String(e.message); }
  out.push("abort fails " + (err !== ""));
}
{ // a body ending cleanly but short of its length: the visitor's read fails
  const body = bytes(4 * 1024 * 1024, 5);
  const r = await stream("E", true, body, { length: body.byteLength, cut: 2 * 1024 * 1024 });
  let err = "";
  try { await readAll(r.body); } catch (e) { err = String(e.message); }
  out.push("short fails " + /short of its length/.test(err));
}
{ // a visitor that goes: the agent is told to stop
  const body = bytes(4 * 1024 * 1024, 6);
  const r = await stream("F", true, body, { length: body.byteLength });
  const rd = r.body.getReader();
  await rd.read();
  await rd.cancel();
  await new Promise((s) => setTimeout(s, 10));
  out.push("cancel stop " + acksFor("F").some((a) => a.stop) + " gone " + !room.pendingTunnelReqs.has("F"));
}
console.log(out.join("\n"));
process.exit(0);
`)
	for _, want := range []string{
		"acked whole true acks true rising true last true",
		"unacked whole true acks 0",
		"bound held true fails true stop true limits 16777216/68157440",
		"room held true first true failed 2 first whole true",
		"full head 503 stop true gone true",
		"abort fails true",
		"short fails true",
		"cancel stop true gone true",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}
