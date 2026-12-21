// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"reminal/internal/config"
	"reminal/internal/protocol"
	"reminal/internal/session"
)

// tunnelChunkBytes bounds ONE tunnel_resp message's raw body. Cloudflare DOs
// cap each WS message at 1 MiB; with base64 expansion (4/3x) + headers JSON +
// envelope, ~700 KB of raw bytes is the safe ceiling. A proxied response larger
// than this is streamed as several tunnel_resp chunks (each carrying `more`),
// which the relay reassembles into a streamed Response — so large images/GIFs/
// downloads are no longer truncated at the old single-message limit.
const tunnelChunkBytes = 700 * 1024

// maxTunnelMessageBytes is the safe ceiling for ONE tunnel_resp message on the
// wire (JSON envelope + base64 body + first-chunk headers), kept under the DO's
// ~1 MiB per-message cap with ~48 KiB of margin. tunnelChunkBytes sizes the BODY
// so its base64 fits beneath this; the FIRST chunk additionally co-locates the
// status+headers JSON, which is unbounded (Go's HTTP client accepts large
// response headers). A backend that emits big headers next to a full body chunk
// would otherwise push the head message over the cap and drop the whole control
// socket — taking every in-flight request and proxied WebSocket with it. The
// head chunk's body is shrunk to stay under this ceiling (see handleTunnelReq).
const maxTunnelMessageBytes = 1000 * 1024

// maxTunnelResponse caps a whole streamed response to a relay that does not
// acknowledge what its visitor has taken (one from before "resp_acks"). It's a
// memory guard: there a slow visitor lets chunks queue in the relay's Durable
// Object (which has ~128 MB), so the ceiling stays well under that. Past it the
// stream is ended (a truncated body). A relay that acknowledges has no such
// cap: respWindowBytes bounds what it holds instead.
const maxTunnelResponse = 64 * 1024 * 1024

// respWindowBytes is how much of a streamed response may be on its way to a
// relay that acknowledges (tunnel_resp_ack) but not yet taken by its visitor.
// It bounds what the relay holds for one response however long the body is
// and however slow the visitor, so a body of any length arrives whole. 8 MiB
// is a dozen chunks: enough to keep a fast visitor fed across a round trip.
const respWindowBytes = 8 * 1024 * 1024

// respAckIdle is how long a streamed response waits with its window full and
// no acknowledgement before it gives up: a visitor that stopped reading
// without going away. The relay says when a visitor has gone (stop), so this
// only ends what nothing else would.
const respAckIdle = 5 * time.Minute

// schemeProbeTimeout bounds the one-time TLS/TCP probe used to learn whether the
// local backend speaks plain HTTP or HTTPS (see backendScheme).
const schemeProbeTimeout = 3 * time.Second

// streamFlushInterval flushes buffered response bytes to the visitor even when
// tunnelChunkBytes hasn't accumulated, so a trickling response (Server-Sent
// Events, long-poll, live logs, progressive output) reaches the browser
// promptly instead of being held until the buffer fills. A big fast download
// still batches into full tunnelChunkBytes chunks — the timer only matters when
// the body is slow.
//
// Keep this SMALL: it is pure added latency on every streamed message. At 2s an
// SSE event, a live log line or a dashboard tick reached the browser up to two
// seconds after the app emitted it — which reads as lag on exactly the apps that
// stream (UniFi live stats, Node-RED's debug pane, tail-style pages). A fast body
// hits the tunnelChunkBytes threshold long before this fires, so shrinking it
// costs those nothing; it only makes genuinely trickling bodies prompt, at the
// price of more and smaller messages for them, which is the right trade.
const streamFlushInterval = 100 * time.Millisecond

// streamReadBytes is one Read from the local response body. Small enough that a
// trickle is noticed quickly, large enough that a fast body fills a chunk in a
// handful of reads.
const streamReadBytes = 64 * 1024

// TunnelOptions configures a port-forward agent.
type TunnelOptions struct {
	Port int
	// Public registers the tunnel with no PIN gate — anyone who knows
	// the URL can reach the port. Off by default; opt-in via
	// `reminal expose <port> --public`.
	Public bool
	// Name is what a person calls this forward — "Quarterly report" rather
	// than "port :8080". It rides the session record, so `reminal list` and
	// the Machines panel show it wherever a session's name is shown.
	Name string
	// HandshakeFD mirrors AgentOptions — when non-zero, the tunnel
	// writes credentials JSON to this fd once it's connected so the
	// parent `reminal expose` process can print + exit.
	HandshakeFD int
	// HandshakeAddr is the Windows handshake channel: the parent's loopback
	// listener address to dial and report credentials to (see handshakeWriter).
	HandshakeAddr string
	// Version stamps the active record + banner.
	Version string
}

// Tunnel is the running state of a port-forward. Mirrors Agent in shape
// but skips PTY / scrollback / viewer-list machinery — port-forwards
// only proxy HTTP, they don't broadcast anything.
type Tunnel struct {
	sessionID string
	pin       string
	pinHash   string
	webURL    string
	port      int
	public    bool
	name      string
	version   string
	startedAt time.Time

	writeMu    sync.Mutex // serialises WS writes across the per-request goroutines
	httpClient *http.Client

	// hsMu guards the channel back to the `reminal expose` that started this
	// forward, which is written once, either with the forward's credentials
	// or with why it couldn't reach the relay, and lastErr, that reason.
	hsMu          sync.Mutex
	handshakeFD   int
	handshakeAddr string
	lastErr       string
	// abandon ends a new forward whose result never reached `reminal
	// expose`: that already told the user it failed, so it must not go live.
	abandon func()

	// schemeMu guards scheme and addr, the cached results of probing the local
	// backend: whether it speaks plain HTTP or HTTPS, and which loopback address
	// it answers on. Both are detected lazily and together on the first proxied
	// request (see backendTarget) so `reminal expose 8443` transparently reaches
	// an HTTPS admin UI (webmin, UniFi, …) the same way it reaches an HTTP one.
	schemeMu sync.Mutex
	scheme   string // "" (unknown), "http", or "https"
	addr     string // "" (unknown), else the loopback host:port that answered

	// pinUnsealed is set when the forward's record was written without its PIN
	// because the keystore could not seal it at the time (see recordForward).
	// resealIfNeeded re-writes the record with the PIN once the keystore is
	// available, on the reconnect loop's tick.
	pinUnsealed atomic.Bool

	// connMu guards conn so the signal handler can close the live WS
	// the moment stop fires, instead of waiting up to 60s for the read
	// deadline to expire.
	connMu sync.Mutex
	conn   *websocket.Conn

	// wsMu guards wsStreams — the live proxied visitor WebSockets, keyed by the
	// relay-assigned stream id. Each entry owns a dialed backend socket plus its
	// reader/writer goroutines (see handleTunnelWSOpen).
	wsMu      sync.Mutex
	wsStreams map[string]*wsStream

	// reqBodiesMu guards reqBodies — in-flight request bodies too large to fit a
	// single relay message. The relay splits a big upload into a head tunnel_req
	// (first chunk, body_more=true) plus tunnel_req_body chunks; the channel
	// carries those follow-on chunks to the waiting handleTunnelReq. A nil/absent
	// entry means the whole body already arrived in the tunnel_req (the common
	// case). Closed by the final chunk (more=false) or by connection teardown.
	reqBodiesMu sync.Mutex
	reqBodies   map[string]chan []byte

	// respWindowsMu guards respWindows: the streamed responses in flight to a
	// relay that acknowledges what its visitor has taken, keyed by req_id.
	respWindowsMu sync.Mutex
	respWindows   map[string]*respWindow
}

// errVisitorGone ends a streamed response whose visitor has gone (the relay
// said stop, or the control socket closed): nobody is left to send it to.
var errVisitorGone = errors.New("the visitor has gone")

// errAckIdle ends a streamed response whose window stayed full for
// respAckIdle with nothing acknowledged.
var errAckIdle = errors.New("the visitor took nothing for " + respAckIdle.String())

// respWindow is one streamed response's flow control: how many of its bytes
// the relay says its visitor has taken (tunnel_resp_ack), and whether it has
// said to stop.
type respWindow struct {
	mu      sync.Mutex
	acked   int64
	stopped bool
	wake    chan struct{} // has room for one: "something changed"
}

func newRespWindow() *respWindow { return &respWindow{wake: make(chan struct{}, 1)} }

// ack records what the relay said: acked bytes taken (it only grows), or stop.
func (w *respWindow) ack(acked int64, stop bool) {
	w.mu.Lock()
	if acked > w.acked {
		w.acked = acked
	}
	if stop {
		w.stopped = true
	}
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// wait returns once sending up to end bytes in all keeps no more than window
// unacknowledged, errVisitorGone once the relay says stop, or errAckIdle
// after idle with nothing new acknowledged.
func (w *respWindow) wait(end, window int64, idle time.Duration) error {
	t := time.NewTimer(idle)
	defer t.Stop()
	w.mu.Lock()
	last := w.acked
	for {
		if w.stopped {
			w.mu.Unlock()
			return errVisitorGone
		}
		if end-w.acked <= window {
			w.mu.Unlock()
			return nil
		}
		if w.acked != last {
			last = w.acked
			// Go 1.23+ timers: Reset alone discards a value not yet received
			// (draining after a failed Stop would block for ever).
			t.Reset(idle)
		}
		w.mu.Unlock()
		select {
		case <-w.wake:
		case <-t.C:
			return errAckIdle
		}
		w.mu.Lock()
	}
}

// openRespWindow registers reqID's window; the returned func unregisters it.
func (t *Tunnel) openRespWindow(reqID string) (*respWindow, func()) {
	w := newRespWindow()
	t.respWindowsMu.Lock()
	if t.respWindows == nil {
		t.respWindows = make(map[string]*respWindow)
	}
	if prev := t.respWindows[reqID]; prev != nil {
		prev.ack(0, true) // a relay reusing an in-flight req_id ends the old one
	}
	t.respWindows[reqID] = w
	t.respWindowsMu.Unlock()
	return w, func() {
		t.respWindowsMu.Lock()
		if t.respWindows[reqID] == w {
			delete(t.respWindows, reqID)
		}
		t.respWindowsMu.Unlock()
	}
}

// handleTunnelRespAck routes one tunnel_resp_ack to its response. Runs inline
// on the read loop and never blocks.
func (t *Tunnel) handleTunnelRespAck(payload string) {
	var msg struct {
		ReqID string `json:"req_id"`
		Acked int64  `json:"acked"`
		Stop  bool   `json:"stop"`
	}
	if err := json.Unmarshal([]byte(payload), &msg); err != nil {
		return
	}
	t.respWindowsMu.Lock()
	w := t.respWindows[msg.ReqID]
	t.respWindowsMu.Unlock()
	if w != nil {
		w.ack(msg.Acked, msg.Stop)
	}
}

// stopAllRespWindows ends every streamed response on connection teardown: the
// relay that would acknowledge them is gone.
func (t *Tunnel) stopAllRespWindows() {
	t.respWindowsMu.Lock()
	ws := t.respWindows
	t.respWindows = make(map[string]*respWindow)
	t.respWindowsMu.Unlock()
	for _, w := range ws {
		w.ack(0, true)
	}
}

// wsStream is one proxied visitor WebSocket. It's registered synchronously the
// moment tunnel_ws_open arrives — before the backend is dialed — so visitor
// frames that race in ahead of the dial buffer into sendCh instead of being
// dropped. The backend conn is filled in once the dial completes (guarded by mu,
// since closeWSStream may fire first). done is closed exactly once (via
// closeWSStream) to stop both pumps and unblock any pending send — sendCh is
// never closed, so a late frame can't panic.
type wsStream struct {
	sendCh    chan wsFrame
	done      chan struct{}
	closeOnce sync.Once

	mu   sync.Mutex
	conn *websocket.Conn // nil until the backend dial resolves
}

type wsFrame struct {
	data   []byte
	binary bool
}

// Tunnel hot-swap resume env. Deliberately DISTINCT from the shell agent's
// REMINAL_RESUME_* set: main() routes any REMINAL_RESUME=1 into the shell PTY
// resume path (which needs a pty fd), so a forward must not reuse that name or
// its re-exec is misrouted into shell-resume and dies. These carry the forward's
// identity across the exec so it keeps the same public URL, and — via an
// unchanged PIN hash — the same auth-cookie signing key, so visitors stay in.
const (
	envTunResume    = "REMINAL_EXPOSE_RESUME"
	envTunSessionID = "REMINAL_EXPOSE_SESSION_ID"
	envTunPIN       = "REMINAL_EXPOSE_PIN"
	envTunPinHash   = "REMINAL_EXPOSE_PIN_HASH"
	envTunStartedAt = "REMINAL_EXPOSE_STARTED_AT"
)

// wsStreamSendBuffer bounds queued visitor→backend frames per stream. If a
// backend can't keep up and the buffer fills, the stream is torn down rather
// than stalling the shared tunnel control socket (head-of-line blocking).
const wsStreamSendBuffer = 256

// maxWSStreams caps concurrently proxied visitor WebSockets per tunnel. A public
// tunnel is internet-facing, so without a ceiling one client could open sockets
// until the agent runs out of fds/goroutines. 512 is far above any legitimate
// use (a handful of apps × their viewers); past it new opens are refused with an
// immediate close rather than allocating a backend dial + two pumps.
const maxWSStreams = 512

// maxChunkedUploads caps how many large uploads may be mid-assembly at once.
// Each one holds a registered channel and a parked handler goroutine until its
// final chunk arrives, so an upstream that opens chunked bodies and never
// finishes them would otherwise grow both without bound. Past the cap a request
// is handled with only its first chunk instead of being tracked.
const maxChunkedUploads = 64

// NewTunnel constructs a port-forward agent. Session ID + PIN are
// freshly generated — every `reminal expose` invocation gets a new
// pair, even for the same port, so old URLs become invalid the moment
// a tunnel is restarted.
func NewTunnel(opts TunnelOptions) (*Tunnel, error) {
	if opts.Port <= 0 || opts.Port > 65535 {
		return nil, fmt.Errorf("port %d out of range (1-65535)", opts.Port)
	}
	// A hot-swap restart (see execRestart) re-execs this binary with the
	// previous identity in the environment. Reuse it: the visitor's URL is
	// port-<id>.reminal.app, so a fresh id would silently invalidate every link
	// the user has shared, and an unchanged PIN hash lets the relay keep the
	// auth-cookie signing key, so visitors stay logged in across an upgrade.
	var (
		id, pin, pinHash string
		startedAt        time.Time
		err              error
	)
	if os.Getenv(envTunResume) == "1" && os.Getenv(envTunSessionID) != "" && os.Getenv(envTunPinHash) != "" {
		id = os.Getenv(envTunSessionID)
		pin = os.Getenv(envTunPIN)
		pinHash = os.Getenv(envTunPinHash)
		if unix, perr := strconv.ParseInt(os.Getenv(envTunStartedAt), 10, 64); perr == nil && unix > 0 {
			startedAt = time.Unix(unix, 0)
		}
		for _, k := range []string{envTunResume, envTunSessionID, envTunPIN, envTunPinHash, envTunStartedAt} {
			_ = os.Unsetenv(k) // don't leak the identity into anything we spawn
		}
	} else {
		if id, err = session.NewID(8); err != nil {
			return nil, err
		}
		if pin, err = session.NewExposePIN(); err != nil {
			return nil, err
		}
		if pinHash, err = session.HashPIN(pin); err != nil {
			return nil, err
		}
	}
	// Clone the default transport so we keep sane connection pooling/timeouts,
	// then allow self-signed TLS: HTTPS admin UIs on localhost (webmin, UniFi,
	// Proxmox, …) almost always present a self-signed cert, and the visitor's
	// trust boundary is the public tunnel URL (real TLS via Cloudflare), not the
	// loopback hop. This is the same posture as `cloudflared --no-tls-verify`.
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	// Bound time-to-FIRST-BYTE, never total duration. http.Client.Timeout is a
	// wall-clock cap on the whole exchange *including reading the body*, so with
	// it set any response that takes longer than it — a UniFi backup download, a
	// webmin package install streaming its log, a long SSE feed — was cut off
	// mid-body. Worse, it surfaced as a clean EOF (curl exit 0), so the caller
	// believed it had the complete file: silent truncation, not an error.
	// Measured through a live tunnel: a 75s stream stopped at 60s with no error.
	// Idleness is still bounded, in the right place — the relay re-arms a stall
	// watchdog on every chunk and gives up if one stops arriving.
	tr.ResponseHeaderTimeout = 60 * time.Second
	hc := &http.Client{
		Transport: tr,
		// Don't follow redirects: the visitor's browser should see the
		// 3xx so it can update its URL bar / honour cookie scope etc.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &Tunnel{
		sessionID:     id,
		pin:           pin,
		pinHash:       pinHash,
		webURL:        config.WebURL(),
		port:          opts.Port,
		public:        opts.Public,
		name:          sanitizeTitle(opts.Name),
		version:       opts.Version,
		httpClient:    hc,
		handshakeFD:   opts.HandshakeFD,
		handshakeAddr: opts.HandshakeAddr,
		startedAt:     startedAt, // zero unless resumed; Run stamps a fresh start otherwise
		wsStreams:     make(map[string]*wsStream),
		reqBodies:     make(map[string]chan []byte),
		respWindows:   make(map[string]*respWindow),
	}, nil
}

// tunnelCaps is what a tunnel tells the relay it can do. "long_pin": its PIN
// is a long one (session.NewExposePIN), so the relay's gate holds wrong PINs
// per source only. A tunnel carried across a restart with a six-digit PIN
// from before leaves it out, and keeps the port-wide count that PIN needs.
// "resp_acks": it reads tunnel_resp_ack, so a relay that sends them may mark
// its requests resp_acks and stream their responses through a window.
func tunnelCaps(pin string) []string {
	caps := []string{"req_chunk", "ws_subproto", "resp_acks"}
	if len(pin) >= session.ExposePINLength {
		caps = append(caps, "long_pin")
	}
	return caps
}

// PublicURL is the URL visitors hit. On the hosted relay each tunnel gets its
// own subdomain (port-<id>.reminal.app) so the forwarded app is served at the
// root of its own origin — its absolute-path assets, service worker, and
// same-origin/CORS all resolve, which a shared /p/<id>/ path prefix breaks.
// The id is lowercased because hostnames are case-insensitive and browsers
// lowercase them; the relay re-uppercases it to look up the session. For any
// other relay host (self-hosted / a custom REMINAL_WEB, or a *.workers.dev
// preview that can't have a custom wildcard cert) we keep the path form.
func (t *Tunnel) PublicURL() string {
	if u, err := url.Parse(t.webURL); err == nil && u.Host == "live.reminal.app" {
		return fmt.Sprintf("https://port-%s.reminal.app/", strings.ToLower(t.sessionID))
	}
	return fmt.Sprintf("%s/p/%s/", t.webURL, t.sessionID)
}

// Run is the main loop: connect, authenticate, register, serve tunnel
// requests until the WS dies, reconnect with backoff. Always headless —
// port-forwards never own the host terminal.
func (t *Tunnel) Run() error {
	if err := t.claimPortAndRecord(); err != nil {
		return err
	}
	defer func() { _ = session.ClearActive(t.sessionID) }()

	sigCh := make(chan os.Signal, 1)
	notifyAgentSignals(sigCh)
	defer signal.Stop(sigCh)
	stop := make(chan struct{})
	var stopOnce sync.Once
	closeStop := func() { stopOnce.Do(func() { close(stop) }) }
	t.hsMu.Lock()
	t.abandon = func() {
		closeStop()
		t.closeConn()
	}
	t.hsMu.Unlock()
	go func() {
		for sig := range sigCh {
			// SIGUSR1 (the shell agent's "pause" signal) means something else for
			// a forward, which has nothing to pause: hot-swap onto the binary now
			// on disk, keeping this session's id + PIN. `reminal restart --all`
			// and the post-upgrade restart send it — without this, a forward
			// started before an upgrade kept running the OLD code indefinitely,
			// so a user who upgraded to pick up a fix saw no change at all.
			if isPauseSignal(sig) {
				if err := t.execRestart(); err != nil {
					// Exec failed (binary missing/unreadable); keep serving on the
					// current image rather than dying.
					fmt.Fprintf(os.Stderr, "reminal expose: restart failed: %v — still running the previous version\n", err)
					continue
				}
				return // unreachable: the process image was replaced
			}
			// SIGINT/SIGTERM shut the forward down; `reminal stop` simply ends it.
			closeStop()
			// Close the live WS too — otherwise the read in runConnection sits
			// until its deadline, which makes `reminal stop` look like it didn't work.
			t.closeConn()
			return
		}
	}()

	// A new forward that can't reach the relay in time says why to the
	// `reminal expose` waiting on it, and ends, instead of leaving that to
	// time out with no reason while this one retries on in the background.
	if t.handshakePending() {
		go func() {
			select {
			case <-stop:
				return
			case <-time.After(tunnelReadyGiveUp):
			}
			if t.writeHandshakeError() {
				t.abandonForward()
			}
		}()
	}

	// Serve this machine's owner-derived directory channel too, so a machine
	// that's running ONLY a port forward (no shell session) is still visible and
	// reachable in `reminal machines`. No-op unless the machine has owners; the
	// relay elects a single host across all of the machine's sessions.
	go runDirectoryHost(stop, false, t.version)

	backoff := initialBackoff
	for {
		select {
		case <-stop:
			return nil
		default:
		}
		// If the PIN could not be sealed into the record at startup (keystore
		// locked), try again now that another connection cycle has come round —
		// by now the keystore is usually open.
		t.resealIfNeeded()
		start := time.Now()
		err := t.runConnection(stop)
		select {
		case <-stop:
			return nil
		default:
		}
		if err == nil {
			err = errors.New("connection closed")
		}
		t.setLastErr(humanize(err))
		if time.Since(start) > stableThresh {
			backoff = initialBackoff
		}

		var rl *rateLimitedError
		if errors.As(err, &rl) {
			wait := rl.retryAfter
			if wait < rateLimitMinWait {
				wait = rateLimitMinWait
			}
			fmt.Fprintf(os.Stderr, "reminal expose: %s\n", humanize(err))
			select {
			case <-stop:
				return nil
			case <-time.After(wait):
			}
			backoff = initialBackoff
			continue
		}
		fmt.Fprintf(os.Stderr, "reminal expose: %s — reconnecting in %v\n", humanize(err), backoff)
		select {
		case <-stop:
			return nil
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (t *Tunnel) activeRecord() session.Active {
	return session.Active{
		ID:           t.sessionID,
		PidStartedAt: session.SelfStartTime(),
		PidIdent:     session.SelfIdentity(),
		PIN:          t.pin,
		OpenURL:      t.PublicURL(),
		Public:       t.public, // no gate: its PIN is never handed out with its link (applyLocalOpen)
		PID:          os.Getpid(),
		StartedAt:    t.startedAt,
		Kind:         session.KindPort,
		Port:         t.port,
		Name:         t.name,
		Version:      t.version, // marks this forward as hot-swap-capable (see Active.Version)
	}
}

// lockPort holds a per-port lock under ~/.reminal, so the check-then-write that
// claims a port is serialized across processes. It returns a release func, or a
// nil release and an error when the lock could not be taken at all (an
// unwritable home — the caller falls through, and recordForward then fails too).
func lockPort(port int) (func(), error) {
	f, err := lockFile(fmt.Sprintf("port-%d.lock", port))
	if err != nil {
		return nil, err
	}
	return func() { unlockFile(f) }, nil
}

// claimPortAndRecord takes the port lock, refuses the port if another session
// already holds it, then writes this forward's record — all under the lock, so
// two `reminal expose <same port>` racing cannot both pass the check and both
// go live (each with its own URL and PIN, the second a stray `reminal stop`
// can't reach). The second waits on the lock, then sees the first's record and
// is turned away. A resumed forward (same session id) still takes its own port.
func (t *Tunnel) claimPortAndRecord() error {
	if unlock, err := lockPort(t.port); err == nil {
		defer unlock()
	}
	// Refuse a duplicate on the same port — would race for the same DO
	// room and confuse `reminal list`.
	if existing, err := session.ReadActiveByPort(t.port); err == nil && existing.ID != t.sessionID {
		return fmt.Errorf("port %d is already exposed (session %s, started %v ago)",
			t.port, existing.ID, time.Since(existing.StartedAt).Round(time.Second))
	}
	if t.startedAt.IsZero() {
		t.startedAt = time.Now() // a resumed forward keeps its original start time
	}
	// The record is the only place `reminal list`, the duplicate check, and
	// `reminal stop <port>` can find this forward. If it cannot be written at
	// all (an unwritable ~/.reminal) the forward would serve invisibly and
	// outlive every one of those — so don't serve; fail and say why.
	if err := t.recordForward(); err != nil {
		return fmt.Errorf("port %d: could not record the forward: %w", t.port, err)
	}
	return nil
}

// recordForward writes this forward's active record. It returns an error only
// when the record cannot be written at all (an unwritable ~/.reminal) — the
// forward must not serve then, since nothing could list it, de-duplicate it,
// or stop it. A keystore that cannot seal the PIN right now is NOT an error:
// the record goes to disk without the PIN and resealIfNeeded re-writes it once
// the keystore is available.
func (t *Tunnel) recordForward() error {
	sealed, err := session.WriteActiveReport(t.activeRecord())
	if err != nil {
		return err
	}
	t.pinUnsealed.Store(t.pin != "" && !sealed)
	return nil
}

// resealIfNeeded re-writes the record with its PIN if an earlier write could
// not seal it (the keystore was locked at the time). Called on each tick of
// the reconnect loop, so a forward that started while the keystore was locked
// gets its PIN into the record as soon as the keystore opens — rather than
// leaving the owner's open link landing on the gate with no PIN to show.
func (t *Tunnel) resealIfNeeded() {
	if !t.pinUnsealed.Load() {
		return
	}
	if sealed, err := session.WriteActiveReport(t.activeRecord()); err == nil && sealed {
		t.pinUnsealed.Store(false)
	}
}

func (t *Tunnel) runConnection(stop <-chan struct{}) (err error) {
	// Port-forward is a process-lifetime service; a panic in the synchronous
	// register/dispatch path must not crash it (spawned handleTunnelReq recovers
	// separately). Recover into an error so the caller reconnects.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("recovered from panic in tunnel connection: %v", r)
		}
	}()
	wsURL := config.SessionWS(t.sessionID, string(protocol.RoleTunnel))
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		if resp != nil && resp.StatusCode == 429 {
			return &rateLimitedError{retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
		}
		return fmt.Errorf("dial relay: %w", err)
	}
	defer conn.Close()
	conn.SetReadLimit(maxRelayMessageBytes) // untrusted relay — bound frame size
	t.connMu.Lock()
	t.conn = conn
	t.connMu.Unlock()
	defer func() {
		t.connMu.Lock()
		t.conn = nil
		t.connMu.Unlock()
		// The control socket is gone; every proxied visitor WebSocket rode over
		// it, so tear them all down. The relay closes the visitor sides too.
		t.closeAllWSStreams()
		// Unblock any handler still waiting for follow-on upload chunks that can
		// no longer arrive on the dead socket.
		t.closeAllReqBodies()
		// And every streamed response waiting on acknowledgements that cannot
		// arrive any more.
		t.stopAllRespWindows()
	}()

	if err := t.writeMsg(conn, protocol.Message{Type: protocol.TypeAuth, PinHash: t.pinHash}); err != nil {
		return err
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		return fmt.Errorf("auth read: %w", err)
	}
	var msg protocol.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		return fmt.Errorf("auth parse: %w", err)
	}
	if msg.Type == protocol.TypeError {
		return relayError(msg.Error)
	}
	if msg.Type != protocol.TypeAuthOK {
		return fmt.Errorf("unexpected auth response %q", msg.Type)
	}

	regPayload, _ := json.Marshal(map[string]any{
		"port":     t.port,
		"public":   t.public,
		"pin_hash": t.pinHash,
		// Tell the relay this agent can reassemble a chunked request body
		// (body_more + tunnel_req_body). Without it the relay must refuse an
		// upload too big for one message rather than chunk it — an older agent
		// silently drops the follow-on chunks and would write a TRUNCATED file.
		"caps": tunnelCaps(t.pin),
	})
	if err := t.writeMsg(conn, protocol.Message{
		Type: protocol.TypeTunnelRegister,
		Data: string(regPayload),
	}); err != nil {
		return err
	}

	// Connected + registered → tell `reminal expose` to print + exit.
	t.writeHandshake()

	// Keep the control socket alive. Every read below arms a 60s deadline, and
	// the relay only sends us something when a NEW request arrives — so while we
	// are merely streaming one long response back (a big download, a package
	// install's log, an SSE feed) nothing comes inbound, the deadline expires,
	// and runConnection tears the tunnel down, destroying every in-flight
	// request. That surfaced as a response silently truncated at exactly 60s
	// with a clean EOF, so the visitor believed the file was complete.
	// The relay auto-answers this ping without even waking its Durable Object,
	// and the pong refreshes the read deadline. The shell agent already does the
	// same thing on its socket; the tunnel never did.
	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		tk := time.NewTicker(30 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-pingDone:
				return
			case <-stop:
				return
			case <-tk.C:
				if err := t.writeMsg(conn, protocol.Message{Type: protocol.TypePing}); err != nil {
					return
				}
			}
		}
	}()

	for {
		select {
		case <-stop:
			return nil
		default:
		}
		_ = conn.SetReadDeadline(time.Now().Add(readDeadlineAgent))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		var m protocol.Message
		if err := json.Unmarshal(raw, &m); err != nil {
			continue
		}
		switch m.Type {
		case protocol.TypePing:
			_ = t.writeMsg(conn, protocol.Message{Type: protocol.TypePong})
		case protocol.TypeTunnelReq:
			// A large upload arrives as a head tunnel_req (body_more=true) plus
			// follow-on tunnel_req_body chunks. Register the body channel INLINE
			// here — before spawning the handler and before the next message is
			// read — so a chunk racing in right behind the head always finds it.
			var bodyCh chan []byte
			var bodyReqID string
			if reqID, more := peekReqBodyMore(m.Data); more && reqID != "" {
				bodyReqID = reqID
				t.reqBodiesMu.Lock()
				// Bound in-flight chunked uploads the way maxWSStreams bounds
				// proxied sockets — a relay that opens chunked bodies and never
				// finishes them must not grow the map without limit. Over the
				// cap we simply don't register: the handler proceeds with just
				// the first chunk and the follow-on chunks find no entry and are
				// dropped. Bounded, and it never blocks the read loop.
				if _, replacing := t.reqBodies[reqID]; replacing || len(t.reqBodies) < maxChunkedUploads {
					// A relay that reuses an in-flight req_id would otherwise
					// strand the previous handler on a channel nobody ever closes
					// (and which teardown can no longer see). Close as we displace.
					if prev := t.reqBodies[reqID]; prev != nil {
						close(prev)
					}
					bodyCh = make(chan []byte, 8)
					t.reqBodies[reqID] = bodyCh
				}
				t.reqBodiesMu.Unlock()
			}
			go t.handleTunnelReq(conn, m.Data, bodyReqID, bodyCh)
		case protocol.TypeTunnelReqBody:
			t.handleTunnelReqBody(m.Data)
		case protocol.TypeTunnelRespAck:
			t.handleTunnelRespAck(m.Data)
		case protocol.TypeTunnelWSOpen:
			// Runs inline: it only parses + registers the stream (no network), so
			// a tunnel_ws_data racing in right behind it always finds the stream
			// and buffers into it. The backend dial happens on its own goroutine.
			t.handleTunnelWSOpen(conn, m.Data)
		case protocol.TypeTunnelWSData:
			// Fast, non-blocking (buffered channel push) — must not stall the
			// shared read loop, so it never blocks on a slow backend.
			t.handleTunnelWSData(conn, m.Data)
		case protocol.TypeTunnelWSClose:
			t.handleTunnelWSClose(m.Data)
		}
	}
}

// peekReqBodyMore extracts just the req_id and body_more flag from a tunnel_req
// payload, so the read loop can register the body channel before spawning the
// handler (and before the first follow-on chunk is read).
func peekReqBodyMore(payload string) (reqID string, more bool) {
	var h struct {
		ReqID    string `json:"req_id"`
		BodyMore bool   `json:"body_more"`
	}
	_ = json.Unmarshal([]byte(payload), &h)
	return h.ReqID, h.BodyMore
}

// handleTunnelReqBody routes one follow-on request-body chunk to the waiting
// handleTunnelReq. The final chunk (more=false) closes the channel so the
// handler sees the body end. Runs inline on the read loop; the channel is
// buffered and the handler drains it into a buffer without touching the
// backend, so this never blocks on a slow upstream.
func (t *Tunnel) handleTunnelReqBody(payload string) {
	var msg struct {
		ReqID string `json:"req_id"`
		Body  string `json:"body"` // base64
		More  bool   `json:"more"`
	}
	if err := json.Unmarshal([]byte(payload), &msg); err != nil {
		return
	}
	t.reqBodiesMu.Lock()
	ch := t.reqBodies[msg.ReqID]
	if !msg.More && ch != nil {
		// Last chunk: unregister now so a late duplicate can't touch a closed
		// channel, and close after sending the final bytes below.
		delete(t.reqBodies, msg.ReqID)
	}
	t.reqBodiesMu.Unlock()
	if ch == nil {
		return
	}
	if msg.Body != "" {
		if raw, err := base64.StdEncoding.DecodeString(msg.Body); err == nil {
			ch <- raw
		}
	}
	if !msg.More {
		close(ch)
	}
}

// closeAllReqBodies closes every in-flight request-body channel on connection
// teardown, so a handleTunnelReq blocked waiting for more chunks unblocks
// (with a truncated body) instead of leaking a goroutine.
func (t *Tunnel) closeAllReqBodies() {
	t.reqBodiesMu.Lock()
	chans := t.reqBodies
	t.reqBodies = make(map[string]chan []byte)
	t.reqBodiesMu.Unlock()
	for _, ch := range chans {
		close(ch)
	}
}

// handleTunnelReq parses one tunnel_req payload, performs the local
// HTTP request, and sends back a tunnel_resp. Errors surface to the
// visitor as a 502 with the message in the body.
func (t *Tunnel) handleTunnelReq(conn *websocket.Conn, payload, bodyReqID string, bodyCh chan []byte) {
	// Spawned per relay-forwarded request (go t.handleTunnelReq); a panic here would
	// crash the port-forward. Contain it so one bad request just fails.
	defer func() {
		if r := recover(); r != nil {
			recoverLog("handleTunnelReq", r)
		}
	}()
	if bodyCh != nil {
		// Install the body-channel cleanup BEFORE anything that can return
		// early. The read loop registered this channel off a permissive peek of
		// the same payload; the strict unmarshal below can still reject it (a
		// type-mismatched field parses for one struct and not the other). If we
		// returned without draining, the read loop would block forever feeding a
		// channel nobody reads — and because it's parked on a channel send, not
		// a socket read, closing the socket wouldn't free it and teardown's
		// closeAllReqBodies would never run. Draining keeps the loop moving even
		// when this request is abandoned; bodyReqID is the key the loop used.
		defer func() {
			t.reqBodiesMu.Lock()
			// ours is true only when this channel is still the one registered
			// under bodyReqID — i.e. no other path (handleTunnelReqBody's final
			// chunk, a displacing reuse of the req_id, or teardown's
			// closeAllReqBodies) has already taken it over and closed it. Taking
			// it out of the map under the lock makes us its sole owner.
			ours := t.reqBodies[bodyReqID] == bodyCh
			if ours {
				delete(t.reqBodies, bodyReqID)
			}
			t.reqBodiesMu.Unlock()
			// Once it is out of the map, handleTunnelReqBody can no longer reach
			// it to close it on the final chunk, so a request rejected before its
			// body finished would leave the drain below blocking forever. Close
			// it ourselves — but only when we were the one who removed it, so we
			// never double-close one of the paths above already closed.
			if ours {
				close(bodyCh)
			}
			for range bodyCh {
			}
		}()
	}
	var req struct {
		ReqID    string            `json:"req_id"`
		Method   string            `json:"method"`
		URL      string            `json:"url"`
		Headers  map[string]string `json:"headers"`
		Body     string            `json:"body"`      // base64 (first chunk if BodyMore)
		BodyMore bool              `json:"body_more"` // more of the body arrives as tunnel_req_body chunks
		// RespAcks: the relay acknowledges what the visitor takes of a streamed
		// response (tunnel_resp_ack), so it is sent through a window instead
		// of being capped at maxTunnelResponse.
		RespAcks bool `json:"resp_acks"`
	}
	if err := json.Unmarshal([]byte(payload), &req); err != nil {
		return
	}
	// Assemble the request body. The common case is a single chunk in req.Body.
	// A large upload's remaining chunks arrive on bodyCh (registered by the read
	// loop); drain them here, bounded so a runaway upload can't OOM the agent.
	var body io.Reader
	// Kept so the request can be rebuilt if the first attempt fails because the
	// backend changed protocol (see the retry after httpClient.Do below) — the
	// io.Reader is consumed by then.
	var bodyBytes []byte
	if req.Body != "" || bodyCh != nil {
		var raw []byte
		if req.Body != "" {
			if b, err := base64.StdEncoding.DecodeString(req.Body); err == nil {
				raw = b
			}
		}
		if bodyCh != nil {
			// Cleanup (unregister + drain) is already deferred at function entry.
			for chunk := range bodyCh {
				// Over the ceiling — truncate rather than grow unbounded. Keep
				// DRAINING (never break): handleTunnelReqBody feeds this channel
				// inline on the shared read loop, so abandoning it would fill the
				// buffer and block every other request and proxied WebSocket
				// frame until this handler's backend call finished.
				if len(raw) >= maxTunnelResponse {
					continue
				}
				if len(raw)+len(chunk) > maxTunnelResponse {
					raw = append(raw, chunk[:maxTunnelResponse-len(raw)]...)
					continue
				}
				raw = append(raw, chunk...)
			}
		}
		if raw != nil {
			bodyBytes = raw
			body = bytes.NewReader(raw)
		}
	}
	// Build the target with a FIXED local host and ONLY the visitor's path+query.
	// String-concatenating req.URL would let a crafted value (e.g. "@evil.com/",
	// an absolute URL) redirect the proxied request off-box — an open-proxy / SSRF
	// pivot to internal services. Taking just Path+RawQuery and letting url.URL
	// re-add a leading "/" makes the host impossible to confuse.
	ref, perr := url.Parse(req.URL)
	if perr != nil {
		t.sendError(conn, req.ReqID, "bad request url")
		return
	}
	// RawPath preserves the ORIGINAL percent-encoding. Path alone is the decoded
	// form, so a literal %2F in the visitor's URL would reach the backend as a
	// real "/" — silently changing which resource is addressed (file managers and
	// APIs that put an encoded id or path in a segment depend on the difference).
	// url.URL only honours RawPath when it round-trips to Path, which is exactly
	// the case we care about.
	backendScheme, backendAddr := t.backendTarget()
	target := (&url.URL{
		Scheme:   backendScheme,
		Host:     backendAddr,
		Path:     ref.Path,
		RawPath:  ref.EscapedPath(),
		RawQuery: ref.RawQuery,
	}).String()
	httpReq, err := http.NewRequest(strings.ToUpper(req.Method), target, body)
	if err != nil {
		t.sendError(conn, req.ReqID, fmt.Sprintf("build request: %v", err))
		return
	}
	// Headers named in the visitor's own Connection header are hop-by-hop by
	// definition (RFC 9110 §7.6.1) and must not be relayed. Skipping only the
	// fixed list let a visitor smuggle a header past a backend that trusts the
	// proxy to have stripped it (the CVE-2022-31813 shape).
	connTokens := map[string]bool{}
	for k, v := range req.Headers {
		if !strings.EqualFold(k, "Connection") {
			continue
		}
		for _, tok := range strings.Split(v, ",") {
			if tok = strings.TrimSpace(tok); tok != "" {
				connTokens[strings.ToLower(tok)] = true
			}
		}
	}
	var visitorHost string
	for k, v := range req.Headers {
		if connTokens[strings.ToLower(k)] {
			continue
		}
		// The visitor does not get to choose what the backend believes about the
		// hop in front of it. Drop any client-supplied forwarding headers so ours
		// below are authoritative — otherwise a crafted X-Forwarded-For lands in
		// the app's audit log and can satisfy an `allow=`/`Require ip` rule, and a
		// crafted X-Forwarded-Proto convinces an app it is already on TLS.
		if isForwardingHeader(k) {
			continue
		}
		if strings.EqualFold(k, "Host") {
			// Handle Host BEFORE the hop-header guard (which lists "host"):
			// Go's Transport takes the outgoing Host from req.Host, NOT the
			// header map, so setting the header here would be silently ignored
			// and the backend would see Host: 127.0.0.1:<port>. Forward the
			// visitor's public host instead, so the backend's Host matches the
			// Origin/Referer the browser sends. Apps like webmin and UniFi
			// reject a login POST whose Referer/Origin host differs from the
			// host they were served at (CSRF / same-origin defence) — exactly
			// what a Cloudflare quick tunnel avoids by forwarding the public
			// host. The connection still dials 127.0.0.1:<port> via URL.Host.
			// (The relay forwards the header lowercased as "host".)
			visitorHost = v
			// Forward the Host EXACTLY as the browser sent it — which for https
			// never includes ":443". Do not "helpfully" add the port: apps that
			// CSRF-check with an exact string compare of Origin against
			// scheme://Host (Django, and any hand-rolled check) then see
			// "https://x" != "https://x:443" and reject every POST. Measured: a
			// Django-style check failed with the port appended and passed
			// without it. This matches what nginx ($http_host), Caddy
			// ({hostport}) and cloudflared all forward, since they too relay the
			// browser's header verbatim. (Webmin's referer check wants the port
			// to match its own listening port and warns on action pages without
			// it — but it does so behind Cloudflare's quick tunnel identically;
			// that is webmin's documented reverse-proxy configuration, not ours
			// to paper over by breaking other apps.)
			httpReq.Host = v
			continue
		}
		if isHopHeader(k) {
			continue
		}
		// Never forward the visitor's Accept-Encoding. If we did, Go's Transport
		// treats compression as caller-managed and hands us the raw, still-
		// compressed body with its Content-Encoding intact — which later gets
		// dropped in the relay, so the browser renders gzip bytes as gibberish.
		// By omitting it we let the Transport add its own Accept-Encoding: gzip
		// and transparently decompress, so we always forward an identity body.
		// Cloudflare re-compresses to the visitor at the edge.
		if strings.EqualFold(k, "Accept-Encoding") {
			continue
		}
		httpReq.Header.Set(k, v)
	}
	// Reverse-proxy hygiene — give the upstream the original scheme +
	// host so it can log + redirect correctly.
	httpReq.Header.Set("X-Forwarded-Proto", "https")
	if visitorHost != "" {
		httpReq.Header.Set("X-Forwarded-Host", visitorHost)
	}
	// Give the app the visitor's real address. Without it every request looks
	// like it came from the loopback hop, so access logs are useless and any
	// per-IP rate-limit or lockout counts the whole internet as one client —
	// webmin's default (5 failures / 60s) then lets one visitor lock everybody
	// out. Cloudflare hands us the client IP; it is the only trustworthy source
	// here, which is why the client's own X-Forwarded-* was dropped above.
	if ip := req.Headers["cf-connecting-ip"]; ip != "" {
		httpReq.Header.Set("X-Forwarded-For", ip)
		httpReq.Header.Set("X-Real-IP", ip)
	}

	resp, err := t.httpClient.Do(httpReq)
	if err != nil {
		// The backend may have moved under us — a server restarted with TLS
		// switched on or off keeps the same port, and one relaunched with a
		// different bind address (`--host localhost` vs `--host 127.0.0.1`) keeps
		// it too while changing loopback family. Either way what we cached on the
		// first request is now wrong for every request after, and without this the
		// tunnel stays pinned to the stale answer for its whole life (a plain
		// server answering every request with a TLS handshake error; or a dial
		// refused at an address nothing listens on any more) until the user stops
		// and re-exposes. Re-probe, and retry once only if an answer actually
		// changed; when neither has, fall through to the 502 below so a
		// genuinely-down backend still fails fast instead of paying for a
		// pointless second attempt.
		usedScheme, usedHost := httpReq.URL.Scheme, httpReq.URL.Host
		t.forgetBackendScheme()
		if freshScheme, freshAddr := t.backendTarget(); freshScheme != usedScheme || freshAddr != usedHost {
			retryReq := httpReq.Clone(httpReq.Context())
			retryReq.URL.Scheme = freshScheme
			retryReq.URL.Host = freshAddr
			if bodyBytes != nil {
				retryReq.Body = io.NopCloser(bytes.NewReader(bodyBytes))
				retryReq.ContentLength = int64(len(bodyBytes))
				retryReq.GetBody = func() (io.ReadCloser, error) {
					return io.NopCloser(bytes.NewReader(bodyBytes)), nil
				}
			}
			resp, err = t.httpClient.Do(retryReq)
		}
	}
	if err != nil {
		t.sendError(conn, req.ReqID, backendErrorMessage(err))
		return
	}
	// The other direction of the same staleness: a TLS backend spoken to in
	// cleartext does NOT fail at the transport layer, it answers politely — so
	// err is nil and the retry above never fires. Every server phrases it
	// differently (Go: 400 "Client sent an HTTP request to an HTTPS server";
	// UniFi: 400 "This combination of host and port requires TLS"; webmin: 302 to
	// https://<same host:port>), so matching those strings would be brittle and
	// would miss the next app. Treat the response only as a HINT and let the
	// probe decide — a plain-HTTP backend can never complete a TLS handshake, so
	// a genuine 400/302 from a real HTTP server is left untouched.
	if httpReq.URL.Scheme == "http" && looksLikeTLSWanted(resp, t.port) {
		t.forgetBackendScheme()
		if freshScheme, freshAddr := t.backendTarget(); freshScheme == "https" {
			_ = resp.Body.Close()
			retryReq := httpReq.Clone(httpReq.Context())
			retryReq.URL.Scheme = "https"
			retryReq.URL.Host = freshAddr
			if bodyBytes != nil {
				retryReq.Body = io.NopCloser(bytes.NewReader(bodyBytes))
				retryReq.ContentLength = int64(len(bodyBytes))
				retryReq.GetBody = func() (io.ReadCloser, error) {
					return io.NopCloser(bytes.NewReader(bodyBytes)), nil
				}
			}
			r2, e2 := t.httpClient.Do(retryReq)
			if e2 != nil {
				t.sendError(conn, req.ReqID, backendErrorMessage(e2))
				return
			}
			resp = r2
		}
	}
	defer resp.Body.Close()

	headers := map[string]string{}
	var setCookies []string
	var multiHeaders map[string][]string
	for k, v := range resp.Header {
		// Content-Length is a hop header everywhere else here (see the NOTE below)
		// because the runtime recomputes it from the body it actually sends. A
		// HEAD reply has no body that could contradict it, and reporting the size
		// WITHOUT transferring it is the entire point of the method — stripping it
		// left anything that probes a size first (caches, download managers,
		// curl -I) with no size at all.
		if strings.EqualFold(req.Method, "HEAD") && strings.EqualFold(k, "Content-Length") && len(v) > 0 {
			headers[k] = v[0]
			continue
		}
		if isHopHeader(k) || len(v) == 0 {
			continue
		}
		// Set-Cookie is not the only header that legitimately repeats: Vary,
		// Link, WWW-Authenticate, Content-Language and friends do too, and a
		// map[string]string keeps exactly one of them. Losing a Vary dimension
		// is the dangerous case — a cache then serves the wrong variant to the
		// wrong client. Carry every repeated header alongside the flat map,
		// which older relays keep reading as before.
		if len(v) > 1 && !strings.EqualFold(k, "Set-Cookie") {
			if multiHeaders == nil {
				multiHeaders = map[string][]string{}
			}
			multiHeaders[k] = v
		}
		// Set-Cookie is the one response header that legitimately repeats —
		// webmin/UniFi and many apps set several at login. A map[string]string
		// can only hold one, so carry the full list separately; the relay
		// re-emits each as its own Set-Cookie. (Collapsing them dropped the
		// app's session cookie and broke staying logged in.)
		if strings.EqualFold(k, "Set-Cookie") {
			setCookies = append(setCookies, v...)
			continue
		}
		headers[k] = v[0]
	}

	// The backend's Content-Length is not forwarded as a header: the Workers
	// runtime drops it from a response streamed from a ReadableStream, and the
	// edge repairs chunked framing, so an errored stream reaches the visitor as
	// a clean end. It goes as the head's "length" instead, and the relay streams
	// the body through a FixedLengthStream of that length: the visitor is given
	// the real Content-Length, and a body that ends short of it (sendAbort
	// below, a dropped tunnel) fails for them instead of looking complete. A
	// body of no stated length still cannot be signalled; the abort then only
	// stops the agent treating a failed read as a clean finish, and logs it.
	length := int64(-1)
	if !strings.EqualFold(req.Method, "HEAD") {
		length = resp.ContentLength
	}

	// The first tunnel_resp co-locates status+headers with a body chunk. Measure
	// the non-body overhead of that head message (marshal the exact head fields
	// with an empty body) so the first chunk's body can be shrunk to keep the whole
	// message under maxTunnelMessageBytes. Normal responses have tiny headers, so
	// firstChunkMaxRaw stays at tunnelChunkBytes and nothing changes; only a
	// backend with unusually large headers pays with a smaller first body chunk.
	// withHead adds what only the head message carries.
	withHead := func(m map[string]any) map[string]any {
		m["status"] = resp.StatusCode
		m["headers"] = headers
		if len(setCookies) > 0 {
			m["set_cookies"] = setCookies
		}
		if len(multiHeaders) > 0 {
			m["multi_headers"] = multiHeaders
		}
		if length >= 0 {
			m["length"] = length
		}
		return m
	}
	firstChunkMaxRaw := tunnelChunkBytes
	{
		probe, _ := json.Marshal(withHead(map[string]any{"req_id": req.ReqID, "body": "", "more": true}))
		// The DO cap applies to the OUTER wire message, where this inner JSON is
		// carried as an escaped string field (its quotes become \"), so measure
		// the outer message, not the inner. The base64 body added later needs no
		// escaping (its alphabet excludes JSON metacharacters), so its wire cost
		// is exactly base64Len(bytes).
		outerProbe, _ := json.Marshal(protocol.Message{Type: protocol.TypeTunnelResp, Data: string(probe)})
		overhead := len(outerProbe)
		if overhead >= maxTunnelMessageBytes {
			// The headers alone exceed the per-message cap: no body split can make
			// this head message fit, and sending it would drop the control socket.
			// Fail this one request cleanly (nothing is on the wire yet) instead.
			fmt.Fprintf(os.Stderr,
				"reminal expose: %s response headers too large to relay (%d bytes) — sending 502\n",
				req.URL, overhead)
			t.sendError(conn, req.ReqID, "reminal: response headers too large to relay")
			return
		}
		// base64 of N raw bytes is 4*ceil(N/3). Find the largest raw body whose
		// base64 fits the remaining budget beside the headers.
		if budget := maxTunnelMessageBytes - overhead; budget < ((tunnelChunkBytes+2)/3)*4 {
			firstChunkMaxRaw = (budget / 4) * 3
			if firstChunkMaxRaw < 0 {
				firstChunkMaxRaw = 0
			}
		}
	}

	// Stream the body as one or more tunnel_resp chunks. The FIRST chunk carries
	// status + headers; every chunk carries `more` (true = another follows). The
	// relay hands the visitor a streamed Response and enqueues each chunk as it
	// arrives, so a large body is no longer capped at one 1-MiB WS message. A
	// single-chunk body (the common case) is one message with more=false, which
	// an older relay still treats as a whole response.
	//
	// We flush a chunk when tunnelChunkBytes has accumulated (keeps big downloads
	// batched) OR streamFlushInterval elapses with bytes waiting (so a trickling
	// body — SSE, long-poll, live logs — reaches the visitor promptly) OR the body
	// ends. A background reader lets the flush timer fire even while a slow body
	// has us blocked on Read.
	//
	// To a relay that acknowledges (req.RespAcks), every chunk first waits for
	// room in the window (respWindowBytes not yet taken by the visitor): the
	// backend is read no faster than the visitor takes it, the relay holds a
	// bounded amount, and the body arrives whole however long it is.
	var win *respWindow
	if req.RespAcks {
		var closeWin func()
		win, closeWin = t.openRespWindow(req.ReqID)
		defer closeWin()
	}
	var total, sentBytes int64
	firstSent := false
	send := func(chunk []byte, more bool) error {
		if win != nil {
			if err := win.wait(sentBytes+int64(len(chunk)), respWindowBytes, respAckIdle); err != nil {
				return err
			}
		}
		sentBytes += int64(len(chunk))
		payload := map[string]any{
			"req_id": req.ReqID,
			"body":   base64.StdEncoding.EncodeToString(chunk),
			"more":   more,
		}
		if !firstSent {
			withHead(payload)
			firstSent = true
		}
		out, _ := json.Marshal(payload)
		return t.writeMsg(conn, protocol.Message{Type: protocol.TypeTunnelResp, Data: string(out)})
	}
	// sendAbort ends the response as a FAILURE. Once status+headers are on the
	// wire we can no longer change the status, so the only honest signal left is
	// to break the body stream: the relay errors the visitor's stream and their
	// client reports a failed transfer, instead of a 200 that looks complete but
	// is half a file.
	sendAbort := func(chunk []byte, msg string) error {
		payload := map[string]any{
			"req_id": req.ReqID,
			"body":   base64.StdEncoding.EncodeToString(chunk),
			"more":   false,
			"error":  msg,
		}
		out, _ := json.Marshal(payload)
		return t.writeMsg(conn, protocol.Message{Type: protocol.TypeTunnelResp, Data: string(out)})
	}

	// emit sends one chunk and, to a relay that does not acknowledge, tracks
	// the memory cap. Returns stop=true once the stream should end — either
	// because this was the final chunk or the cap was reached (in which case
	// the chunk goes out as an abort: the body is cut short).
	//
	// hitCap records WHICH of those two happened. The caller only sees a fused
	// `stop`, so without it a deliberate truncation is indistinguishable from a
	// body that simply ended — and the truncation is the one case worth saying
	// something about.
	hitCap := false
	emit := func(chunk []byte, final bool) (stop bool, err error) {
		total += int64(len(chunk))
		capped := win == nil && total >= maxTunnelResponse
		if capped {
			hitCap = true
		}
		// The FIRST message carries status+headers, so a full body chunk beside
		// large headers can exceed the DO per-message cap. Split a head-sized
		// piece off (more=true, body continues); send sets firstSent, so this runs
		// at most once and the remainder — now header-free and <= tunnelChunkBytes
		// — always fits. For normal (small-header) responses firstChunkMaxRaw ==
		// tunnelChunkBytes >= len(chunk), so this loop never runs.
		for !firstSent && len(chunk) > firstChunkMaxRaw {
			if e := send(chunk[:firstChunkMaxRaw], true); e != nil {
				return true, e
			}
			chunk = chunk[firstChunkMaxRaw:]
		}
		if capped && !final {
			return true, sendAbort(chunk, fmt.Sprintf("response over the %d MB limit", maxTunnelResponse/(1024*1024)))
		}
		if e := send(chunk, !final); e != nil {
			return true, e
		}
		return final, nil
	}

	// warnIfCapped tells the OPERATOR that a response was cut short. Only a relay
	// from before acknowledgements caps a response, and such a relay cannot tell
	// the visitor: the Workers runtime drops content-length on a streamed
	// response and the edge repairs chunked framing, so even the explicit
	// error-on-final-chunk that sendAbort uses arrives as a clean 200 (measured:
	// curl rc=0 on h1 and h2). The person running `reminal expose` is the only
	// one who can act on it.
	//
	// The cut lands at or just past maxTunnelResponse, never before it: emit only
	// notices the total AFTER sending a chunk, so the last chunk is whatever had
	// accumulated (measured 64.0–64.7 MB for a 64 MiB cap). Report the bytes
	// actually sent rather than implying a byte-exact limit.
	warnIfCapped := func() {
		if !hitCap {
			return
		}
		fmt.Fprintf(os.Stderr,
			"reminal expose: %s exceeded the %d MB response limit — the visitor received a truncated file (%d bytes) and their client cannot tell\n",
			req.URL, maxTunnelResponse/(1024*1024), total)
	}
	// ended is where the stream stops early or at its end: err from emit, if
	// any. A visitor that took nothing for respAckIdle gets its body broken
	// (nothing else would end it); one that has gone needs nothing more.
	ended := func(err error) {
		warnIfCapped()
		if errors.Is(err, errAckIdle) {
			fmt.Fprintf(os.Stderr, "reminal expose: %s: %v — ending its response\n", req.URL, err)
			_ = sendAbort(nil, err.Error())
		}
	}

	type bodyRead struct {
		data []byte
		err  error
	}
	reads := make(chan bodyRead, 4)
	readerDone := make(chan struct{})
	defer close(readerDone)
	go func() {
		for {
			b := make([]byte, streamReadBytes)
			n, rerr := resp.Body.Read(b)
			br := bodyRead{err: rerr}
			if n > 0 {
				br.data = b[:n]
			}
			select {
			case reads <- br:
			case <-readerDone:
				return
			}
			if rerr != nil {
				return
			}
		}
	}()

	pending := make([]byte, 0, tunnelChunkBytes+streamReadBytes)
	flush := time.NewTimer(streamFlushInterval)
	flush.Stop()
	defer flush.Stop()
	timerArmed := false
	armFlush := func() {
		if !timerArmed {
			flush.Reset(streamFlushInterval)
			timerArmed = true
		}
	}
	disarmFlush := func() {
		if timerArmed {
			if !flush.Stop() {
				<-flush.C
			}
			timerArmed = false
		}
	}

	for {
		select {
		case br := <-reads:
			if len(br.data) > 0 {
				pending = append(pending, br.data...)
				armFlush()
				for len(pending) >= tunnelChunkBytes {
					stop, err := emit(pending[:tunnelChunkBytes], false)
					// Keep the remainder, moved to the front of the same backing array.
					pending = append(pending[:0], pending[tunnelChunkBytes:]...)
					if err != nil || stop {
						ended(err)
						return
					}
				}
				if len(pending) == 0 {
					disarmFlush()
				}
			}
			if br.err != nil {
				// End of body (io.EOF) → flush what's left as the final chunk.
				// A real read error means the backend's body ended EARLY (upstream
				// reset, crash, short write against its own Content-Length). If
				// nothing has gone out yet a clean 502 is right; if status+headers
				// are already committed we must break the stream instead, or the
				// visitor receives a successful-looking 200 that is half a file —
				// silent corruption of, say, a database dump they will only find
				// out about when they try to restore it.
				if br.err == io.EOF {
					_, err := emit(pending, true)
					ended(err)
				} else if firstSent {
					fmt.Fprintf(os.Stderr, "reminal expose: upstream ended early on %s: %v — signalling a failed transfer\n", req.URL, br.err)
					_ = sendAbort(pending, br.err.Error())
				} else {
					t.sendError(conn, req.ReqID, fmt.Sprintf("read response: %v", br.err))
				}
				return
			}
		case <-flush.C:
			timerArmed = false
			if len(pending) > 0 {
				stop, err := emit(pending, false)
				pending = pending[:0]
				if err != nil || stop {
					ended(err)
					return
				}
			}
		}
	}
}

// looksLikeTLSWanted reports whether a response smells like "you just spoke
// plain HTTP to a TLS port". It is only a HINT — the caller confirms with a real
// TLS probe before changing anything — so it never has to be certain, and a
// genuine 400/redirect from a real HTTP server survives because that server
// cannot complete a TLS handshake.
//
// Kept deliberately narrow so ordinary traffic doesn't pay for a probe: exactly
// 400 (Go's "Client sent an HTTP request to an HTTPS server", UniFi's "This
// combination of host and port requires TLS"), or a redirect pointing at https
// on our own loopback port (webmin's MiniServ answers 302 to
// https://<same host>:<same port>). A plain 404 does not trigger it.
func looksLikeTLSWanted(resp *http.Response, port int) bool {
	if resp.StatusCode == http.StatusBadRequest {
		return true
	}
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return false
	}
	loc, err := resp.Location()
	if err != nil || loc == nil || loc.Scheme != "https" {
		return false
	}
	switch loc.Hostname() {
	case "127.0.0.1", "localhost", "::1":
	default:
		return false
	}
	return loc.Port() == "" || loc.Port() == strconv.Itoa(port)
}

// forgetBackendScheme drops the cached http/https answer so the next
// backendScheme() call re-probes. Called when a request fails in a way that
// suggests the backend changed protocol under us — a server restarted with TLS
// switched on or off keeps the same port, and without this the tunnel stays
// pinned to the stale scheme for its whole life (every request failing with a
// TLS error against a plain server, or vice versa) until the user re-exposes.
func (t *Tunnel) forgetBackendScheme() {
	t.schemeMu.Lock()
	t.scheme = ""
	t.addr = ""
	t.schemeMu.Unlock()
}

// backendTarget reports the scheme and the loopback host:port to use for the
// local backend, probing once and caching both answers together.
//
// The address is not always 127.0.0.1. An app can bind IPv6 loopback ONLY, and
// such a server is completely invisible at 127.0.0.1 — the dial is refused as if
// nothing were running, even though the user can reach it in their own browser.
// `listen(port, "localhost")` produces exactly that whenever the host resolves
// localhost to ::1 first, which is the default on macOS and on any /etc/hosts
// carrying `::1 localhost`. So IPv4 is tried first (it is the overwhelmingly
// common bind) and IPv6 loopback second.
//
// The fallback is close to free: a wrong-family loopback dial is refused
// immediately (measured ~0ms) rather than waiting out schemeProbeTimeout, so the
// IPv4 case pays nothing for it. Only a *filtered* loopback port — rare enough
// to accept — makes the probe wait twice.
func (t *Tunnel) backendTarget() (scheme, addr string) {
	t.schemeMu.Lock()
	defer t.schemeMu.Unlock()
	if t.scheme != "" && t.addr != "" {
		return t.scheme, t.addr
	}
	v4 := fmt.Sprintf("127.0.0.1:%d", t.port)
	for _, cand := range []string{v4, fmt.Sprintf("[::1]:%d", t.port)} {
		// A successful TLS handshake is the unambiguous signal of an HTTPS backend.
		// InsecureSkipVerify: we only care that the peer speaks TLS, not who it is.
		d := &net.Dialer{Timeout: schemeProbeTimeout}
		if c, err := tls.DialWithDialer(d, "tcp", cand, &tls.Config{InsecureSkipVerify: true}); err == nil {
			_ = c.Close()
			t.scheme, t.addr = "https", cand
			return t.scheme, t.addr
		}
		// Not TLS. If a plain TCP connection still opens, it's a live HTTP server.
		if c, err := net.DialTimeout("tcp", cand, schemeProbeTimeout); err == nil {
			_ = c.Close()
			t.scheme, t.addr = "http", cand
			return t.scheme, t.addr
		}
	}
	// Backend down on both families: use plain http at IPv4 loopback for this
	// attempt (the request will surface a clean 502 naming the address it tried)
	// but leave the cache empty so we re-probe next time.
	return "http", v4
}

func (t *Tunnel) backendScheme() string {
	scheme, _ := t.backendTarget()
	return scheme
}

// ---- port-forward WebSocket proxying ----

// handleTunnelWSOpen registers a proxied visitor WebSocket synchronously — no
// network — so a tunnel_ws_data frame racing in right behind it always finds the
// stream and buffers into it, then kicks the backend dial off on its own
// goroutine. Running the register inline (not the dial) is what closes the
// first-frame-drop race for auth-first protocols (GraphQL-ws, STOMP, MQTT/WS).
func (t *Tunnel) handleTunnelWSOpen(conn *websocket.Conn, payload string) {
	defer func() {
		if r := recover(); r != nil {
			recoverLog("handleTunnelWSOpen", r)
		}
	}()
	var req struct {
		StreamID string            `json:"stream_id"`
		URL      string            `json:"url"`
		Headers  map[string]string `json:"headers"`
	}
	if err := json.Unmarshal([]byte(payload), &req); err != nil || req.StreamID == "" {
		return
	}

	st := &wsStream{
		sendCh: make(chan wsFrame, wsStreamSendBuffer),
		done:   make(chan struct{}),
	}
	t.wsMu.Lock()
	// Refuse new streams past the ceiling (unless this id is replacing an existing
	// one, which is net-zero). Guards a public tunnel against fd/goroutine
	// exhaustion from a client that opens sockets without bound.
	if _, replacing := t.wsStreams[req.StreamID]; !replacing && len(t.wsStreams) >= maxWSStreams {
		t.wsMu.Unlock()
		// Refusing with no code meant the relay sent the browser a bare 1000
		// "normal closure" — a socket we turned away looking exactly like one
		// that finished cleanly, with nothing to act on.
		//
		// Unreachable today: the relay refuses a 513th visitor socket with a 503
		// BEFORE the upgrade is accepted, and it releases its count only after
		// telling us to close, so its count is never below ours. But the two
		// ceilings are equal by convention alone ("Matches the agent's
		// maxWSStreams"); raise one without the other and this path goes live
		// silently. 1011 rather than 1013 because 1011 is measured to survive
		// the relay's sock.close(), and an untestable path is the wrong place to
		// gamble on a code.
		t.sendWSCloseCode(conn, req.StreamID, websocket.CloseInternalServerErr,
			"reminal: too many connections")
		return
	}
	// A stream id collision (shouldn't happen — relay uses UUIDs) would orphan the
	// prior socket; close its resources directly (not via closeWSStream, which
	// would re-lock and, keyed by id, hit the entry we're about to overwrite).
	if prev := t.wsStreams[req.StreamID]; prev != nil {
		prev.closeOnce.Do(func() {
			close(prev.done)
			prev.mu.Lock()
			if prev.conn != nil {
				_ = prev.conn.Close()
			}
			prev.mu.Unlock()
		})
	}
	t.wsStreams[req.StreamID] = st
	t.wsMu.Unlock()

	go t.dialTunnelWSBackend(conn, st, req.StreamID, req.URL, req.Headers)
}

// dialTunnelWSBackend dials the local backend for an already-registered stream
// and, on success, starts the two pumps that shuttle frames both ways over the
// shared tunnel control socket. Any failure (or a teardown that happened while
// dialing) reports/echoes a close so the relay drops the visitor side.
func (t *Tunnel) dialTunnelWSBackend(conn *websocket.Conn, st *wsStream, streamID, rawURL string, reqHeaders map[string]string) {
	defer func() {
		if r := recover(); r != nil {
			recoverLog("dialTunnelWSBackend", r)
		}
	}()
	ref, perr := url.Parse(rawURL)
	if perr != nil {
		t.closeWSStreamCode(conn, streamID, st, true, websocket.CloseInternalServerErr,
			"reminal: invalid WebSocket URL")
		return
	}
	httpScheme, backendAddr := t.backendTarget()
	scheme := "ws"
	if httpScheme == "https" {
		scheme = "wss"
	}
	// RawPath for the same reason the HTTP path sets it: Path alone is the
	// DECODED form, so a literal %2F in the visitor's URL would be handed to the
	// backend as a real "/" — a different route, silently. Only %2F actually
	// changes (url.URL re-encodes %20, %25 and non-ASCII from Path either way),
	// which is exactly the character that alters which resource is addressed.
	dialURL := (&url.URL{
		Scheme:   scheme,
		Host:     backendAddr,
		Path:     ref.Path,
		RawPath:  ref.EscapedPath(),
		RawQuery: ref.RawQuery,
	}).String()

	// Forward the visitor's headers, minus the ones the WebSocket dialer must own
	// itself (Upgrade/Connection/Sec-WebSocket-Key/Version/Extensions, Host). The
	// requested subprotocols move to the dialer's Subprotocols field so it can
	// negotiate them properly instead of us hand-rolling the header.
	hdr := http.Header{}
	var subprotocols []string
	var wsHost string
	for k, v := range reqHeaders {
		if strings.EqualFold(k, "Host") {
			// Forward the visitor's public host as the WS Host (before the
			// reserved-header skip, which lists Host). gorilla maps a "Host" key
			// in the request header onto req.Host, so the backend's upgrade sees
			// a Host matching the Origin the browser sends — apps that enforce
			// same-origin on the WebSocket (e.g. UniFi's live portal) otherwise
			// reject the upgrade. The dial still targets 127.0.0.1 via dialURL.
			wsHost = v
			continue
		}
		if isHopHeader(k) || isWSReservedHeader(k) {
			continue
		}
		if strings.EqualFold(k, "Sec-WebSocket-Protocol") {
			for _, p := range strings.Split(v, ",") {
				if p = strings.TrimSpace(p); p != "" {
					subprotocols = append(subprotocols, p)
				}
			}
			continue
		}
		hdr.Set(k, v)
	}
	if wsHost != "" {
		hdr.Set("Host", wsHost)
	}

	dialer := *websocket.DefaultDialer
	dialer.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	dialer.HandshakeTimeout = 15 * time.Second
	dialer.Subprotocols = subprotocols
	backend, resp, err := dialer.Dial(dialURL, hdr)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		// Same staleness the HTTP path guards against, and the WS path needs it
		// independently: this dial picked ws/wss from the CACHED scheme, so a
		// backend that switched TLS on or off leaves every upgrade failing. HTTP
		// requests re-probe and recover on their own, but a client that only ever
		// opens a WebSocket would stay broken for the tunnel's whole life. Only
		// retry when the re-probe actually disagrees with what we just used, so a
		// genuinely unreachable backend still fails fast.
		usedWSScheme, usedAddr := scheme, backendAddr
		t.forgetBackendScheme()
		freshScheme, freshAddr := t.backendTarget()
		freshWSScheme := "ws"
		if freshScheme == "https" {
			freshWSScheme = "wss"
		}
		// Retry when EITHER answer moved: a server restarted with TLS flipped, or
		// one that came back bound to the other loopback family.
		if freshWSScheme != usedWSScheme || freshAddr != usedAddr {
			retryURL := (&url.URL{
				Scheme:   freshWSScheme,
				Host:     freshAddr,
				Path:     ref.Path,
				RawPath:  ref.EscapedPath(),
				RawQuery: ref.RawQuery,
			}).String()
			backend, resp, err = dialer.Dial(retryURL, hdr)
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
		}
	}
	if err != nil {
		// Without a code the relay falls back to 1000 "normal closure", so an
		// upgrade that FAILED was indistinguishable from one that finished
		// cleanly — the client saw success for a socket that never opened.
		t.closeWSStreamCode(conn, streamID, st, true, websocket.CloseInternalServerErr,
			wsCloseReason(err))
		return
	}
	// Bound a single backend frame so it can't exceed the relay's per-message
	// cap once base64-wrapped in a tunnel_ws_data envelope (the DO limits each WS
	// message to ~1 MiB). An over-limit frame trips gorilla's read limit, which
	// closes just this backend socket — the shared control socket, and every
	// other proxied stream on it, stays up. Matches the HTTP path's chunk ceiling.
	backend.SetReadLimit(tunnelChunkBytes)

	// Tell the relay which subprotocol the BACKEND actually chose. The relay
	// holds the visitor's 101 until this arrives (only when the client offered
	// one), so the handshake completes with the real pick instead of an echo of
	// the client's first offer — which left the browser believing it spoke a
	// protocol the backend had not selected.
	if op, merr := json.Marshal(map[string]any{
		"stream_id":   streamID,
		"subprotocol": backend.Subprotocol(),
	}); merr == nil {
		_ = t.writeMsg(conn, protocol.Message{Type: protocol.TypeTunnelWSOpened, Data: string(op)})
	}

	// Publish the backend, unless the stream was torn down while we were dialing
	// (visitor hung up, or the control socket that delivered the open has since
	// been replaced by a reconnect). In either case the dialed socket is orphaned.
	t.connMu.Lock()
	stale := t.conn != conn
	t.connMu.Unlock()
	st.mu.Lock()
	closed := false
	select {
	case <-st.done:
		closed = true
	default:
	}
	if closed {
		st.mu.Unlock()
		_ = backend.Close()
		return
	}
	if stale {
		st.mu.Unlock()
		_ = backend.Close()
		t.closeWSStream(nil, streamID, st, false)
		return
	}
	st.conn = backend
	st.mu.Unlock()

	// Writer: visitor→backend frames drained from sendCh (including any buffered
	// while the dial was in flight, in order).
	go func() {
		for {
			select {
			case <-st.done:
				return
			case f := <-st.sendCh:
				_ = backend.SetWriteDeadline(time.Now().Add(wsWriteWait))
				mt := websocket.TextMessage
				if f.binary {
					mt = websocket.BinaryMessage
				}
				if err := backend.WriteMessage(mt, f.data); err != nil {
					t.closeWSStreamCode(conn, streamID, st, true, websocket.CloseInternalServerErr,
						"reminal: connection to local server failed")
					return
				}
			}
		}
	}()

	// Reader: backend→visitor frames pushed as tunnel_ws_data.
	go func() {
		for {
			mt, data, rerr := backend.ReadMessage()
			if rerr != nil {
				// Relay the backend's close code + reason. Without it every
				// proxied socket reached the browser as a bare 1000, so a
				// client could not distinguish a policy close from a clean one.
				// Default to a failure. A backend that vanished WITHOUT a close frame —
				// crashed, restarted, dropped the socket — leaves these at zero, and
				// the relay turns a zero code into 1000, telling the browser the app
				// finished cleanly. A real close frame below overrides both.
				code, reason := websocket.CloseInternalServerErr,
					"reminal: local server closed the connection unexpectedly"
				// Only a code the backend actually put on the wire may replace the
				// default. gorilla reports an abrupt EOF as CloseError 1006 and a
				// close frame carrying no code as 1005; neither is a code the app
				// chose, and accepting them here reinstated the bare 1000 that the
				// default above exists to prevent.
				if ce, ok := rerr.(*websocket.CloseError); ok &&
					ce.Code != websocket.CloseAbnormalClosure &&
					ce.Code != websocket.CloseNoStatusReceived {
					code, reason = ce.Code, ce.Text
				}
				// The backend sent a frame past the ceiling we put on its socket
				// (tunnelChunkBytes), so it cannot be relayed inside the DO's
				// per-message cap. Tearing the stream down is right; blaming the
				// app was not. This is reachable with an ordinary-looking frame:
				// the relay admits anything <= the cap, and a backend that echoes
				// with even a few bytes of its own prefix returns one that is over
				// it. Saying "closed the connection unexpectedly" sent people to
				// debug a crash in their own server that never happened. Mirror
				// the relay's wording for this same limit in the other direction.
				// gorilla's ErrReadLimit is a plain sentinel, not a CloseError, so
				// it never matched the branch above.
				if errors.Is(rerr, websocket.ErrReadLimit) {
					code, reason = websocket.CloseMessageTooBig,
						"reminal: local server sent a message too big to relay"
				}
				t.closeWSStreamCode(conn, streamID, st, true, code, reason)
				return
			}
			if err := t.sendWSData(conn, streamID, data, mt == websocket.BinaryMessage); err != nil {
				// The shared control socket is gone — stop pumping this backend
				// rather than looping on a dead socket. No notify: it's already down.
				t.closeWSStream(conn, streamID, st, false)
				return
			}
		}
	}()
}

// handleTunnelWSData delivers one visitor→backend frame onto its stream's send
// queue. It never blocks the shared read loop: if the backend has fallen far
// enough behind that the queue is full, the stream is torn down instead.
func (t *Tunnel) handleTunnelWSData(conn *websocket.Conn, payload string) {
	var m struct {
		StreamID string `json:"stream_id"`
		Data     string `json:"data"`
		Binary   bool   `json:"binary"`
	}
	if err := json.Unmarshal([]byte(payload), &m); err != nil || m.StreamID == "" {
		return
	}
	t.wsMu.Lock()
	st := t.wsStreams[m.StreamID]
	t.wsMu.Unlock()
	if st == nil {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(m.Data)
	if err != nil {
		return
	}
	select {
	case st.sendCh <- wsFrame{data: raw, binary: m.Binary}:
	case <-st.done:
	default:
		// Backend is too far behind. Tear the stream down off the read loop: the
		// teardown notifies the relay (a control-socket write under wsWriteWait),
		// which must never block the shared loop that pumps every other stream.
		go t.closeWSStreamCode(conn, m.StreamID, st, true, websocket.CloseInternalServerErr,
			"reminal: local server too slow to keep up")
	}
}

// handleTunnelWSClose tears down a stream because the visitor side closed. No
// need to echo a close back to the relay — it initiated it.
func (t *Tunnel) handleTunnelWSClose(payload string) {
	var m struct {
		StreamID string `json:"stream_id"`
		Code     int    `json:"code"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(payload), &m); err != nil || m.StreamID == "" {
		return
	}
	t.wsMu.Lock()
	st := t.wsStreams[m.StreamID]
	t.wsMu.Unlock()
	// Visitor side initiated the close, so don't echo one back (notify=false).
	// Its code+reason still go to the backend as a real close frame, so the app
	// sees why the browser left instead of a bare disconnect.
	t.closeWSStreamCode(nil, m.StreamID, st, false, m.Code, m.Reason)
}

// closeWSStream stops both pumps, closes the backend socket, and (when notify is
// set, i.e. the backend side ended) tells the relay to close the visitor socket.
// The caller passes the exact *wsStream it owns so a stream-id reuse can never
// tear down a newer stream; the map entry is removed only if it still points at
// this stream. Idempotent via closeOnce, so the reader, writer, and control
// paths can all call it safely.
func (t *Tunnel) closeWSStream(conn *websocket.Conn, streamID string, st *wsStream, notify bool) {
	t.closeWSStreamCode(conn, streamID, st, notify, 0, "")
}

// closeWSStreamCode is closeWSStream carrying a close code + reason. When one
// is present it goes to the backend as a real close frame before the socket is
// dropped (so the app learns why the visitor left) and is relayed onward to the
// visitor. 1005/1006 are status codes a peer never puts on the wire, so they
// are treated as "no code" rather than forged into a frame.
func (t *Tunnel) closeWSStreamCode(conn *websocket.Conn, streamID string, st *wsStream, notify bool, code int, reason string) {
	if st == nil {
		return
	}
	if code == websocket.CloseNoStatusReceived || code == websocket.CloseAbnormalClosure {
		code, reason = 0, ""
	}
	t.wsMu.Lock()
	if t.wsStreams[streamID] == st {
		delete(t.wsStreams, streamID)
	}
	t.wsMu.Unlock()
	st.closeOnce.Do(func() {
		close(st.done)
		st.mu.Lock()
		if st.conn != nil { // nil if torn down before the backend dial resolved
			if code != 0 {
				_ = st.conn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(code, reason), time.Now().Add(wsWriteWait))
			}
			_ = st.conn.Close()
		}
		st.mu.Unlock()
		if notify && conn != nil {
			t.sendWSCloseCode(conn, streamID, code, reason)
		}
	})
}

func (t *Tunnel) closeAllWSStreams() {
	t.wsMu.Lock()
	streams := make(map[string]*wsStream, len(t.wsStreams))
	for id, st := range t.wsStreams {
		streams[id] = st
	}
	t.wsMu.Unlock()
	for id, st := range streams {
		t.closeWSStream(nil, id, st, false)
	}
}

func (t *Tunnel) sendWSData(conn *websocket.Conn, streamID string, data []byte, binary bool) error {
	payload, _ := json.Marshal(map[string]any{
		"stream_id": streamID,
		"data":      base64.StdEncoding.EncodeToString(data),
		"binary":    binary,
	})
	return t.writeMsg(conn, protocol.Message{Type: protocol.TypeTunnelWSData, Data: string(payload)})
}

// sendWSCloseCode reports a proxied socket's end, carrying the close code and
// reason the BACKEND sent. Without them every proxied socket reached the
// browser as a plain 1000 "normal closure", so a client could not tell
// "policy violation" (1008) or "going away" (1001) from a clean finish and its
// reconnect logic misfired. code 0 means no code was available.
func (t *Tunnel) sendWSCloseCode(conn *websocket.Conn, streamID string, code int, reason string) {
	m := map[string]any{"stream_id": streamID}
	if code != 0 {
		m["code"] = code
		m["reason"] = reason
	}
	payload, _ := json.Marshal(m)
	_ = t.writeMsg(conn, protocol.Message{Type: protocol.TypeTunnelWSClose, Data: string(payload)})
}

// isWSReservedHeader reports headers the WebSocket dialer sets itself; forwarding
// them from the visitor would collide with the handshake gorilla performs.
func isWSReservedHeader(name string) bool {
	switch strings.ToLower(name) {
	case "sec-websocket-key", "sec-websocket-version", "sec-websocket-extensions", "host":
		return true
	}
	return false
}

// backendErrorMessage describes why a request to the local server failed, in
// terms of what the operator should go and check. Go phrases all of these as a
// single opaque error, and calling every one of them "unreachable" was actively
// misleading: a server that answers with HTTP the parser rejects is running
// fine, and telling someone it is unreachable sends them to restart a healthy
// service instead of looking at what it replied.
func backendErrorMessage(err error) string {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return fmt.Sprintf("local server did not respond in time: %v", err)
	}
	var oe *net.OpError
	if errors.As(err, &oe) {
		if oe.Op == "dial" {
			return fmt.Sprintf("local server unreachable: %v", err)
		}
		// Connected, then the socket broke under us (reset, broken pipe).
		return fmt.Sprintf("connection to local server failed: %v", err)
	}
	// The connection succeeded and bytes came back — we just couldn't parse
	// them as HTTP. The server is up; its response is the problem.
	return fmt.Sprintf("local server sent a malformed HTTP response: %v", err)
}

// wsCloseReason explains a failed upgrade in the few bytes a close frame allows
// (the protocol caps the reason at 123). Deliberately not backendErrorMessage:
// gorilla reports a server that simply doesn't speak WebSocket at this path as
// "bad handshake", which is not malformed HTTP and shouldn't be described as it.
func wsCloseReason(err error) string {
	var oe *net.OpError
	if errors.As(err, &oe) && oe.Op == "dial" {
		return "reminal: local server unreachable"
	}
	if errors.Is(err, websocket.ErrBadHandshake) {
		return "reminal: local server rejected the WebSocket upgrade"
	}
	return "reminal: WebSocket upgrade to local server failed"
}

func (t *Tunnel) sendError(conn *websocket.Conn, reqID, msg string) {
	out, _ := json.Marshal(map[string]any{
		"req_id":  reqID,
		"status":  502,
		"headers": map[string]string{"Content-Type": "text/plain"},
		"body":    base64.StdEncoding.EncodeToString([]byte("reminal: " + msg + "\n")),
	})
	_ = t.writeMsg(conn, protocol.Message{Type: protocol.TypeTunnelResp, Data: string(out)})
}

// tunnelWriteWait bounds one write to the relay (wsWriteWait; a test makes
// it short).
var tunnelWriteWait = wsWriteWait

// writeMsg writes m to the relay. A write that fails, a timeout included,
// leaves a websocket connection unusable: every write after it fails at
// once, while reads may go on. So it is closed here, which ends the read
// loop and has the tunnel connect again (Run). Left open, a slow uplink's
// one write timeout left the forward up but answering nothing: each request
// came in and its answer failed.
func (t *Tunnel) writeMsg(conn *websocket.Conn, m protocol.Message) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(tunnelWriteWait))
	if err := conn.WriteJSON(m); err != nil {
		_ = conn.Close()
		return err
	}
	return nil
}

// errPortRestartUnsupported is returned where a forward can't be hot-swapped
// in place (Windows has no exec-in-place); the CLI turns it into a hint.
var errPortRestartUnsupported = errors.New("hot-swapping a port forward is not supported on this platform — run `reminal stop <port>` then `reminal expose <port>` again")

// execRestart replaces this process with the binary now on disk, carrying the
// forward's identity (id, PIN, PIN hash, start time) in the environment so the
// new image resumes the SAME session: the public URL stays valid and, since the
// PIN hash is unchanged, the relay keeps the auth-cookie signing key and every
// visitor stays logged in. The relay sees the control socket drop and the new
// image re-register within a second; in-flight requests on the old image are
// lost, as with any restart. Never returns on success.
func (t *Tunnel) execRestart() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate self: %w", err)
	}
	// After an upgrade the binary at our path has been REPLACED, so on Linux
	// /proc/self/exe now points at the unlinked old inode and reads as
	// "/path/reminal (deleted)". Exec-ing that string fails and we'd silently
	// stay on the old code — the precise outcome this restart exists to prevent.
	// The path minus the marker is where the new binary lives; use that.
	exe = strings.TrimSuffix(exe, " (deleted)")
	if st, serr := os.Stat(exe); serr != nil || st.IsDir() {
		return fmt.Errorf("binary to restart into is missing at %s: %v", exe, serr)
	}
	// Drop the relay connection first so the relay isn't left with a stale
	// socket that the new image's registration has to evict.
	t.connMu.Lock()
	if t.conn != nil {
		_ = t.conn.Close()
	}
	t.connMu.Unlock()
	args := []string{exe, "--expose-headless", "--expose-port", strconv.Itoa(t.port)}
	if t.name != "" {
		// Without this an upgrade restarts the forward nameless, and the name
		// a person gave it disappears from their list for no reason they can see.
		args = append(args, "--expose-name", t.name)
	}
	if t.public {
		args = append(args, "--expose-public")
	}
	env := append(os.Environ(),
		envTunResume+"=1",
		envTunSessionID+"="+t.sessionID,
		envTunPIN+"="+t.pin,
		envTunPinHash+"="+t.pinHash,
		envTunStartedAt+"="+strconv.FormatInt(t.startedAt.Unix(), 10),
	)
	return execTunnelBinary(exe, args, env)
}

// tunnelReadyGiveUp is how long a new forward tries to reach the relay before
// it reports why it couldn't and ends. It is shorter than
// spawnHandshakeTimeout, so the reason arrives before `reminal expose` stops
// waiting.
const tunnelReadyGiveUp = 12 * time.Second

func (t *Tunnel) closeConn() {
	t.connMu.Lock()
	if t.conn != nil {
		_ = t.conn.Close()
	}
	t.connMu.Unlock()
}

// setLastErr keeps why the relay couldn't be reached, as plain text: it can
// carry the relay's own words, and it is printed in the user's terminal.
func (t *Tunnel) setLastErr(msg string) {
	t.hsMu.Lock()
	t.lastErr = plainText(msg, 300)
	t.hsMu.Unlock()
}

func (t *Tunnel) abandonForward() {
	t.hsMu.Lock()
	a := t.abandon
	t.hsMu.Unlock()
	if a != nil {
		a()
	}
}

func (t *Tunnel) handshakePending() bool {
	t.hsMu.Lock()
	defer t.hsMu.Unlock()
	return t.handshakeFD != 0 || t.handshakeAddr != ""
}

// sendHandshake writes the one line back to `reminal expose`, if it hasn't
// been written yet. Callers hold hsMu.
func (t *Tunnel) sendHandshake(payload map[string]any) bool {
	if t.handshakeFD == 0 && t.handshakeAddr == "" {
		return false
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	w, err := handshakeWriter(t.handshakeFD, t.handshakeAddr)
	t.handshakeFD = 0
	t.handshakeAddr = ""
	if err != nil {
		return false
	}
	_, _ = w.Write(append(data, '\n'))
	_ = w.Close()
	return true
}

// writeHandshake gives `reminal expose` the new forward's credentials. If
// they can't be delivered (it gave up waiting), the forward ends.
func (t *Tunnel) writeHandshake() {
	t.hsMu.Lock()
	pending := t.handshakeFD != 0 || t.handshakeAddr != ""
	delivered := t.sendHandshake(map[string]any{
		"id":       t.sessionID,
		"pin":      t.pin,
		"open_url": t.PublicURL(),
		"pid":      os.Getpid(),
		"port":     t.port,
	})
	t.hsMu.Unlock()
	if pending && !delivered {
		t.abandonForward()
	}
}

// writeHandshakeError tells `reminal expose` why the forward couldn't reach
// the relay. It reports whether the forward should end: true unless its
// credentials were already delivered, whether or not this message arrives.
func (t *Tunnel) writeHandshakeError() bool {
	t.hsMu.Lock()
	defer t.hsMu.Unlock()
	if t.handshakeFD == 0 && t.handshakeAddr == "" {
		return false
	}
	reason := t.lastErr
	if reason == "" {
		reason = "couldn't reach the reminal relay"
	}
	t.sendHandshake(map[string]any{"error": reason})
	return true
}

// isHopHeader returns true for headers that mustn't be forwarded across
// proxies (RFC 7230 §6.1). Standard reverse-proxy hygiene.
// isForwardingHeader reports whether a header describes the proxy hop. These are
// ours to set: a visitor-supplied value must never reach the backend, or it can
// forge its way into audit logs and past IP-based access rules.
func isForwardingHeader(name string) bool {
	switch strings.ToLower(name) {
	case "x-forwarded-for", "x-forwarded-host", "x-forwarded-proto",
		"x-forwarded-port", "x-forwarded-scheme", "x-real-ip", "forwarded",
		// Client-IP headers various apps trust the same way they trust
		// X-Forwarded-For. The visitor doesn't get to set these either, or a
		// crafted value spoofs their source IP to an app that reads one for an
		// allowlist / rate-limit / audit log. true-client-ip matters most here:
		// apps configured to sit behind Cloudflare (reminal's own context) often
		// trust it, and it is an ordinary header name the edge doesn't guarantee
		// to overwrite on non-Enterprise plans. cf-connecting-ip is deliberately
		// NOT listed — the edge overwrites it, so it is authoritative, and the
		// backend legitimately reads it (it is also our X-Forwarded-For source).
		"true-client-ip", "x-client-ip", "x-cluster-client-ip":
		return true
	}
	return false
}

func isHopHeader(name string) bool {
	switch strings.ToLower(name) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
		"te", "trailer", "transfer-encoding", "upgrade", "host", "content-length":
		return true
	}
	return false
}

// ---- spawn helpers shared with `reminal expose` ----

// SpawnTunnel forks a detached headless port-forwarder via the running
// binary and blocks until the child writes its credentials back. Mirrors
// Spawn() (shell sessions) — same fd-3 handshake, same Setsid detach.
func SpawnTunnel(port int, public bool, name string) (*SpawnedSession, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate self: %w", err)
	}
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer devnull.Close()

	args := []string{
		"--expose-headless",
		"--expose-port", fmt.Sprintf("%d", port),
	}
	if public {
		args = append(args, "--expose-public")
	}
	if name != "" {
		args = append(args, "--expose-name", name)
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdin = devnull
	cmd.Stdout = devnull
	cmd.Stderr = devnull
	recv, afterStart, err := prepareHandshake(cmd)
	if err != nil {
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		afterStart()
		return nil, fmt.Errorf("start headless tunnel: %w", err)
	}
	afterStart()
	reapDetached(cmd)

	line, err := recv(spawnHandshakeTimeout)
	if err != nil {
		return nil, err
	}
	var sp SpawnedSession
	if err := json.Unmarshal([]byte(line), &sp); err != nil {
		return nil, fmt.Errorf("parse handshake: %w", err)
	}
	if sp.Error != "" {
		return nil, fmt.Errorf("couldn't share port %d: %s", port, plainText(sp.Error, 300))
	}
	return &sp, nil
}

// PrintSpawnedTunnel renders the new port-forward credentials for the
// user's calling shell. Distinct from PrintSpawned (shell sessions)
// because the URL shape and the "what is this?" copy differ.
func PrintSpawnedTunnel(sp *SpawnedSession, port int, public bool, version string) {
	out := bannerOut()
	fmt.Fprintln(out)
	mode := "PIN-protected"
	if public {
		mode = "public (no PIN required)"
	}
	fmt.Fprintf(out, "  reminal — exposing localhost:%d · %s · v%s\n", port, mode, version)
	fmt.Fprintln(out)
	fmt.Fprintf(out, "  Public URL:  %s\n", sp.OpenURL)
	if !public {
		fmt.Fprintf(out, "  PIN:         %s\n", sp.PIN)
		fmt.Fprintf(out, "  Quick link:  %s#p=%s   (one-tap auth for you)\n", sp.OpenURL, sp.PIN)
	}
	fmt.Fprintf(out, "  PID:         %d  (detached — survives this terminal closing)\n", sp.PID)
	fmt.Fprintln(out)
	qrURL := sp.OpenURL
	if !public {
		qrURL = sp.OpenURL + "#p=" + sp.PIN
	}
	// The same QR as `reminal info` / `reminal qr` (issue #85), plain ASCII when
	// redirected (issue #198).
	printJoinQR(out, qrURL)
	fmt.Fprintln(out)
	if public {
		fmt.Fprintln(out, "  This URL is open to anyone who finds it.")
	}
	fmt.Fprintf(out, "  To stop forwarding: reminal stop %d\n", port)
	fmt.Fprintln(out)
}

// ResolveLocalPort looks up a port-forward by either session ID or port
// number string. Used by the CLI so `reminal stop 3000` and
// `reminal stop F6WRJPE9` both work.
func ResolveLocalPort(arg string) (*session.Active, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return nil, errors.New("port or session id required")
	}
	if isAllDigits(arg) {
		var port int
		if _, err := fmt.Sscanf(arg, "%d", &port); err != nil {
			return nil, err
		}
		return session.ReadActiveByPort(port)
	}
	return session.ReadActiveByID(strings.ToUpper(arg))
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
