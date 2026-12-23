// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"
	"reminal/internal/protocol"
)

// rtcAPI makes the agent's peer connections. They carry DataChannels only
// (frames, ctl, input) — no RTP media — so they get no codecs and no RTP
// interceptors: pion's defaults (NACK, RTCP reports, TWCC, …) run timers of
// their own that woke an agent dozens of times a second for each viewer,
// with nothing to do.
var rtcAPI = webrtc.NewAPI(
	webrtc.WithMediaEngine(&webrtc.MediaEngine{}),
	webrtc.WithInterceptorRegistry(&interceptor.Registry{}),
	webrtc.WithSettingEngine(rtcSettings(runtime.GOOS)),
)

// rtcSettings is how peer connections are set up on goos. On Windows they
// take no part in local name lookup (mDNS): that binds UDP port 5353 on
// every interface, and a bind to a set port by a program the firewall has
// no rule for brings up the Windows Firewall question ("allow public and
// private networks to access this app?"). It stayed on top, and while it was
// up Windows dropped every click reminal sent into a mirrored window. The
// sockets a connection itself uses are on ports the system picks, which ask
// nothing. A browser gives its address on the local network only as a
// ".local" name, which the lookup was there to resolve: on Windows the
// system resolves those names itself, so they are asked of it instead
// (addRemoteCandidate), and a viewer on the same network still connects
// directly.
func rtcSettings(goos string) webrtc.SettingEngine {
	var se webrtc.SettingEngine
	if goos == "windows" {
		se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	}
	se.SetSCTPRTOMax(rtcSCTPRTOMax)
	return se
}

// rtcSCTPRTOMax caps how long the machine's side of a peer waits before it
// sends again what its viewer has not acknowledged. pion doubles that wait
// on every timeout, up to 60 s by default: a phone's link that froze for a
// few seconds (every packet lost, then back) found the machine backed off,
// and its terminal was heard again only at the next retransmission.
//
// Set equal to pion's RTO floor (1 s): the RTO is then 1 s, and the cap's
// only effect is that it no longer doubles while a link is frozen. It never
// sets the RTO below what pion itself takes as its minimum. It is the
// whole association's (frames, ctl, input and term share it) and the
// sender's own timer, not negotiated: a viewer's browser keeps its own. On
// a path whose round trip (with its variance) is over 1 s, chunks are sent
// again before their acknowledgement can arrive, as pion's floor does too.
//
// Measured (TestFreezeRecoveryTable, the machine's output to a browser's
// viewer, from the link's return after a 3-5 s freeze): uncapped 0.7-1.1 s;
// capped at 500 ms about 10 ms (one run of six 560 ms); capped at 1 s
// 2 ms to 1.0 s.
//
// The ICE timeouts stay pion's (disconnected after 5 s, failed 25 s later):
// a peer is torn down only on Failed or Closed (handleWebRTCHello), so a
// 3-5 s freeze never tears one down.
const rtcSCTPRTOMax = time.Second

// rtcProbeWindow is how long a connected-but-unconfirmed DataChannel is probed
// (frames sent over both it and WS) before we give up on it. A channel that
// hasn't delivered a single frame in this long — the cellular-MTU case — is
// closed so we stop wasting sends on it; the viewer re-negotiates later.
const rtcProbeWindow = 8 * time.Second

// rtcHandshakeTimeout bounds how long a freshly-offered peer may sit before its
// DataChannel opens. A viewer that requests an offer but never answers (crashed
// tab, flaky mobile, or a viewer spamming hellos with distinct peer ids) leaves
// a PeerConnection stuck in "new" — pion never fires Failed without a remote
// description, and rtcSinks only reaps peers that DID open — so nothing else
// collects it until the last viewer leaves. This reaps the un-opened peer.
const rtcHandshakeTimeout = 30 * time.Second

// Window frames are the relay's heaviest traffic, and the Cloudflare relay
// bills every forwarded WebSocket message as a request. When a viewer can open
// a WebRTC DataChannel, frames (and their acks) flow directly peer-to-peer over
// DTLS instead, taking the relay out of the hot path entirely — the relay only
// carries the handshake (a few messages) and stays the reliable fallback if the
// peer connection never forms.
//
// Trust: the SDP offer/answer and ICE candidates ride end-to-end encrypted in
// the existing session channel (sealed under the PIN-authenticated key), so the
// relay can't tamper with the DTLS fingerprints and therefore can't MITM the
// connection. Frames on the DataChannel are DTLS-protected, so they don't need
// the app-layer AES-GCM the WS path uses.

// STUN discovers each peer's public address so most connections go direct; a
// TURN server relays the (still DTLS-encrypted) media for peers that can't punch
// through — cellular CGNAT, strict firewalls. TURN is opt-in so no credentials
// live in the public frontend; the agent hands its ICE config to the viewer over
// the encrypted signaling channel (see iceConfig), so credentials never touch
// the served HTML. Configure EITHER:
//   - Cloudflare TURN (ephemeral creds): REMINAL_TURN_CF_KEY + REMINAL_TURN_CF_TOKEN
//   - a static server: REMINAL_TURN (comma-separated urls) + REMINAL_TURN_USER/_PASS
// With neither we're STUN-only and un-punchable peers stay on the WS relay.

// iceServerJSON is the wire form of one ICE server — it matches both the
// browser's RTCIceServer and Cloudflare's credential-API response, so servers
// round-trip straight through to the viewer.
type iceServerJSON struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// iceConfig returns the ICE servers for a new connection in both the agent's
// (pion) and the viewer's (JSON) form, from one source so both peers use the
// same servers.
func iceConfig() ([]webrtc.ICEServer, []iceServerJSON) {
	js := iceServersJSON()
	pion := make([]webrtc.ICEServer, 0, len(js))
	for _, s := range js {
		ice := webrtc.ICEServer{URLs: s.URLs}
		if s.Username != "" {
			ice.Username = s.Username
			ice.Credential = s.Credential
			ice.CredentialType = webrtc.ICECredentialTypePassword
		}
		pion = append(pion, ice)
	}
	return pion, js
}

func iceServersJSON() []iceServerJSON {
	if cf, ok := cloudflareICE(); ok {
		return cf
	}
	stun := iceServerJSON{URLs: []string{"stun:stun.l.google.com:19302"}}
	var urls []string
	for _, u := range strings.Split(os.Getenv("REMINAL_TURN"), ",") {
		if u = strings.TrimSpace(u); u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		// TURN servers handed to this session (turnice.go), while they
		// are good.
		if t := turnICENow(); len(t) > 0 {
			return append([]iceServerJSON{stun}, t...)
		}
		return []iceServerJSON{stun}
	}
	return []iceServerJSON{stun, {URLs: urls, Username: os.Getenv("REMINAL_TURN_USER"), Credential: os.Getenv("REMINAL_TURN_PASS")}}
}

// cloudflareICE mints short-lived TURN credentials from Cloudflare's TURN
// credential API, caching them until half their TTL elapses so we don't hit the
// API on every connection. Returns false (→ STUN/static fallback) if it isn't
// configured or the call fails.
var (
	cfMu      sync.Mutex
	cfCache   []iceServerJSON
	cfExpires time.Time
)

func cloudflareICE() ([]iceServerJSON, bool) {
	keyID := os.Getenv("REMINAL_TURN_CF_KEY")
	token := os.Getenv("REMINAL_TURN_CF_TOKEN")
	if keyID == "" || token == "" {
		return nil, false
	}
	cfMu.Lock()
	defer cfMu.Unlock()
	if cfCache != nil && time.Now().Before(cfExpires) {
		return cfCache, true
	}
	const ttl = 86400 // seconds
	req, err := http.NewRequest(http.MethodPost,
		"https://rtc.live.cloudflare.com/v1/turn/keys/"+keyID+"/credentials/generate-ice-servers",
		strings.NewReader(`{"ttl":86400}`))
	if err != nil {
		return nil, false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return nil, false
	}
	var out struct {
		ICEServers []iceServerJSON `json:"iceServers"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil || len(out.ICEServers) == 0 {
		return nil, false
	}
	cfCache = out.ICEServers
	cfExpires = time.Now().Add((ttl / 2) * time.Second)
	return cfCache, true
}

// rtcPeer is one viewer's peer connection and its DataChannels.
type rtcPeer struct {
	id string
	pc *webrtc.PeerConnection
	dc *webrtc.DataChannel
	// ctl is the v2 out-of-band channel: acks, keyframe requests and
	// heartbeats. Separate from dc because SCTP orders and (on v1) reliably
	// retransmits per stream — an ack sharing the frame stream queues BEHIND
	// every buffered frame, so a bitrate spike delayed acks, which the pacing
	// loop read as a dead viewer and answered by demoting the transport and
	// then killing the stream ("screen may be locked or asleep" on a host that
	// was never away). Nil for a v1 viewer, which still acks over dc.
	ctl *webrtc.DataChannel
	// in is the v2 input channel: viewer→agent mouse/keyboard/scroll events.
	// Reliable and ordered (unlike ctl and frames) — a dropped keyup or click
	// desyncs the remote input state, so this is the one channel that must not
	// shed messages. It exists to take input OUT of the billed WS relay: input
	// used to cross the Cloudflare Durable Object on every event, adding a full
	// relay round-trip to every click and keystroke — the dominant reason a
	// remote window felt remote rather than local. Nil for a v1 viewer, which
	// keeps sending input over WS.
	in *webrtc.DataChannel
	// term carries the terminal as well as the relay does (termchannel.go).
	// Nil for a viewer that did not ask for it.
	term      *webrtc.DataChannel
	termAck   bool        // its viewer takes acknowledgements of its input on term (rtcHelloMsg.TermAck)
	viewer    string      // its viewer's per-tab tag (rtcHelloMsg.Viewer; the peer id for one without)
	v2        bool        // viewer speaks the split-channel protocol
	h264      bool        // viewer declared WebCodecs H.264 decode in its hello
	open      atomic.Bool // true once the DataChannel is ready to carry frames
	confirmed atomic.Bool // true once the viewer acked a frame OVER this channel
	// (proving big frames actually traverse it — small acks alone can't)

	mu         sync.Mutex
	openedAt   time.Time                 // when probing with frames started; zero until a stream first asks (guarded by mu)
	restUntil  time.Time                 // no frames are tried on it until then (rest; guarded by mu)
	graceUntil time.Time                 // in its grace until then: zero when not (inGrace; guarded by mu)
	haveRemote bool                      // remote description applied yet?
	pendingICE []webrtc.ICECandidateInit // candidates that arrived early
}

// rtcSendBudget bounds how many bytes may sit unsent in one peer's SCTP send
// queue before we stop handing it frames. This is the congestion signal the
// stream had none of: the encoder's bitrate is fixed at startup, dc.Send never
// blocks and never fails on a slow link, so pion buffered without limit and
// latency grew without bound until the ack loop declared the viewer dead.
// Dropping instead is what a video call does — the viewer sees a sequence gap
// and asks for a keyframe (submitAU → requestH264Key), which it already did for
// packets lost in flight. Sized at roughly a quarter-second of the encoder's
// 12 Mbps high-quality ceiling: deep enough to ride out a burst, shallow enough that the
// picture stays current rather than replaying the past.
const rtcSendBudget = 384 << 10

// sendFrame hands one frame message to this peer, unless its send queue is
// already over budget. Best effort by design: the viewer's gap detection is
// what turns a skipped frame back into a picture, so there is nothing useful
// for a caller to do about one that didn't go.
func (p *rtcPeer) sendFrame(raw []byte) {
	if p.dc == nil || p.dc.BufferedAmount() > rtcSendBudget {
		return
	}
	_ = p.dc.Send(raw)
}

// sendCtl delivers a small out-of-band message (currently only heartbeats;
// acks travel the other way), falling back to the frame channel.
//
// The fallback is not just for v1 viewers that have no ctl channel. A ctl
// channel that exists but is not open — still completing its handshake, or
// closed on its own while frames kept flowing — used to swallow the message
// silently, because a failed send returned rather than trying the other
// channel. Heartbeats are the ONLY liveness signal an idle window has once a
// peer is confirmed and the relay copy has been dropped, so losing them puts
// "Waiting for host — screen may be locked or asleep" on a pane whose host is
// perfectly awake. That is the exact symptom the split channel was introduced
// to cure, so it must not be able to cause it.
func (p *rtcPeer) sendCtl(raw []byte) {
	if c := p.ctl; c != nil && c.ReadyState() == webrtc.DataChannelStateOpen {
		if c.Send(raw) == nil {
			return
		}
	}
	if p.dc != nil {
		_ = p.dc.Send(raw)
	}
}

// startProbe marks the channel open and not yet probed: its probe clock
// starts when a stream first asks for it (probeAge), not now. A viewer with no
// window open sends and receives no frames, so nothing could confirm the
// channel; timed from the open, a healthy channel was already "stale" the
// moment the viewer opened a window after a pause of more than rtcProbeWindow,
// and was closed there and then, putting the window on the relay for the
// viewer's retry cooldown and a whole new handshake (~30s).
func (p *rtcPeer) startProbe() {
	p.mu.Lock()
	p.openedAt = time.Time{}
	p.mu.Unlock()
}

// probeAge is how long the channel has been probed with frames: zero, and the
// clock started, the first time a stream asks (rtcSinks, called only by a
// stream about to send).
func (p *rtcPeer) probeAge() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.openedAt.IsZero() {
		p.openedAt = time.Now()
		return 0
	}
	return time.Since(p.openedAt)
}

// rtcFramesRest is how long a peer kept for its term channel goes without
// being tried for frames, after a probe window in which no frame was acked
// over it.
const rtcFramesRest = 30 * time.Second

// rest starts a peer's rest from frames (rtcSinks).
func (p *rtcPeer) rest() {
	p.mu.Lock()
	p.restUntil = time.Now().Add(rtcFramesRest)
	p.mu.Unlock()
}

// resting reports whether the peer is resting from frames. When the rest is
// over its probe clock starts afresh, at the next stream that asks.
func (p *rtcPeer) resting() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.restUntil.IsZero() {
		return false
	}
	if time.Now().Before(p.restUntil) {
		return true
	}
	p.restUntil, p.openedAt = time.Time{}, time.Time{}
	return false
}

// rtcFrameLifetimeMS is how long SCTP may keep trying to deliver one frame
// message on a v2 channel before abandoning it. Long enough for a fast
// retransmit or two on a typical link (a 50ms RTT gets ~3 attempts), short
// enough that a link which genuinely can't carry the bitrate sheds frames
// instead of building a queue the viewer would have to watch its way through.
const rtcFrameLifetimeMS = 150

// onRTCViewerMsg handles one viewer→agent DataChannel message: a frame ack,
// optionally carrying a keyframe request. viaFrames says it arrived on the
// frame channel, which is the only thing that can CONFIRM that channel — the
// point of confirmation is proof that full-size frames traverse it, and a
// small message on the separate ctl channel proves nothing about the other.
// A v2 viewer therefore stamps Frames on the acks it sends over ctl for a
// frame that arrived peer-to-peer, which is the same evidence by another road.
func (a *Agent) onRTCViewerMsg(peer *rtcPeer, data []byte, viaFrames bool) {
	// Runs in pion's read goroutine, outside every other recover, on
	// viewer-supplied data. Contain any panic so a crafted DataChannel message
	// can't crash the agent.
	defer func() {
		if r := recover(); r != nil {
			recoverLog("dc.OnMessage", r)
		}
	}()
	var ack struct {
		ID  string `json:"id"`
		Seq uint64 `json:"seq"`
		Key bool   `json:"key"` // viewer lost sync — send an IDR now
		DC  bool   `json:"dc"`  // v2: the acked frame arrived peer-to-peer
	}
	if json.Unmarshal(data, &ack) != nil || ack.ID == "" {
		return
	}
	if viaFrames || ack.DC {
		peer.confirmed.Store(true)
	}
	// A keyframe request over P2P used to be parsed into a struct that had no
	// Key field and silently dropped, so a viewer that lost sync on the
	// DataChannel waited out the encoder's periodic IDR instead of getting the
	// one it asked for. It matters far more now that frames are droppable.
	if ack.Key {
		a.requestWindowKey(ack.ID)
	}
	a.deliverWindowAck(ack.ID, ack.Seq)
}

// onRTCInput handles one viewer→agent input message off the peer-to-peer input
// channel. The payload is a plaintext windowInput JSON — DTLS on the
// DataChannel already gives it the same confidentiality and integrity the WS
// path gets from app-layer AES-GCM, so it needs no further decryption. It funnels
// into exactly the same injection path as a relayed window_input, minus the
// relay round-trip that made every click and keystroke feel remote.
func (a *Agent) onRTCInput(peer *rtcPeer, data []byte) {
	// Runs in pion's read goroutine on viewer-supplied bytes, outside every
	// other recover — contain any panic so a crafted message can't crash the
	// agent.
	defer func() {
		if r := recover(); r != nil {
			recoverLog("input.OnMessage", r)
		}
	}()
	// A peer in its grace (its viewer may have left the relay): no desktop
	// input. Only the terminal input its viewer already holds goes on.
	if peer != nil && peer.inGrace() {
		return
	}
	// Copy: pion may reuse the message buffer once this returns, and the darwin
	// path forwards the bytes to the daemon asynchronously.
	a.applyInputPayload(append([]byte(nil), data...))
}

// signal payloads (the JSON inside each webrtc_* message's encrypted Data).
type rtcHelloMsg struct {
	Peer string `json:"peer"`
	// H264 declares the viewer can decode H.264 via WebCodecs, so frames on
	// this peer's DataChannel may be compressed video instead of JPEGs (7-10×
	// less bandwidth at the same quality). Old viewers omit it → JPEG forever.
	H264 bool `json:"h264,omitempty"`
	// V2 declares the viewer understands the split-channel transport: a
	// separate "ctl" channel for acks/keyframe requests, and a time-limited
	// unordered "frames" channel carrying the chunk-indexed winBinMagicV2
	// framing. The agent is the offerer, so it must not create a channel an
	// old viewer would mistake for the frame channel — hence the flag rather
	// than always offering both. Old viewers omit it and get exactly the
	// reliable ordered single channel they have always had.
	V2 bool `json:"v2,omitempty"`
	// Term asks for the "term" channel (termchannel.go). Declared, as V2 is:
	// a viewer from before it takes any channel it does not know for the
	// frame channel.
	Term bool `json:"term,omitempty"`
	// TermAck: this viewer takes acknowledgements of its numbered input on
	// the term channel ({"ack": {"s", "n"}}), and sends again what is not
	// acknowledged. One from before them is sent none.
	TermAck bool `json:"termAck,omitempty"`
	// Viewer is a STABLE per-tab id. Peer churns across renegotiation
	// attempts, so keying capability records by it left one stale record per
	// attempt — fine for "can anyone decode h264", useless for counting how
	// many viewers there are.
	Viewer string `json:"viewer,omitempty"`
	// Panes is how many window panes this viewer currently has open. A
	// pointer so "didn't say" is distinguishable from "said zero": an older
	// viewer omits it, and treating that as zero would drop the relay copy it
	// still depends on.
	Panes *int `json:"panes,omitempty"`
	// CapsOnly asks the agent to record the above and do nothing else. A plain
	// hello builds a whole PeerConnection and offer, so a viewer that just
	// wants to refresh its record could not repeat it without leaving a trail
	// of peers to reap.
	CapsOnly bool `json:"caps_only,omitempty"`
}
type rtcSDPMsg struct {
	Peer string          `json:"peer"`
	SDP  string          `json:"sdp"`
	ICE  []iceServerJSON `json:"ice,omitempty"` // agent→viewer on the offer only
	// TermLink, on the offer: this machine takes TypeTermLink, and keeps a
	// lone viewer's peers through a relay reconnect (rtcViewerGrace). A
	// viewer links its new stream only to a machine that says so: one that
	// does not drops the unknown sealed type unheard.
	TermLink bool `json:"termLink,omitempty"`
	// TermAck, on the offer: this machine acknowledges typed input (term_ack)
	// when asked. Said on its own, not read from TermLink, so a build that
	// ever has one without the other is told apart.
	TermAck bool `json:"termAck,omitempty"`
	// RTT, on the offer: this machine answers {"p": nonce} on the term
	// channel with {"pong": nonce} (onRTCTerm), so a viewer may time a round
	// trip on it. A viewer sends none to a machine that does not say so.
	RTT bool `json:"rtt,omitempty"`
	// TermEpoch, on the offer: this process's tag (termEpoch), the same one
	// its acknowledgements and link answers carry.
	TermEpoch string `json:"termEpoch,omitempty"`
	// TermFrom, on the offer: the tags whose typed input this process
	// carries (termFrom), after a hot restart.
	TermFrom []string `json:"termFrom,omitempty"`
}
type rtcICEMsg struct {
	Peer      string  `json:"peer"`
	Candidate string  `json:"candidate"`
	Mid       *string `json:"mid,omitempty"`
	Line      *uint16 `json:"line,omitempty"`
}

// handleWebRTCHello answers a viewer's offer request: build a PeerConnection
// with a frames DataChannel, create an offer, and send it back. ICE candidates
// are trickled as they're gathered.
func (a *Agent) handleWebRTCHello(conn *websocket.Conn, encData string, stream uint32) {
	// Runs in its own goroutine (go a.handleWebRTCHello), so a panic here escapes
	// runConnection's recover and would crash the agent. Contain it: a malformed
	// viewer hello must at worst drop this P2P attempt (WS fallback covers it).
	defer func() { _ = recover() }()
	plaintext, err := a.box.Decrypt(encData)
	if err != nil {
		return
	}
	var hello rtcHelloMsg
	if json.Unmarshal(plaintext, &hello) != nil || hello.Peer == "" {
		return
	}

	// Record the viewer's decode capability BEFORE anything can fail. A viewer
	// whose DataChannel never opens still reaches us over the relay, and it
	// still wants video — so capability tracking must not be tied to P2P
	// succeeding. Viewers re-hello periodically while unconnected, which keeps
	// this fresh (see viewerCapTTL).
	capKey := hello.Viewer // stable per tab; falls back for older viewers
	if capKey == "" {
		capKey = hello.Peer
	}
	a.noteViewerCap(capKey, hello.H264, hello.Panes)
	// Sealed on its stream, by its tab: that tab is here, and the stream is
	// its (term_link binds to it).
	a.peerViewerSeen(hello.Viewer)
	a.noteStreamViewer(stream, hello.Viewer)
	if hello.CapsOnly {
		return // a record refresh, not a connection request
	}

	pionICE, viewerICE := iceConfig()
	pc, err := rtcAPI.NewPeerConnection(webrtc.Configuration{ICEServers: pionICE})
	if err != nil {
		return // frames stay on the WS fallback
	}
	peer := &rtcPeer{id: hello.Peer, pc: pc, h264: hello.H264, v2: hello.V2, viewer: capKey}

	// The frame channel. A v1 viewer gets the reliable ordered channel it has
	// always had. A v2 viewer gets PARTIAL reliability instead: an access unit
	// that can't be delivered within rtcFrameLifetime is abandoned rather than
	// retransmitted forever, and delivery is unordered so a straggler never
	// holds up the frames behind it. Fully reliable ordered delivery is the
	// wrong contract for video — one lost packet stalled every subsequent
	// frame until SCTP's retransmit timer fired, which is exactly the
	// stutter-then-catch-up-burst a video call avoids by dropping instead.
	// Loss is already handled downstream: the viewer sees the sequence gap and
	// asks for a fresh IDR.
	dcInit := (*webrtc.DataChannelInit)(nil)
	if hello.V2 {
		ordered, lifetime := false, uint16(rtcFrameLifetimeMS)
		dcInit = &webrtc.DataChannelInit{Ordered: &ordered, MaxPacketLifeTime: &lifetime}
	}
	dc, err := pc.CreateDataChannel("frames", dcInit)
	if err != nil {
		_ = pc.Close()
		return
	}
	peer.dc = dc
	dc.OnOpen(func() { peer.startProbe(); peer.open.Store(true) })
	dc.OnClose(func() { peer.open.Store(false) })
	// A v1 viewer acks on the frame channel; a v2 viewer acks on ctl but may
	// still be probing, so accept acks here either way.
	dc.OnMessage(func(m webrtc.DataChannelMessage) { a.onRTCViewerMsg(peer, m.Data, true) })

	// The v2 control channel: acks, keyframe requests, heartbeats. Unreliable
	// and unordered — every message on it is either idempotent (an ack folds in
	// as a high-water mark) or self-coalescing (a keyframe request is a flag),
	// so retransmitting a stale one buys nothing and queueing it behind video
	// is what caused the problem this channel exists to fix.
	if hello.V2 {
		ordered, retransmits := false, uint16(0)
		ctl, cerr := pc.CreateDataChannel("ctl", &webrtc.DataChannelInit{Ordered: &ordered, MaxRetransmits: &retransmits})
		if cerr == nil {
			peer.ctl = ctl
			ctl.OnMessage(func(m webrtc.DataChannelMessage) { a.onRTCViewerMsg(peer, m.Data, false) })
		}

		// The input channel: reliable + ordered (the default), the opposite of
		// frames/ctl. Input must never be dropped or reordered — losing a keyup
		// leaves a modifier stuck down, and a click landing before its focus
		// move lands in the wrong place — so this is the one channel that keeps
		// SCTP's full-reliability contract. Each message is a plaintext
		// windowInput JSON (DTLS already protects it, exactly like frames), fed
		// straight into the same injection path the WS relay uses.
		in, ierr := pc.CreateDataChannel("input", nil)
		if ierr == nil {
			peer.in = in
			in.OnMessage(func(m webrtc.DataChannelMessage) { a.onRTCInput(peer, m.Data) })
		}
		if hello.Term {
			if term, terr := pc.CreateDataChannel("term", nil); terr == nil {
				peer.term, peer.termAck = term, hello.TermAck
				term.OnMessage(func(m webrtc.DataChannelMessage) { a.onRTCTerm(peer, append([]byte(nil), m.Data...)) })
			}
		}
	}

	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return // nil marks end-of-candidates
		}
		ci := c.ToJSON()
		a.sendWindowMsg(a.liveConn(), protocol.TypeWebRTCICE, rtcICEMsg{
			Peer: hello.Peer, Candidate: ci.Candidate, Mid: ci.SDPMid, Line: ci.SDPMLineIndex,
		})
	})
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		// Tear down ONLY on terminal states. "Disconnected" is transient — ICE
		// keepalives missed for a few seconds, routine on phones (WiFi power-
		// save, brief radio fades) — and normally self-heals back to
		// "connected"; killing the peer on it made every radio nap a full
		// relay-fallback + renegotiate cycle, flapping the transport with no
		// user-visible network change. While disconnected, the stream's own
		// liveness machinery covers us: acks dry up → frames demote to WS in
		// ~6s; the channel re-proves via a probe when connectivity returns; and
		// a blip that doesn't heal escalates to "failed", which lands here.
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			peer.open.Store(false)
			a.dropRTCPeer(hello.Peer, peer)
		}
	})

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		_ = pc.Close()
		return
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		_ = pc.Close()
		return
	}

	a.rtcMu.Lock()
	if a.rtcPeers == nil {
		a.rtcPeers = map[string]*rtcPeer{}
	}
	// Replace any prior connection for this peer id (viewer reconnected).
	if old := a.rtcPeers[hello.Peer]; old != nil {
		_ = old.pc.Close()
	}
	a.rtcPeers[hello.Peer] = peer
	a.rtcMu.Unlock()

	// Reap the peer if its DataChannel never opens (viewer never answered). Fire-
	// and-forget: if it opened, open.Load() is true and this no-ops; dropRTCPeer's
	// identity guard handles the case where a reconnect already replaced it.
	time.AfterFunc(rtcHandshakeTimeout, func() {
		if !peer.open.Load() {
			a.dropRTCPeer(hello.Peer, peer)
		}
	})

	a.sendWindowMsg(conn, protocol.TypeWebRTCOffer, rtcSDPMsg{Peer: hello.Peer, SDP: offer.SDP, ICE: viewerICE, TermLink: true, TermAck: true, RTT: true, TermEpoch: termEpoch, TermFrom: termFrom})
}

// handleWebRTCAnswer applies the viewer's answer to the matching connection and
// flushes any ICE candidates that arrived before it.
func (a *Agent) handleWebRTCAnswer(encData string) {
	plaintext, err := a.box.Decrypt(encData)
	if err != nil {
		return
	}
	var ans rtcSDPMsg
	if json.Unmarshal(plaintext, &ans) != nil || ans.Peer == "" {
		return
	}
	peer := a.rtcPeerByID(ans.Peer)
	if peer == nil {
		return
	}
	if err := peer.pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer, SDP: ans.SDP,
	}); err != nil {
		return
	}
	peer.mu.Lock()
	peer.haveRemote = true
	pending := peer.pendingICE
	peer.pendingICE = nil
	peer.mu.Unlock()
	for _, c := range pending {
		addRemoteCandidate(peer.pc, c)
	}
	// Addresses the answer itself carries under a ".local" name: see
	// addRemoteCandidate.
	if rtcResolvesLocalNames {
		zero := uint16(0)
		for _, line := range strings.Split(ans.SDP, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "a=candidate:") && localNameOf(line) != "" {
				addRemoteCandidate(peer.pc, webrtc.ICECandidateInit{Candidate: strings.TrimPrefix(line, "a="), SDPMLineIndex: &zero})
			}
		}
	}
}

// maxPendingICE caps candidates buffered before the answer arrives. Real ICE
// gathering yields a handful (host/srflx/relay per interface); the ceiling just
// stops a peer that trickles candidates but never answers from growing the buffer
// unbounded until its connection times out.
const maxPendingICE = 64

// handleWebRTCICE adds a trickled candidate, buffering it if the answer hasn't
// been applied yet (pion rejects candidates before the remote description).
func (a *Agent) handleWebRTCICE(encData string) {
	plaintext, err := a.box.Decrypt(encData)
	if err != nil {
		return
	}
	var m rtcICEMsg
	if json.Unmarshal(plaintext, &m) != nil || m.Peer == "" {
		return
	}
	peer := a.rtcPeerByID(m.Peer)
	if peer == nil {
		return
	}
	cand := webrtc.ICECandidateInit{Candidate: m.Candidate, SDPMid: m.Mid, SDPMLineIndex: m.Line}
	peer.mu.Lock()
	if !peer.haveRemote {
		if len(peer.pendingICE) < maxPendingICE {
			peer.pendingICE = append(peer.pendingICE, cand)
		}
		peer.mu.Unlock()
		return
	}
	peer.mu.Unlock()
	addRemoteCandidate(peer.pc, cand)
}

func (a *Agent) rtcPeerByID(id string) *rtcPeer {
	a.rtcMu.Lock()
	defer a.rtcMu.Unlock()
	return a.rtcPeers[id]
}

// dropRTCPeer tears down a peer connection and forgets it — but only if it's
// STILL the current peer for id. A reconnecting viewer replaces the map entry
// under the same id and closes the old pc; that old pc's async state-change
// callback lands here, and without the identity guard it would evict the fresh
// peer that just took its place (killing the new P2P transport → WS fallback).
func (a *Agent) dropRTCPeer(id string, p *rtcPeer) {
	a.rtcMu.Lock()
	if a.rtcPeers[id] == p {
		delete(a.rtcPeers, id)
	}
	a.rtcMu.Unlock()
	_ = p.pc.Close()
}

// rtcViewerGrace is how long a peer is kept, in its grace, after a viewer's
// relay socket closed when the relay cannot say whose (it sends only a
// count). A viewer whose socket is reconnecting (dropped, or closed by the
// page for being slow) has its new socket in within seconds, and its direct
// channel meanwhile carries the input it already holds. Short, and per peer:
// only that peer's own viewer coming back ends its grace (peerViewerSeen).
var rtcViewerGrace = 15 * time.Second

// inGrace reports whether the peer is in its grace: its viewer may have left
// the relay and has not been seen again. Such a peer carries the terminal:
// the input its viewer already holds (onRTCTerm) and the output
// (sentTermOutput); it is sent no frames, and its desktop input is refused.
func (p *rtcPeer) inGrace() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.graceUntil.IsZero()
}

// peersEnterGrace starts the grace of every peer not already in one: a
// viewer's relay socket closed, and the relay does not say whose. Each
// peer's viewer that is still there says so within the grace (the agent
// asks the rest to re-publish their size; a viewer coming back reports it);
// a peer whose viewer does not is closed when its own grace ends. It reports
// how many peers began a grace.
func (a *Agent) peersEnterGrace() int {
	until := time.Now().Add(rtcViewerGrace)
	a.rtcMu.Lock()
	var started []*rtcPeer
	ids := map[*rtcPeer]string{}
	for id, p := range a.rtcPeers {
		p.mu.Lock()
		if p.graceUntil.IsZero() {
			p.graceUntil = until
			started = append(started, p)
			ids[p] = id
		}
		p.mu.Unlock()
	}
	a.rtcMu.Unlock()
	for _, p := range started {
		id, p := ids[p], p
		time.AfterFunc(rtcViewerGrace, func() { a.endGrace(id, p) })
	}
	return len(started)
}

// viewerCountDrop says what the relay's viewer count going from prev to
// count calls for: on every drop, a grace for every peer (the relay does not
// say whose socket closed); and whenever anyone is left, asking them all to
// re-publish their size (the cols=0 sentinel), which is how each tab still
// there is seen again (peerViewerSeen) and its peer's grace ends at once.
// With no one left there is no one to ask: a tab coming back reports its
// size by itself.
func viewerCountDrop(prev, count int) (grace, askSizes bool) {
	if count >= prev {
		return false, false
	}
	return true, count > 0
}

// endGrace closes a peer whose grace ran out with its viewer not seen again.
func (a *Agent) endGrace(id string, p *rtcPeer) {
	p.mu.Lock()
	over := !p.graceUntil.IsZero() && !time.Now().Before(p.graceUntil)
	p.mu.Unlock()
	if !over {
		return
	}
	a.dropRTCPeer(id, p)
	agentNotify("  [%s] A viewer's direct channel closed: that viewer did not come back\n",
		time.Now().Format("15:04:05"))
	a.viewerSizeMu.Lock()
	n := a.viewerCount
	a.viewerSizeMu.Unlock()
	a.updateActiveViewers(n + a.peersInGrace())
}

// peersInGrace is how many peers are in their grace: counted with the
// relay's viewers, so a channel still open shows as a viewer on the host.
func (a *Agent) peersInGrace() int {
	a.rtcMu.Lock()
	peers := make([]*rtcPeer, 0, len(a.rtcPeers))
	for _, p := range a.rtcPeers {
		peers = append(peers, p)
	}
	a.rtcMu.Unlock()
	n := 0
	for _, p := range peers {
		if p.inGrace() {
			n++
		}
	}
	return n
}

// peerViewerSeen ends the grace of the peers whose viewer (its per-tab tag)
// is seen on the relay again: in a sealed message that carries the tag
// (its size, its WebRTC hello). Another viewer's coming ends no one else's.
//
// A grace ended this way leaves the viewer count, worked out again now: it
// counted that peer, and the count was otherwise worked out again only when a
// grace ran out (endGrace), which one ended here never does. Left as it was,
// it stayed one too many for good, and a covered tab's session read as being
// looked at.
func (a *Agent) peerViewerSeen(viewer string) {
	if viewer == "" {
		return
	}
	ended := false
	a.rtcMu.Lock()
	for _, p := range a.rtcPeers {
		if p.viewer != viewer {
			continue
		}
		p.mu.Lock()
		if !p.graceUntil.IsZero() {
			p.graceUntil = time.Time{}
			ended = true
		}
		p.mu.Unlock()
	}
	a.rtcMu.Unlock()
	if ended {
		a.viewerSizeMu.Lock()
		n := a.viewerCount
		a.viewerSizeMu.Unlock()
		a.updateActiveViewers(n + a.peersInGrace())
	}
}

// closeAllRTCPeers tears down every peer connection (e.g. last viewer left).
func (a *Agent) closeAllRTCPeers() {
	a.rtcMu.Lock()
	peers := a.rtcPeers
	a.rtcPeers = nil
	a.rtcMu.Unlock()
	for _, p := range peers {
		_ = p.pc.Close()
	}
}

// rtcSinks classifies open DataChannels into those confirmed to deliver frames
// (send frames over these exclusively — the relay is bypassed) and those still
// being probed (send over these AND WS until one proves itself). A channel that
// has been probed past rtcProbeWindow without ever confirming is closed here —
// it connected but can't carry frames (cellular MTU), so we stop probing it and
// let the viewer re-negotiate later. allH264 reports whether every CONFIRMED
// peer declared WebCodecs H.264 decode (vacuously true with none confirmed) —
// the gate for switching a stream from JPEG to compressed video.
func (a *Agent) rtcSinks() (confirmed, probing []*rtcPeer, allH264 bool) {
	allH264 = true
	a.rtcMu.Lock()
	var stale []*rtcPeer
	for id, p := range a.rtcPeers {
		switch {
		case !p.open.Load():
			// not ready yet
		case p.inGrace():
			// its viewer may have left the relay: no frames until it is seen
		case p.confirmed.Load():
			confirmed = append(confirmed, p)
			if !p.h264 {
				allH264 = false
			}
		case p.resting():
			// carries the terminal; frames are not tried on it for now
		case p.probeAge() < rtcProbeWindow:
			probing = append(probing, p)
		case p.term != nil:
			// It did not prove itself for frames (too big for it, or lost
			// on the way), and used to be closed here. It carries the
			// terminal as well now, which needs nothing proven: it is kept,
			// and frames are tried on it again after a rest.
			p.rest()
		default:
			stale = append(stale, p)
			delete(a.rtcPeers, id)
		}
	}
	a.rtcMu.Unlock()
	for _, p := range stale {
		_ = p.pc.Close()
	}
	return confirmed, probing, allH264
}

// unconfirmRTC demotes every confirmed peer back to probing (resetting its probe
// clock), used when a confirmed channel goes quiet — frames revert to WS while
// the channel re-proves itself instead of streaming into a silent break.
func (a *Agent) unconfirmRTC() {
	a.rtcMu.Lock()
	defer a.rtcMu.Unlock()
	for _, p := range a.rtcPeers {
		if p.confirmed.Swap(false) {
			p.mu.Lock()
			p.openedAt = time.Now()
			p.mu.Unlock()
		}
	}
}

// viewerCapTTL bounds how long a viewer's announced capability and pane count
// are trusted without a refresh. Two constraints tie it to other numbers, and
// both are asserted by a test rather than left to whoever next tunes one:
//   - viewers re-announce at winCapAnnounceInterval, and this must span several
//     of those, so one lost announcement cannot expire a live record;
//   - streamNoWatcherTimeout must EXCEED it, so a record left behind by a
//     departed viewer always expires before it can complete a countdown to
//     reaping a stream someone is still watching. It has to outlive the viewer's re-announce
//
// cadence (~10s) but stay SHORT, because the failure mode is asymmetric: a
// stale record saying "can't decode H.264", left behind by a viewer that has
// since gone, holds every remaining viewer on JPEG until it expires. A viewer
// with a live DataChannel needs no record at all — its peer entry is
// authoritative and disappears the moment the channel does.
const viewerCapTTL = 90 * time.Second

// noteViewerCap records what a viewer said it can decode. Keyed by the peer id
// the viewer minted for this attempt — those churn across retries, which is
// fine: the decision below is "does ANY viewer lack H.264", not a headcount.
func (a *Agent) noteViewerCap(peer string, h264 bool, panes *int) {
	a.rtcMu.Lock()
	defer a.rtcMu.Unlock()
	if a.viewerCaps == nil {
		a.viewerCaps = map[string]viewerCap{}
	}
	now := time.Now()
	for id, c := range a.viewerCaps { // opportunistic sweep; the map stays tiny
		if now.Sub(c.seen) > viewerCapTTL {
			delete(a.viewerCaps, id)
		}
	}
	e := viewerCap{h264: h264, seen: now}
	if panes != nil {
		e.panes, e.panesKnown = *panes, true
	}
	a.viewerCaps[peer] = e
}

// idleViewerCount is how many connected viewers have positively told us they
// have no window pane open. They still count toward the relay's viewer total,
// which is what decides whether a relay copy of every frame is needed — so a
// viewer watching nothing used to force the whole stream onto the billed path
// at half the frame rate and a 200ms batching delay. Popping a window out hits
// this every time: the opener keeps its tab open with no panes, and having
// nothing to receive it can never confirm a DataChannel either, so the
// arithmetic said "someone here needs the relay" forever.
//
// Only viewers that REPORTED counts here. An older viewer says nothing, and
// assuming zero for it would cut off the relay copy it still depends on.
func (a *Agent) idleViewerCount() int {
	a.rtcMu.Lock()
	defer a.rtcMu.Unlock()
	now, n := time.Now(), 0
	for _, c := range a.viewerCaps {
		if now.Sub(c.seen) <= viewerCapTTL && c.panesKnown && c.panes == 0 {
			n++
		}
	}
	return n
}

// viewersCanH264 reports whether it is safe to put compressed video on the
// wire for EVERY viewer. The relay is a broadcast: one message reaches all of
// them, so a single viewer that can't decode H.264 means nobody gets it.
// Deliberately conservative — it requires positive evidence from at least one
// viewer and no evidence against from any.
func (a *Agent) viewersCanH264() bool {
	a.rtcMu.Lock()
	defer a.rtcMu.Unlock()
	now, any := time.Now(), false
	for _, c := range a.viewerCaps {
		if now.Sub(c.seen) > viewerCapTTL {
			continue
		}
		if !c.h264 {
			return false // an old or incapable viewer is present
		}
		any = true
	}
	for _, p := range a.rtcPeers { // a live peer is authoritative over any record
		if !p.open.Load() {
			continue
		}
		if !p.h264 {
			return false
		}
		any = true // so a P2P viewer needs no periodic re-announcement
	}
	return any
}

// forgetViewerCaps drops every recorded capability. Called when the last viewer
// leaves: records are keyed by a per-attempt id with no disconnect signal
// behind them, so departure is the one moment we can be certain none of them
// describe anybody still watching.
func (a *Agent) forgetViewerCaps() {
	a.rtcMu.Lock()
	a.viewerCaps = nil
	a.rtcMu.Unlock()
}

// viewerCap is one viewer's announced decode capability and when it said so.
type viewerCap struct {
	h264 bool
	seen time.Time
	// panes is how many window panes the viewer had open when it last said
	// so; panesKnown is false for a viewer that never reported, which must be
	// assumed to want frames.
	panes      int
	panesKnown bool
}

// rtcResolvesLocalNames says peer connections here do no local name lookup
// of their own (rtcSettings), so a viewer's ".local" addresses are resolved
// through the system before they are handed over.
var rtcResolvesLocalNames = runtime.GOOS == "windows"

// rtcLocalNameWait bounds one such lookup: a name nobody answers for must
// not hold anything, and the connection has its other addresses meanwhile.
const rtcLocalNameWait = 3 * time.Second

// lookupLocalName asks the system for a ".local" name's addresses (a test
// sets it). On Windows the system's own resolver answers these names.
var lookupLocalName = func(ctx context.Context, name string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, name)
}

// localNameOf is the ".local" name a candidate line gives as its address
// ("candidate:1 1 udp 2113937151 <name>.local 54321 typ host ..."), or "".
func localNameOf(candidate string) string {
	f := strings.Fields(candidate)
	if len(f) < 6 || !strings.HasSuffix(strings.ToLower(f[4]), ".local") {
		return ""
	}
	return f[4]
}

// resolveLocalCandidate is candidate with its ".local" name replaced by the
// address the system gives for it (IPv4 before IPv6), and whether it was.
func resolveLocalCandidate(ctx context.Context, candidate string) (string, bool) {
	name := localNameOf(candidate)
	if name == "" {
		return candidate, false
	}
	addrs, err := lookupLocalName(ctx, name)
	if err != nil || len(addrs) == 0 {
		return candidate, false
	}
	ip := addrs[0].IP
	for _, a := range addrs {
		if a.IP.To4() != nil {
			ip = a.IP
			break
		}
	}
	f := strings.Fields(candidate)
	f[4] = ip.String()
	return strings.Join(f, " "), true
}

// addRemoteCandidate hands a viewer's address to the peer connection. Where
// connections do no local name lookup (Windows), one given as a ".local"
// name is resolved through the system first, off the caller: the lookup may
// take seconds, and the other addresses must not wait on it.
func addRemoteCandidate(pc *webrtc.PeerConnection, c webrtc.ICECandidateInit) {
	if !rtcResolvesLocalNames || localNameOf(c.Candidate) == "" {
		_ = pc.AddICECandidate(c)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rtcLocalNameWait)
		defer cancel()
		if resolved, ok := resolveLocalCandidate(ctx, c.Candidate); ok {
			c.Candidate = resolved
			_ = pc.AddICECandidate(c)
		}
	}()
}
