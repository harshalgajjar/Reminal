export type Attachment = {
  role: "agent" | "viewer" | "tunnel" | "visitor";
  authed: boolean;
  // rejected sockets exist only to deliver a structured error message before
  // closing; webSocketClose must skip the normal presence-cleanup path for
  // them so they don't disturb the legitimate peer.
  rejected?: boolean;
  // superseded, on an agent socket: a fresh connection of the same agent
  // authenticated, and this one was told so and closed. It is rejected from
  // then on too: behind a dead path its close can take minutes to finish,
  // and the runtime lists it until then, so the mark (kept in the attachment,
  // which outlasts the room sleeping) is what keeps it out of the room.
  superseded?: boolean;
  // streamId is set only on role === "visitor" sockets — a proxied WebSocket
  // through `reminal expose`. It correlates the visitor's socket with the
  // backend connection the agent dialed, so frames route to the right peer.
  streamId?: string;
  // tunnelId: on a tunnel socket, its own id, made when it authenticates; on
  // a visitor socket, the id of the tunnel socket it rides. Only that tunnel
  // carries its frames, and when that tunnel closes the visitor closes, even
  // if the agent has connected again since. Kept in the attachment, so it
  // outlasts the room sleeping. A visitor from before ids has none, and goes
  // with whichever tunnel is authenticated, as it did then.
  tunnelId?: string;
  // src, on a viewer socket, is a hash of the address it connected from,
  // for counting its PIN handshakes (SessionRoom.allowHandshake).
  src?: string;
  // edge: the code of the Cloudflare location the socket came in at, told
  // back with its auth_ok (to an agent with where the session is served; to
  // a viewer alone).
  edge?: string;
  // parked, on a viewer socket: kept warm by a viewer that has switched to
  // another session (a "park" frame). It is sent nothing of the agent's and
  // is not counted as a viewer until it unparks.
  parked?: boolean;
  // at, on a viewer socket: when the room took it (ms); on an agent socket,
  // when it authenticated (the machine's return).
  // proven, on a viewer socket: the machine said an exchange it began has
  // completed (viewer_proven: its first sealed frame opened, so it had the
  // PIN; or own_resp: it is an owner). The room checks no PIN itself, so
  // until then the socket is anyone who knows the session id.
  // paced: it sent a handshake the room let through (paced per address),
  // which proves nothing about the PIN: its place is given up when needed.
  // exes: the exchange ids it began, not yet completed (the last four).
  at?: number;
  // why, on a viewer socket: why the page dialled it (its auth's word),
  // told to the agent with a viewer socket's close.
  why?: string;
  proven?: boolean;
  paced?: boolean;
  exes?: string[];
};

// TunnelMeta is persisted in DO storage once the tunnel agent registers
// itself. signingKey is generated server-side and used to HMAC the auth
// cookie so the worker can verify cookies without round-tripping to the
// agent on every request.
export type TunnelMeta = {
  port: number;
  pinHash: string;
  public: boolean;
  signingKey: string; // hex-encoded 32 bytes
  // Agent advertised "req_chunk" at registration: it can reassemble a request
  // body split across tunnel_req + tunnel_req_body. Absent on every agent
  // released before that support landed — those silently drop the follow-on
  // chunks, so the relay must refuse an oversized upload instead of chunking it.
  reqChunk?: boolean;
  // Agent advertised "ws_subproto": it reports the backend's chosen WebSocket
  // subprotocol (tunnel_ws_opened), so the relay can hold the visitor's 101 and
  // echo the real pick. Absent on older agents, where the relay falls back to
  // echoing the client's first offer rather than stalling the handshake.
  wsSubproto?: boolean;
  // Until when (ms) the tunnel still takes the single cookie every visitor got
  // before visitor cookies. 0: never (registered since). Absent: registered
  // before, not yet asked; the relay sets it the first time it is.
  legacyUntil?: number;
  // Agent advertised "long_pin": its PIN is long enough that wrong PINs are
  // held per source only (see gateWait). Absent on a short PIN.
  longPin?: boolean;
  // Agent advertised "resp_acks": it reads tunnel_resp_ack, so the relay marks
  // its requests resp_acks and tells it what the visitor has taken of a
  // streamed response; the agent then keeps a bounded window in flight instead
  // of capping the body. Absent on older agents, which cap it.
  respAcks?: boolean;
};
