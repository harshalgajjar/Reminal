// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package protocol

import "encoding/json"

type Role string

const (
	RoleAgent  Role = "agent"
	RoleViewer Role = "viewer"
	// RoleTunnel is used by `reminal expose <port>`. The agent connects to
	// the relay with this role, registers a local port, then receives HTTP
	// tunnel-request frames and replies with tunnel responses. Distinct
	// from RoleAgent so shell broadcasts and HTTP tunneling never get
	// crossed in the relay's per-session state.
	RoleTunnel Role = "tunnel"
)

type MessageType string

const (
	TypeAuth      MessageType = "auth"
	TypeAuthOK    MessageType = "auth_ok"
	TypeRegister  MessageType = "register"
	TypeJoin      MessageType = "join"
	TypeData      MessageType = "data"
	TypeResize    MessageType = "resize"
	TypeConnected MessageType = "connected"
	TypeError     MessageType = "error"
	TypePing      MessageType = "ping"
	TypePong      MessageType = "pong"
	TypeClosed    MessageType = "closed"
	TypeResume    MessageType = "resume"
	// TypeTermLink is viewer→agent, sealed only: a viewer that handshook again
	// (its relay socket reconnected) asks that its new stream go on with the
	// terminal-input count of the stream it had (client/termchannel.go).
	// Data = {"from": <that stream>}. Answered by nothing; a machine that
	// offers it says so on its WebRTC offer (rtcSDPMsg.TermLink).
	TypeTermLink MessageType = "term_link"
	// TypeTermAck is sealed only, both ways. Viewer→agent: its stream takes
	// acknowledgements of its numbered terminal input (Data ignored).
	// Agent→viewer: Data = encrypted {"s": stream, "n": typed up to}, sent
	// on the path a copy came on, at most every 50 ms; a viewer sends again
	// what is not acknowledged (client/termchannel.go).
	TypeTermAck MessageType = "term_ack"
	// TypeSnapshotPart is agent→viewer: one part of a joining viewer's
	// snapshot, gzip-compressed and split (client/snapshot_parts.go), sent
	// only when a viewer's resume asked for it (Snap). Data = encrypted
	// [header length (4 bytes, big-endian)][header JSON {"id","i","n","to"}]
	// [that part of the gzip stream], "to" being the viewer id it is for
	// (inside the payload: a sealed frame carries no address); Seq = the
	// snapshot's seq, as a plain snapshot frame's.
	TypeSnapshotPart MessageType = "snapshot_part"
	// TypeSnapshotAck is viewer→agent: how many parts of a paced snapshot
	// (one whose resume set SnapAck) the viewer holds. Data = encrypted JSON
	// {"viewer": its id, "snap": the snapshot's id, "seq": parts 0..seq-1 are
	// in} (inside the payload: a sealed frame carries no more than its type,
	// seq and payload). The agent sends the next parts only as these come
	// back, so the viewer's live output is never queued behind the whole
	// history (client/snapshot_parts.go).
	TypeSnapshotAck  MessageType = "snapshot_ack"
	TypeAgentOnline  MessageType = "agent_online"
	TypeAgentOffline MessageType = "agent_offline"
	// TypeKexInit and TypeKexResp were the PIN handshake before 3.15.6.
	// Retired: an agent no longer answers kex_init (a viewer that sends it is
	// told to update), and nothing sends kex_resp. The names stay so the
	// relays keep forwarding them to those agents, which say so.
	TypeKexInit MessageType = "kex_init"
	TypeKexResp MessageType = "kex_resp"
	// TypePakeInit starts a PIN-authenticated handshake: the viewer's CPace
	// element (Data) and a fresh exchange id (ExID). See internal/crypto/cpace.go.
	TypePakeInit MessageType = "pake_init"
	// TypePakeResp answers it: the agent's element (Data) and the session key
	// wrapped under the key both sides derive (Wrap).
	TypePakeResp MessageType = "pake_resp"

	// TypePakeBusy is the relay's answer to a PIN handshake it is pacing
	// (too many from one address just now): try again after RetryMS. A
	// viewer that predates it ignores it and retries on its own timer.
	TypePakeBusy MessageType = "pake_busy"

	// TypeViewerProven is the agent's to its relay, never forwarded: the
	// handshake ExID has completed (its first sealed frame opened on the
	// stream it was given, so whoever sent it had the PIN or is an owner).
	// The relay counts the socket that sent that handshake as a viewer.
	TypeViewerProven MessageType = "viewer_proven"

	// TypePark and TypeUnpark are a viewer's to its relay, never forwarded: a
	// viewer that has switched to another session keeps this one's socket
	// warm — parked — so switching back skips the connect and handshake.
	// While parked the relay sends it nothing of the agent's and does not
	// count it as a viewer; unparked, it is one again. The relay answers
	// TypeParked / TypeUnparked, or TypeParkRefused (paced, or no agent to
	// go back to: the viewer then dials afresh). A parked socket is closed
	// when the agent leaves or comes back, so a key it holds is never older
	// than the agent it would resume.
	TypePark        MessageType = "park"
	TypeUnpark      MessageType = "unpark"
	TypeParked      MessageType = "parked"
	TypeUnparked    MessageType = "unparked"
	TypeParkRefused MessageType = "park_refused"

	// TypeSealed wraps a session message once both ends support it: the
	// inner type, the sender's stream and counter, and the scrollback seq
	// are all bound into its encryption (crypto/frames.go). Peers that
	// predate it ignore it.
	TypeSealed MessageType = "sealed"
	// TypeOwnerInit is an enrolled device's opening message of a PIN-free
	// (owner) connect: its raw ephemeral X25519 key (Data), its owner public
	// key (DevicePub), and a signature (DeviceSig) proving it controls that key
	// for this session. See internal/crypto/owner.go.
	TypeOwnerInit MessageType = "own_init"
	// TypeOwnerResp is the agent's reply to a TypeOwnerInit: the agent's raw
	// ephemeral key (Data), the machine identity key (MachinePub) and a
	// signature over both ephemerals + both identities (MachineSig) so the
	// device can confirm it's the real host, plus the wrapped session key
	// (Wrap) — delivered only after the device signature verified.
	TypeOwnerResp MessageType = "own_resp"
	// TypeOwnerBusy tells a device that asked to connect PIN-free that we are
	// not refusing it — we are over our handshake allowance right now and it
	// should try again shortly (RetryMS). Refusals stay silent, so a device
	// that is simply not enrolled learns nothing; this says only "ask later",
	// which any caller could have worked out by waiting anyway. Without it a
	// throttled owner is indistinguishable from an unenrolled one, and the
	// viewer tells someone they do not own a machine they do own.
	TypeOwnerBusy MessageType = "own_busy"
	// TypeDirQuery is sent by an owner device on a machine's owner-derived
	// directory channel, AFTER an own_init/own_resp handshake there has proven
	// ownership, to ask "what sessions are you running?". No payload.
	TypeDirQuery MessageType = "dir_query"
	// TypeDirResp is the directory host's reply: the machine's live session list
	// (and hostname) as a DirResponse JSON, encrypted under the channel's session
	// key (Data) so the relay never sees what's running. `reminal machines` and
	// the web Machines panel render it.
	TypeDirResp MessageType = "dir_resp"
	// TypeDirRename asks the directory host to rename one of the machine's live
	// sessions (from the Machines panel). Data is {"id","name","req_id"} encrypted
	// under the channel key — so, like new_session, only an authenticated owner can
	// issue it. The host drives the target session's local control socket. It
	// replies with a TypeDirRename echoing req_id and any error.
	TypeDirRename MessageType = "dir_rename"
	// TypeDirRevokeSelf asks the directory host to revoke the SENDING device's own
	// PIN-free access to this machine. Data is {"device_pub","sig","req_id"}
	// encrypted under the channel key; sig is over RevokeSelfTranscript so only the
	// device itself can revoke itself (no owner can revoke another). The host
	// tombstones the device and replies echoing req_id.
	TypeDirRevokeSelf MessageType = "dir_revoke_self"
	// TypeDirKill asks the directory host to terminate one of the machine's live
	// sessions (the Machines panel's kill action). Data is {"id","req_id"}
	// encrypted under the channel key — owner-gated like new_session/dir_rename.
	// The host SIGTERMs (then SIGKILLs) the target agent and replies echoing
	// req_id.
	TypeDirKill MessageType = "dir_kill"
	// TypeDirSleep asks the directory host to sleep, wake or keep awake one of
	// the machine's sessions (sleep.go). Data is {"id","act","req_id"}
	// encrypted under the channel key, act one of "sleep", "sleep_anyway",
	// "wake", "keep_awake", "keep_awake_off" — owner-gated like dir_kill. The
	// reply echoes req_id; a sleep refused for what it would end lists it
	// ("lose"), and a wake carries the session's last saved screen ("screen").
	TypeDirSleep MessageType = "dir_sleep"
	// TypeDirIntegrate asks the directory host about, or to run, `reminal
	// integrate` for the coding agents on the machine. Data is either
	// {"check":true} or {"apply":"claude","req_id"} encrypted under the channel
	// key — owner-gated like new_session, since applying edits the user's own
	// agent configs. The host runs its own binary's `integrate` subcommand and
	// replies with a TypeDirIntegrate echoing req_id: ok/error, the command's
	// output on apply, and the per-agent IntegrationStatus list either way.
	TypeDirIntegrate MessageType = "dir_integrate"
	// TypeDirFolders asks the directory host for the folders a typed folder
	// path could go on to, for a new session's folder field: Data is
	// {"path","req_id"} encrypted under the channel key ("~/Desk": the
	// folders in ~ whose names begin "Desk"). Only the folder typed so far is
	// read, never below it, its names capped. It replies with a
	// TypeDirFolders: {"req_id","folders":[names],"more"} or {"error"}.
	TypeDirFolders MessageType = "dir_folders"
	// TypeCopyAck is sent by the paste side of a rendezvous AFTER it has
	// received every chunk and written the file, to tell the source the
	// transfer landed. The source waits for it before closing — otherwise
	// closing right after the last chunk races (and on the network beats)
	// delivery of that chunk through the relay, silently truncating the
	// file. It also makes the source's "Sent." mean "the paste has it."
	TypeCopyAck MessageType = "copy_ack"
	// TypeKexConfirm is sent by the paste side of a `reminal copy`/`paste`
	// rendezvous after it unwraps the transfer key, to prove to the source
	// that it derived the same key (i.e. used the right code) BEFORE the
	// source streams any file bytes. Data is box.Encrypt of a fixed label
	// under the transfer key; the source decrypts and checks the label. A
	// wrong code fails the unwrap on the paste side and, even if a peer
	// forged a KexConfirm, fails this check on the source side — so a
	// wrong-code paste never receives ciphertext, it just burns an attempt.
	TypeKexConfirm MessageType = "kex_confirm"
	// TypeUpload carries an encrypted file from a viewer to the agent.
	// Payload (after decrypt) is JSON: {"name": "...", "content": "<base64>"}.
	TypeUpload MessageType = "upload"
	// TypeDownload carries an encrypted file from the agent to all
	// viewers (broadcast like TypeData), chunked the same way uploads are.
	// Payload after decrypt is JSON:
	//   {"download_id":"...", "index":0, "total":N, "name":"...",
	//    "content":"<base64 of this chunk>", "size":<total file bytes>}
	// Viewers buffer chunks by download_id and reassemble in index order
	// once all `total` chunks arrive. A single-chunk file (total<=1, or no
	// download_id from a legacy agent) is written straight to disk.
	TypeDownload MessageType = "download"
	// TypeNotify carries an encrypted user notification from the agent to
	// every viewer ("build done", "tests passed"). Payload after decrypt
	// is JSON: {"message": "..."}.
	TypeNotify MessageType = "notify"
	// TypeSpeech is agent→viewer: a line the agent says out loud with the
	// MCP speak tool, for a viewer that has voice on (internal/client/
	// speech.go). Payload after decrypt is JSON: {"text": "..."}.
	TypeSpeech MessageType = "speech"
	// TypeTurnText is agent→viewer: the agent's final text for a turn that
	// answered a line said out loud, sent while a viewer listens by voice,
	// unspoken (internal/client/speech.go). Payload after decrypt is JSON:
	// {"text": "...", "spoke": bool}, spoke = the agent spoke with the speak
	// tool in that turn. The page decides what to do with it.
	TypeTurnText MessageType = "turn_text"
	// TypeSpeechIn is viewer→agent, from a viewer with voice on. Data =
	// encrypted JSON {"kind":"listening","on":bool} (voice on, sent every
	// few seconds), {"kind":"said","text":"..."} (typed into the session
	// as "[voice] ..." and Return), {"kind":"part","text":"..."} (long talk
	// still going on, typed in as "[voice, continues] ..."), or
	// {"kind":"cut","text":"..."} (the person talked over it; text =
	// what they had heard).
	TypeSpeechIn MessageType = "speech_in"
	// Asking the person for a key without the agent seeing it (request_secret,
	// internal/client/secretask.go). All four travel sealed only; payloads
	// (after decrypt) are SecretAsk, SecretSeen, SecretAnswer and SecretDone.
	//
	// TypeSecretAsk is agent→viewer: what is asked, signed by the machine.
	TypeSecretAsk MessageType = "secret_ask"
	// TypeSecretSeen is viewer→agent: an owner device has the ask on screen.
	TypeSecretSeen MessageType = "secret_seen"
	// TypeSecretAnswer is viewer→agent: the value, encrypted to the ask's
	// one-time key, or a decline; either with an owner proof.
	TypeSecretAnswer MessageType = "secret_answer"
	// TypeSecretDone is agent→viewer: how the ask ended.
	TypeSecretDone MessageType = "secret_done"
	// TypeUploadAck is sent by the agent after a viewer-initiated upload
	// is written to disk. Broadcast to all viewers (so the originator
	// gets it back), but only the viewer whose upload_id matches will
	// react — by auto-typing the resolved absolute path into the shell
	// at the cursor, the way pasting a filename works on a desktop
	// terminal. Payload after decrypt is JSON:
	//   {"upload_id":"...", "path":"/Users/.../Downloads/reminal/foo.png"}
	TypeUploadAck MessageType = "upload_ack"

	// ---- Port-forward tunneling (RoleTunnel sessions) ----
	// These payloads are NOT end-to-end encrypted — the Worker needs to
	// route URL paths and serve a PIN gate, so it has to read them. Same
	// trust model as ngrok / cloudflared: the relay sees your HTTP.

	// TypeTunnelRegister is sent by the agent once on connect to declare
	// the local port it's proxying. Payload (Data, JSON):
	//   {"port": 3000, "pin_hash": "<bcrypt>", "public": false}
	// "public": true skips the PIN gate (use with care).
	TypeTunnelRegister MessageType = "tunnel_register"
	// TypeTunnelReq is the relay→agent envelope for a single incoming HTTP
	// request. Payload (Data, JSON):
	//   {"req_id":"abc","method":"GET","url":"/path?q=1",
	//    "headers":{"User-Agent":"...", ...}, "body":"<base64>"}
	// A request body too large for one relay message (the DO caps a WS message
	// near 1 MiB) sets "body_more":true and carries only the first chunk here;
	// the rest follow as TypeTunnelReqBody messages.
	TypeTunnelReq MessageType = "tunnel_req"
	// TypeTunnelWSOpened is the agent's reply once a proxied WebSocket's
	// BACKEND handshake has completed. Payload (Data, JSON):
	//   {"stream_id":"abc","subprotocol":"graphql-ws"}
	// The relay holds the visitor's 101 until this arrives so it can echo the
	// subprotocol the backend actually chose, rather than guessing from the
	// client's offer (which the backend may not have picked).
	TypeTunnelWSOpened MessageType = "tunnel_ws_opened"
	// TypeTunnelReqBody carries a follow-on chunk of a chunked request body.
	// Payload (Data, JSON): {"req_id":"abc","body":"<base64>","more":true}.
	// The final chunk sets "more":false (its body may be empty).
	TypeTunnelReqBody MessageType = "tunnel_req_body"
	// TypeTunnelResp is the agent→relay reply. Payload (Data, JSON):
	//   {"req_id":"abc","status":200,
	//    "headers":{"Content-Type":"text/html", ...},
	//    "body":"<base64>"}
	// A longer body streams as several, each with "more" (true: another
	// follows) and only the first with status and headers; the first also
	// carries "length" when the backend stated one, and a last one with
	// "error" ends the body as a failure.
	TypeTunnelResp MessageType = "tunnel_resp"
	// TypeTunnelRespAck is relay→agent, for a tunnel that advertised the
	// "resp_acks" cap and a request the relay marked "resp_acks": how many
	// bytes of a streamed response the visitor has taken, so the agent keeps
	// only a bounded window in flight. Payload (Data, JSON):
	//   {"req_id":"abc","acked":1048576}
	// or {"req_id":"abc","stop":true} once the visitor has gone.
	TypeTunnelRespAck MessageType = "tunnel_resp_ack"

	// ---- Port-forward WebSocket proxying ----
	// A visitor WebSocket to /p/<id>/… is multiplexed over the same tunnel
	// control socket as HTTP requests, keyed by a per-connection stream id.
	// This lets `reminal expose` proxy apps that need a live socket (Node-RED,
	// Jupyter, dev-server HMR, …), not just request/response HTTP.

	// TypeTunnelWSOpen is relay→agent: a visitor opened a WebSocket. The agent
	// dials the local backend and starts pumping frames. Payload (Data, JSON):
	//   {"stream_id":"abc","url":"/path?q=1","headers":{...}}
	TypeTunnelWSOpen MessageType = "tunnel_ws_open"
	// TypeTunnelWSData carries one WebSocket frame in EITHER direction (relay↔
	// agent). Payload (Data, JSON):
	//   {"stream_id":"abc","data":"<base64>","binary":false}
	TypeTunnelWSData MessageType = "tunnel_ws_data"
	// TypeTunnelWSClose tears a proxied WebSocket down from EITHER side (relay↔
	// agent). Payload (Data, JSON):
	//   {"stream_id":"abc","code":1000,"reason":"..."}
	// A code/reason are best-effort; an empty payload beyond stream_id is fine.
	TypeTunnelWSClose MessageType = "tunnel_ws_close"

	// ---- Window mirroring (view + control a host window in the browser) ----
	// Like uploads/downloads, every payload rides end-to-end encrypted in
	// Data as JSON; the relay forwards these opaquely (no relay changes).

	// TypeWindowList is bidirectional. Viewer→agent: a request with empty
	// Data ("what windows are open?"). Agent→viewer: the reply, Data =
	// encrypted JSON
	// {"windows":[{"id","app","title","icon","x","y","w","h"}, ...]}.
	// icon is an optional PNG data URL supplied by backends that can resolve it.
	TypeWindowList MessageType = "window_list"

	// TypeWindowNotes carries the agent→viewer note list for annotated windows —
	// the same notes the desktop badge shows. Data = encrypted JSON
	// {"notes":{"<windowID>":[{"id","status","title","body","author","ts"},…]}}.
	// Machine-scoped on purpose: a note belongs to a window, not to whichever
	// session's agent happened to publish it, so every viewer on this machine
	// sees the same thing the badge does.
	TypeWindowNotes MessageType = "window_notes"

	// TypeWindowNoteAct is viewer→agent: act on one note the same ways the
	// desktop badge offers. Data = encrypted JSON
	// {"window":"<id>","id":"<noteID>","action":"handback|dismiss|dismiss_all"}.
	TypeWindowNoteAct MessageType = "window_note_act"
	// TypeWindowCtl is viewer→agent. Data = encrypted JSON
	// {"action":"start"|"stop","id":"<window id>"}. "start" begins streaming
	// periodic JPEG frames of that window; "stop" ends the current stream.
	// "bands":1 on a start: this viewer can draw a changed band.
	TypeWindowCtl MessageType = "window_ctl"
	// TypeWindowFrame is agent→viewer. Data = encrypted JSON
	// {"id","w","h","img":"<base64 JPEG>"} — one captured frame of the
	// window the viewer asked to stream. With "bw" it is a changed band
	// instead: img is the rectangle bx,by,bw×bh of an fw×fh picture, to draw
	// over the frame whose seq is "base" (sent only to viewers that said
	// "bands":1).
	TypeWindowFrame MessageType = "window_frame"
	// TypeWindowInput is viewer→agent. Data = encrypted JSON describing a
	// mouse/keyboard event to inject into the streamed window, e.g.
	// {"kind":"click","x":0.5,"y":0.3} (x/y are 0..1 fractions of the
	// window) or {"kind":"key","text":"a"} / {"kind":"key","special":"return"}.
	TypeWindowInput MessageType = "window_input"
	// TypeWindowAck is viewer→agent. Data = encrypted JSON {"id","seq"}. The
	// viewer sends one after it has decoded+rendered a frame; the agent won't
	// send the next frame for that window until the previous one is acked (or a
	// short timeout elapses). This bounds in-flight frames to ~1 so latency can't
	// accumulate on a slow link, and paces the frame rate to what the viewer can
	// actually consume.
	TypeWindowAck MessageType = "window_ack"

	// TypeAppList is bidirectional. Viewer→agent: an empty-Data request ("what
	// apps can I launch?"). Agent→viewer: the reply, Data = encrypted JSON
	// {"apps":[{"id","name","icon"}, ...]} of installed apps, or
	// {"unsupported":"..."}. icon is optional for backend compatibility.
	TypeAppList MessageType = "app_list"
	// TypeAppOpen is viewer→agent. Data = encrypted JSON {"id":"<app id>"} —
	// launch (or foreground) that app so its window shows up in the window list.
	TypeAppOpen MessageType = "app_open"
	// TypeWindowClose is viewer→agent. Data = encrypted JSON {"id":"<window id>"}
	// — close that window ON THE HOST OS (not just stop mirroring it): a real
	// close request to the window (AXCloseButton on macOS, _NET_CLOSE_WINDOW via
	// wmctrl on Linux, WM_CLOSE on Windows), so the app gets its normal
	// "save changes?" chance rather than being killed. Best-effort; a stale id
	// no-ops. Distinct from window_ctl{stop}, which only ends the local stream.
	TypeWindowClose MessageType = "window_close"

	// TypeHostInfo is bidirectional. Viewer→agent: an empty-Data request ("tell
	// me about the machine you're on"). Agent→viewer: the reply, Data =
	// encrypted JSON of internal/client HostInfo (hostname, OS, arch, CPU model
	// + cores, total/used memory, uptime, load average, and the session PIN so
	// an owner-connected viewer can share). Rides E2E-encrypted in Data like
	// the window messages; the relay forwards it opaquely.
	TypeHostInfo MessageType = "host_info"

	// TypeNewSession is bidirectional. Viewer→agent: a request to spawn a fresh
	// detached headless reminal on the host (Data = encrypted JSON
	// {"name":"…","cwd":"…"}, both optional). cwd is the absolute directory
	// to start the new shell in; omitted or empty keeps the previous default
	// (home when the host is at "/", else inherit). Agent→viewer: the reply,
	// Data = encrypted JSON {"id":"…","pin":"…"} or {"error":"…"} — the viewer
	// then connects to the new session. No new capability: a viewer with shell
	// access could already run `reminal new`; this just makes it one tap.
	TypeNewSession MessageType = "new_session"

	// TypeChangelog is bidirectional. Viewer→agent: an empty-Data request for
	// the release notes between the host's version and the newest one.
	// Agent→viewer: Data = encrypted JSON {"current":"3.5.4","releases":[…],
	// "error":"…"}. The notes cannot come from the host's own binary — a
	// machine on 3.5.4 has no 3.5.6 file — so the host fetches them, which is
	// also why this is a separate request rather than a field on host_info:
	// it costs a network round trip and should only happen when someone opens
	// the panel. The Host panel sends it on open: the reply is also how the
	// panel learns whether a newer version exists, because the offer and the
	// notes come from one release feed on the host and must not disagree.
	TypeChangelog MessageType = "changelog"

	// TypeUpgrade is bidirectional. Viewer→agent: an empty-Data request to
	// upgrade the host's binary and hot-restart every session on it.
	// Agent→viewer: one message per step, Data = encrypted JSON
	// {"stage":"download|install|restart|done","pct":38,"detail":"…",
	// "version":"3.6.0","error":"…"} — a stream rather than one reply because
	// the whole point is watching it happen.
	//
	// No new capability: a viewer that can send this already has shell access
	// on the host and could run `reminal upgrade && reminal restart --all`
	// itself. Same argument as TypeNewSession.
	TypeUpgrade MessageType = "upgrade"

	// TypeSwitchChannel asks a machine to move onto another channel's newest
	// build, and restart every session onto it the way an upgrade does.
	// Viewer→machine channel only: Data = encrypted JSON {"channel":…,
	// "manifest":<URL>,"proof":<owner proof over both>}. Progress comes back as
	// TypeUpgrade steps. Advertised in a machine's caps, so a caller can tell a
	// machine able to switch from one that must be updated first.
	TypeSwitchChannel MessageType = "switch_channel"

	// TypeHelperAct is the Windows helper's only request and reply, on the
	// helper's own channel (never a session's or the machine channel's).
	// Viewer→helper: Data = encrypted JSON {"req_id", "act": <an act signed
	// by an owner device>}. Helper→viewers: Data = encrypted JSON
	// {"req_id", "ok", "error", ...the command's answer}, or a notice
	// {"notice"} when a control session starts or ends.
	TypeHelperAct MessageType = "helper_act"

	// TypeHelperInstall is bidirectional, on the machine channel only (never
	// a session's: its last step carries a pairing code): the Host panel's
	// "Set up full control". Viewer→agent: Data = encrypted JSON {"req_id",
	// "proof": an owner proof for "helper_install", "pending"}. A code a
	// setup run at the PC left waiting is the answer (done); else a pending
	// ask is answered none, and a press runs full control's setup, which
	// asks the person at the PC before it changes anything. Agent→viewer:
	// one message per step, Data = encrypted JSON {"req_id","stage":
	// "asking|done|declined|busy|failed|unsupported|none","code":"…",
	// "error":"…"}, code (on done) the pairing code the setup ends with.
	TypeHelperInstall MessageType = "helper_install"

	// ---- WebRTC signaling (peer-to-peer frame transport) ----
	// Window frames are high-volume; when a viewer and agent can open a
	// WebRTC DataChannel, frames (and their acks) flow directly peer-to-peer
	// instead of through the relay, which bills each forwarded message. These
	// types carry only the handshake — a few messages per connection — and ride
	// end-to-end encrypted in Data (JSON) exactly like the window messages.
	// Because the payload is sealed under the PIN-authenticated session key, a
	// malicious relay can't tamper with the SDP/ICE (and thus can't MITM the
	// DTLS connection). Each carries a "peer" id (viewer-chosen, like kex ex_id)
	// so the agent runs one PeerConnection per viewer and each side ignores
	// signaling addressed to a different peer.

	// TypeWebRTCHello is viewer→agent: "I can do WebRTC — send me an offer."
	// Data = encrypted JSON {"peer":"<id>"}.
	TypeWebRTCHello MessageType = "webrtc_hello"
	// TypeWebRTCOffer is agent→viewer. Data = encrypted JSON
	// {"peer":"<id>","sdp":"<offer SDP>"}.
	TypeWebRTCOffer MessageType = "webrtc_offer"
	// TypeWebRTCAnswer is viewer→agent. Data = encrypted JSON
	// {"peer":"<id>","sdp":"<answer SDP>"}.
	TypeWebRTCAnswer MessageType = "webrtc_answer"
	// TypeWebRTCICE is bidirectional (trickle ICE). Data = encrypted JSON
	// {"peer":"<id>","candidate":"<candidate>","mid":"<sdpMid>","line":<idx>}.
	TypeWebRTCICE MessageType = "webrtc_ice"
)

type Message struct {
	Type      MessageType `json:"type"`
	SessionID string      `json:"session_id,omitempty"`
	Role      Role        `json:"role,omitempty"`
	Data      string      `json:"data,omitempty"`
	Pin       string      `json:"pin,omitempty"`
	PinHash   string      `json:"pin_hash,omitempty"`
	// Token is the agent's high-entropy reattach credential (Level B). It
	// replaces pin_hash so the relay never holds any PIN-derived, offline-
	// crackable value. A new agent sends this on register; on a legacy session
	// it also sends pin_hash once to prove control while migrating to token.
	Token string `json:"token,omitempty"`
	// Cols and Rows are a terminal size: inside a sealed resize, and also,
	// optionally, on a viewer's resume (unsealed), the size its terminal
	// measures. The agent never resizes the PTY to a resume's size; it only
	// sends that viewer's first screen without waiting for its sealed size
	// when that size would resize nothing. Absent: a page from before it.
	Cols uint16 `json:"cols,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
	// Viewer is a stable per-tab id on encrypted resize reports, so the
	// agent can take min(width)×min(height) across everyone currently
	// attached. Absent on viewers older than this field: those share a
	// single anonymous slot (last anonymous report wins that slot).
	Viewer string `json:"viewer,omitempty"`
	// Away, on a viewer's resize report: its terminal is out of sight — the
	// tab hidden, or another view over it. Still attached, not looking.
	Away    bool   `json:"away,omitempty"`
	Error   string `json:"error,omitempty"`
	Seq     uint64 `json:"seq,omitempty"`
	FromSeq uint64 `json:"from_seq,omitempty"`
	// Snap, on a resume: the snapshot this viewer can take when one is owed
	// ("gz+parts": TypeSnapshotPart, addressed to its Viewer id). Absent: a
	// plain snapshot frame, as always.
	Snap string `json:"snap,omitempty"`
	// SnapAck, on a resume with Snap "gz+parts": the viewer paints the screen
	// first and acknowledges parts (TypeSnapshotAck), so they can be paced
	// behind its live output. Absent: the parts all go at once, as always.
	SnapAck bool `json:"snap_ack,omitempty"`
	// Count carries the live viewer count when the relay sends a presence
	// event (TypeConnected / TypeClosed) to the agent, so the host can
	// show "(N active)" without tracking churn itself.
	Count int `json:"count,omitempty"`
	// Why, on a viewer's TypeAuth, is why the page dialled this socket (it
	// gave the one before up: "no echo", "back"...). On the TypeClosed the
	// relay sends the agent when a viewer socket closes: Why is that socket's
	// own, RedialWhy the reason the page gave for its latest dial since (the
	// redial that followed), with CloseCode, CloseReason and IdleMS (the time
	// since that socket last sent anything), so the machine can log why
	// viewers' sockets go. All optional: a relay or page that predates them
	// leaves them out.
	Why         string `json:"why,omitempty"`
	RedialWhy   string `json:"redial_why,omitempty"`
	CloseCode   int    `json:"close_code,omitempty"`
	CloseReason string `json:"close_reason,omitempty"`
	IdleMS      int64  `json:"idle_ms,omitempty"`
	// ExID is the per-handshake correlation ID used by TypeKexInit /
	// TypeKexResp. Hex-encoded so it's safe to read off the wire.
	ExID string `json:"ex_id,omitempty"`
	// Wrap carries the AES-GCM-wrapped session key in TypeKexResp,
	// base64-encoded.
	Wrap string `json:"wrap,omitempty"`
	// Owner-connect fields (TypeOwnerInit / TypeOwnerResp), all base64. The
	// ephemeral X25519 keys ride in Data (same as the PIN path). DevicePub +
	// DeviceSig authenticate the device to the agent; MachinePub + MachineSig
	// authenticate the machine to the device.
	DevicePub  string `json:"device_pub,omitempty"`
	DeviceSig  string `json:"device_sig,omitempty"`
	MachinePub string `json:"machine_pub,omitempty"`
	MachineSig string `json:"machine_sig,omitempty"`
	// RetryMS is how long a TypeOwnerBusy asks the device to wait before it
	// tries the handshake again, in milliseconds.
	RetryMS int `json:"retry_ms,omitempty"`
	// Sealed frames (TypeSealed). Inner is the wrapped message's type, Stream
	// the sender's stream (0 for the agent), Ctr its position in that stream.
	Inner  MessageType `json:"inner,omitempty"`
	Stream uint32      `json:"stream,omitempty"`
	Ctr    uint64      `json:"ctr,omitempty"`
	// Relay, on the hosted relay's auth_ok to an agent: where the session is
	// served (RelayPlace). Absent from a relay that does not say.
	Relay *RelayPlace `json:"relay,omitempty"`
	// Frames, on a viewer's pake_init / own_init, says it can use sealed
	// frames (1). Seal, on the agent's answer, is the encrypted stream and
	// counter it is to use (crypto.SealSealInfo); absent from an agent that
	// predates sealed frames.
	Frames int    `json:"frames,omitempty"`
	Seal   string `json:"seal,omitempty"`
	// FramesData and FramesSig carry the same offer bound into what is
	// authenticated, beside the unbound form an agent from before it answers:
	// on a pake_init, the CPace element made with the sid that names sealed
	// frames (crypto.FramesLabel); on an own_init, the device's signature over
	// the transcript that names them. An agent that knows them answers that
	// form, sealed, with its answer to the offer bound in too.
	FramesData string `json:"frames_data,omitempty"`
	FramesSig  string `json:"frames_sig,omitempty"`
	// Src, on a pake_init the relay forwards, is an opaque tag for the
	// address it came from, set by the relay (any value a viewer sent is
	// replaced), so the agent can pace handshakes per source.
	Src string `json:"src,omitempty"`
}

// unsealed are the messages that are never wrapped in TypeSealed: the relay's
// own, the handshakes that set up the session key, keepalives, and resume
// (which carries nothing but a number).
var unsealed = map[MessageType]bool{
	TypeAuth: true, TypeAuthOK: true, TypeRegister: true, TypeJoin: true,
	TypeConnected: true, TypeError: true, TypePing: true, TypePong: true,
	TypeClosed: true, TypeResume: true, TypeAgentOnline: true, TypeAgentOffline: true,
	TypeKexInit: true, TypeKexResp: true, TypePakeInit: true, TypePakeResp: true,
	TypeOwnerInit: true, TypeOwnerResp: true, TypeOwnerBusy: true,
	TypePakeBusy: true, TypeSealed: true, TypeViewerProven: true,
}

// ReadOnlyRequest reports whether a message of type t, sent with no payload,
// only asks for something to be sent back: a client from before sealed frames
// sends these bare, and answering one changes nothing.
func ReadOnlyRequest(t MessageType) bool {
	switch t {
	case TypeDirQuery, TypeWindowList, TypeAppList, TypeHostInfo, TypeChangelog:
		return true
	}
	return false
}

// Sealable reports whether a session message of type t travels sealed when
// both ends support it.
func Sealable(t MessageType) bool { return t != "" && !unsealed[t] }

// DirSession is one live session as reported by a machine's directory host. It
// deliberately OMITS the PIN — an owner reaches sessions PIN-free, and the PIN
// must never leak onto the directory channel.
type DirSession struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Cwd      string `json:"cwd,omitempty"`
	Title    string `json:"title,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Port     int    `json:"port,omitempty"`
	Headless bool   `json:"headless,omitempty"`
	Viewers  int    `json:"viewers,omitempty"`
	IdleSecs int64  `json:"idle_secs,omitempty"` // seconds since last PTY activity
	// Attn is the detected attention state of the session's foreground agent:
	// "working", "input" (awaiting the user), "done", "logged-out" (its agent
	// needs a login) or "limited" (held back by its service's limit). Empty
	// for a bare shell or a host too old to report it. Lets the fleet view
	// show which session needs you. See internal/client/attention_probe.go (writer side).
	Attn string `json:"attn,omitempty"`
	// ResetsAt is, while Attn is "limited", when the agent's limit resets
	// (unix seconds), as its notice said; zero when it did not say.
	ResetsAt int64 `json:"resets_at,omitempty"`
	// Shells is how many shells the session's harness still has running, beside
	// Attn rather than folded into it — "done · 1 shell" is a finished turn that
	// left work going, which is not the same as nothing to come back for.
	Shells int `json:"shells,omitempty"`
	// Agents is how many subagents of its own the session's harness still has
	// running in the background, beside Shells.
	Agents int `json:"agents,omitempty"`
	// Other is the rest of the background work it still has running, by kind
	// as the harness names it ("monitor", "background terminal"), beside
	// Shells; a reader shows it under session.CleanKind's bounds.
	Other map[string]int `json:"other,omitempty"`
	// Scheduled is how many jobs it has set to run later (session.Scheduled):
	// never counted with the work above. ScheduledNext is when the soonest
	// fires (unix seconds), when its harness said; zero when not.
	// ScheduledAt is when its harness said them (unix seconds).
	Scheduled     int   `json:"scheduled,omitempty"`
	ScheduledNext int64 `json:"scheduled_next,omitempty"`
	ScheduledAt   int64 `json:"scheduled_at,omitempty"`
	// Fg is the program in the session's foreground ("bash", "claude",
	// "python3") — what says whether an agent or a plain terminal is there.
	Fg string `json:"fg,omitempty"`
	// FgSince is when Fg last changed (unix seconds): roughly when the
	// foreground program was started. Against IntegrationStatus.ConfigMtime it
	// says whether a running agent predates its reminal setup and so still
	// lacks the tools until it is restarted. Zero from hosts too old to report.
	FgSince int64 `json:"fg_since,omitempty"`
	// Asleep: the session sleeps (`reminal sleep`): its processes ended, its
	// record kept, and it wakes as itself, on the same id and PIN, when it
	// is woken. SleptAt is when (unix seconds); Dropped, what the person let
	// go of by sleeping it anyway (a job that was running in it).
	Asleep  bool     `json:"asleep,omitempty"`
	SleptAt int64    `json:"slept_at,omitempty"`
	Dropped []string `json:"dropped,omitempty"`
	// SearchHits is filled when the directory query carried a regex: snippets
	// from this session's live scrollback. Omitted on a plain listing, and by
	// hosts that do not search yet (they still return the session list).
	SearchHits []string `json:"search_hits,omitempty"`
	// Transcript is filled when the query asked for this session's scrollback
	// dump (stripped ANSI, tail-capped). TranscriptOK distinguishes "host is
	// old and ignored the request" from "host answered, buffer was empty".
	Transcript          string `json:"transcript,omitempty"`
	TranscriptTruncated bool   `json:"transcript_truncated,omitempty"`
	TranscriptOK        bool   `json:"transcript_ok,omitempty"`
}

// IntegrationStatus is what `reminal integrate --check` knows about one coding
// agent on a machine: whether it is on PATH, whether its config registers a
// reminal MCP server, whether that registration points at THIS reminal, and how
// to restart it without losing the conversation. Produced by the CLI (--json)
// and carried over the machine channel in a TypeDirIntegrate reply.
type IntegrationStatus struct {
	Bin  string `json:"bin"`  // the agent's binary name, e.g. "claude"
	Name string `json:"name"` // human label, e.g. "Claude Code"
	// Installed is whether the binary was found on the user's PATH.
	Installed bool `json:"installed"`
	// Integrated is whether the agent's config registers reminal's MCP server;
	// Current whether that registration names this very reminal binary (an
	// entry left by an older install elsewhere is integrated but not current).
	Integrated bool `json:"integrated"`
	Current    bool `json:"current"`
	// Hooks is whether reminal's attention hooks are installed; HooksWanted is
	// whether this agent supports them at all.
	Hooks       bool `json:"hooks"`
	HooksWanted bool `json:"hooks_wanted"`
	// Speak is whether the agent's own permissions allow reminal's speak
	// tool without asking (and, for Qwen Code, load reminal's tools up
	// front); SpeakWanted whether integrate sets that for this agent.
	Speak       bool `json:"speak,omitempty"`
	SpeakWanted bool `json:"speak_wanted,omitempty"`
	// Known is false when reminal cannot read this agent's registration back
	// (no config format it understands) — Integrated is then meaningless.
	Known bool `json:"known"`
	// Config is the file consulted (~-relative) and ConfigMtime its last
	// modification time (unix seconds), 0 when it does not exist. A running
	// agent that started before ConfigMtime has not loaded this setup yet.
	Config      string `json:"config,omitempty"`
	ConfigMtime int64  `json:"config_mtime,omitempty"`
	// Restart is how to restart this agent so the same conversation continues
	// ("quit with /exit, then run claude --continue"); shown to the user
	// after a setup, since only a fresh start loads the tools.
	Restart string `json:"restart,omitempty"`
	// Resume is the bare command that starts the agent on its previous
	// conversation ("claude --continue"), for a viewer that lays the restart
	// out as steps of its own.
	Resume string `json:"resume,omitempty"`
	// Since is when reminal last set this agent up here (unix seconds), 0
	// when unknown. Unlike ConfigMtime it moves only on a setup — an agent's
	// config file may be its live state file too — so it is what a running
	// copy's start time should be compared with.
	Since int64 `json:"since,omitempty"`
	// Error is a read failure (unreadable config), not "not integrated".
	Error string `json:"error,omitempty"`
}

// MachineStats is what a machine says about itself as a machine — not about
// any one session on it. One definition: a session's host_info embeds it, and
// the machine channel's directory reply carries it, so the Host panel and the
// machine cards read the same numbers from the same sampler.
type MachineStats struct {
	OS       string  `json:"os"`   // friendly: "macOS", "Linux", "Windows"
	Arch     string  `json:"arch"` // arm64, amd64, …
	CPUModel string  `json:"cpu_model,omitempty"`
	CPUs     int     `json:"cpus"`
	MemTotal uint64  `json:"mem_total,omitempty"` // bytes
	MemUsed  uint64  `json:"mem_used,omitempty"`  // bytes
	Uptime   int64   `json:"uptime,omitempty"`    // seconds up: since boot (on Linux, since PID 1 started: a container's start)
	Load1    float64 `json:"load1,omitempty"`
	Load5    float64 `json:"load5,omitempty"`
	Load15   float64 `json:"load15,omitempty"`
	// CPUPercent is real CPU utilization (0..100), the "% busy" Activity
	// Monitor / top show — NOT load/cores. A pointer so a viewer can tell
	// "unknown/unsupported" (nil: a platform without a sampler, or the very
	// first Linux sample that has no delta yet) from a genuine 0%.
	CPUPercent *float64 `json:"cpu_pct,omitempty"`
	// Version is the reminal this machine runs; Update is the newest release
	// its last check saw, empty when current or never checked. Channel is the
	// line the build is on, so a viewer can say which beside the number.
	Version string `json:"version,omitempty"`
	Update  string `json:"update,omitempty"`
	Channel string `json:"channel,omitempty"`
	// UpdatedBy names who puts a new reminal on this machine when it is not
	// reminal itself (updater.UpdatedByEnv): a viewer says so in place of
	// checking for, or offering, an update. Empty: it updates itself.
	UpdatedBy string `json:"updated_by,omitempty"`
}

// DirResponse is the encrypted payload of a TypeDirResp: the machine's hostname
// (so owners can auto-name it) and its live sessions.
type DirResponse struct {
	Hostname string       `json:"hostname,omitempty"`
	Sessions []DirSession `json:"sessions"`
	// Caps are the requests this build answers on the machine channel, so a
	// caller can tell what a machine can do before asking it. Builds differ —
	// an older one lacks what was added since, and a build may carry more than
	// this one — and until now the only way to find out was to ask and wait
	// for a silence. Derived from what the agent actually accepts, so it can
	// never claim something it would not answer.
	Caps []string `json:"caps,omitempty"`
	// ServiceDown: this machine's reminal service is installed but not
	// running, so a session answers for it now and the machine shows offline
	// once no session is open. Set only by a session serving the channel in
	// its place; omitted by the daemon and by older builds.
	ServiceDown bool `json:"service_down,omitempty"`
	// ReqID is the req_id of the query this reply answers, and Tagged says
	// this build puts it there — set on every reply, a plain listing's too.
	// Every owner on the channel hears every reply, so a caller that asked
	// for something takes only the reply carrying its own id: another
	// owner's listing has none, and is not its answer. Untagged replies are
	// from builds older than this, which a caller has to judge by what they
	// hold.
	ReqID  string `json:"req_id,omitempty"`
	Tagged bool   `json:"tagged,omitempty"`
	// KeysOK/KeysError are set when the query asked to inject keystrokes into
	// one session. Omitted by older hosts (they still return the session list).
	KeysOK    bool   `json:"keys_ok,omitempty"`
	KeysError string `json:"keys_error,omitempty"`
	// Restart* are set when the query asked to hot-restart this machine's
	// sessions. Omitted by older hosts, which ignore the request and still
	// return the session list — so a caller must read RestartOK, never the
	// absence of an error, as proof the restart happened.
	RestartOK    bool   `json:"restart_ok,omitempty"`
	RestartError string `json:"restart_error,omitempty"`
	RestartCount int    `json:"restart_count,omitempty"`
	// Open* answer a query that named ONE exposed port (dirQueryReq.OpenID):
	// its public link and the PIN its gate asks for, so an owner can open a
	// forwarded app in one click instead of finding the URL and typing the PIN.
	//
	// This is deliberately a per-click lookup rather than a field on every
	// DirSession. The session list is cached in the viewer's IndexedDB, so a PIN
	// carried in the listing would be written to disk in every browser that ever
	// opened the machines panel. Answering only when asked keeps the PIN out of
	// that cache, and keeps the promise DirSession makes about the listing.
	//
	// Owner-only by construction: dir_query is in dirChannelOnly, so a session's
	// PIN guests can never reach this. Anything that starts answering directory
	// queries on a session channel must not answer this one.
	OpenURL   string `json:"open_url,omitempty"`
	OpenPIN   string `json:"open_pin,omitempty"`
	OpenError string `json:"open_error,omitempty"`
	// Push answers a query that carried a phone-alert request (subscribe,
	// update rules, unsubscribe, read back, send a test): the phone's current
	// standing with this machine. Owner-only by the same construction as Open*.
	// Absent from hosts too old to send alerts, which the page reads as
	// "this machine can't notify you yet".
	Push *DirPush `json:"push,omitempty"`
	// Battery* describe the machine's power state when it answered. A machine
	// with no battery — desktop, VM, server — and any host too old to report
	// omit all three, and the UI then shows no battery at all: absence is the
	// signal, so there is no "unknown" state anyone has to render.
	//
	// BatteryPct is a pointer because 0% is a real and alarming reading that
	// must not collapse into "not reported" the way an omitempty int would.
	// Stats is the machine's own vitals, from the same sampler the Host panel
	// reads. Sent by a machine channel served by a daemon new enough to be an
	// Agent; absent from older hosts, which the cards must treat as "unknown",
	// not as zero.
	Stats      *MachineStats `json:"stats,omitempty"`
	BatteryPct *int          `json:"battery_pct,omitempty"`
	// BatteryState is "charging", "discharging" or "charged" (on mains and
	// full). Three states rather than a bool: "on AC at 100%" and "on AC
	// climbing through 80%" read differently to a human.
	BatteryState string `json:"battery_state,omitempty"`
	// BatteryMins is the OS's own estimate of minutes remaining — to empty
	// while discharging, to full while charging. 0 means the OS declined to
	// estimate, which it does for a minute or two after any power change.
	BatteryMins int `json:"battery_mins,omitempty"`
	// RetryMS: the request was over this machine's allowance; asked again
	// after this many ms, it is answered.
	RetryMS int `json:"retry_ms,omitempty"`
}

// DirPush is one phone's standing with one machine's alerts. Rules is the
// machine's own JSON shape, carried opaquely so this package does not need to
// know the rule set to relay it.
type DirPush struct {
	ReqID      string          `json:"req_id,omitempty"`
	Subscribed bool            `json:"subscribed"`
	Rules      json.RawMessage `json:"rules,omitempty"`
	TestSent   bool            `json:"test_sent,omitempty"`
	// Tokened: this phone's alerts here are bound to this machine (it has
	// the token the relay sent the phone). Subscribed without it, the page
	// offers to renew them.
	Tokened bool `json:"tokened,omitempty"`
	// Tokens: this machine takes an alerts token (op "token"); an older one
	// says nothing of tokens, and is not asked to renew.
	Tokens bool   `json:"tokens,omitempty"`
	Error  string `json:"error,omitempty"`
}

// RelayPlace is where on its network the hosted relay serves a session, as
// the codes it names its locations by (three capital letters): At, where
// the session's relay object runs, and Edge, where this agent's connection
// came in. The object is made where the session was first registered and
// stays there, so a machine that has moved since is served by way of a place
// far from it: this is what shows it. A diagnostic; nothing is decided by it.
type RelayPlace struct {
	At   string `json:"at,omitempty"`
	Edge string `json:"edge,omitempty"`
}

// Clean is p with anything that is not a location's code left out, or nil
// when nothing is left: it comes from the relay, and is shown to a person.
func (p *RelayPlace) Clean() *RelayPlace {
	if p == nil {
		return nil
	}
	code := func(s string) string {
		if len(s) != 3 {
			return ""
		}
		for _, c := range s {
			if c < 'A' || c > 'Z' {
				return ""
			}
		}
		return s
	}
	out := RelayPlace{At: code(p.At), Edge: code(p.Edge)}
	if out.At == "" && out.Edge == "" {
		return nil
	}
	return &out
}
