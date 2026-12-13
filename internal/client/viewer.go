// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/term"
	"reminal/internal/config"
	"reminal/internal/crypto"
	"reminal/internal/protocol"
	"reminal/internal/session"
)

// escapeKey is the byte that disconnects the viewer when typed at the
// keyboard. 0x1d (Ctrl-]) is telnet's traditional escape character and is
// almost never bound in modern shells, so it virtually never collides with
// what the remote shell wants to receive.
const escapeKey = 0x1d

// readDeadline bounds how long a WebSocket read can sit idle before we give
// up and trigger a reconnect. With pings every 30s under normal conditions
// we'll always see traffic well inside the window; a stuck read means the
// TCP connection is half-open (silently dropped by a middlebox) and the OS
// hasn't noticed yet. Mirrors ssh's ServerAliveInterval/CountMax behaviour.
const readDeadline = 60 * time.Second

type Viewer struct {
	// promptIn / promptEsc are the viewer's stdin and Ctrl-] channels, lent to
	// the owner handshake for the one question it may ask (askTrustMachine).
	promptIn  <-chan []byte
	promptEsc <-chan struct{}
	// seal is this connection's sealed-frame state (sealedviewer.go).
	seal viewerSeal
	// preconn is the first connection, made by Run before the terminal goes
	// raw; runConnection takes it instead of dialing.
	preconn *established
	// notReadySince is when the relay first answered "session not ready" in
	// the current run of attempts (see notReadyGrace); zero once connected.
	notReadySince time.Time
	// asleepSeen is when this terminal last found its session asleep: its
	// first handshakes with the session woken from it may go unanswered while
	// it starts, and are tried again, not taken as the end.
	asleepSeen time.Time

	// Atomics first for 64-bit alignment on 32-bit architectures.
	lastSeq       uint64
	droppedChunks uint64
	bytesSent     uint64 // plaintext stdin bytes forwarded to the agent
	bytesReceived uint64 // plaintext shell output received from the agent

	sessionID string
	pin       string
	owner     bool // connect PIN-free via this device's enrolled owner key
	id        string
	box       *crypto.Box

	// pendingDownloads buffers in-flight chunked downloads (from a host
	// `reminal send`) keyed by download_id, until every chunk arrives.
	// Guarded by downloadsMu. Mirrors the agent's pendingUploads.
	downloadsMu      sync.Mutex
	pendingDownloads map[string]*pendingDownload

	// everLocal is set once this viewer has connected over the same-machine
	// attach socket (no relay). It tells the reconnect loop that this is a local
	// session: if it then vanishes from the local registry (killed / agent gone)
	// while the relay is unreachable, there's nothing left to reconnect to, so
	// the loop should exit cleanly instead of spinning on "are you offline".
	everLocal bool

	writeMu   sync.Mutex
	helloOnce sync.Once // first-connect "Connected …" line; suppressed on reconnect
	// outageSaid is whether this outage has been told to the terminal yet:
	// said once, not on every retry (see Agent.outageSaid). Only Run's loop
	// and the runConnection it calls touch it.
	outageSaid bool
	// connectTime is set inside helloOnce; zero value means we never
	// actually connected (auth failed immediately, etc.), so we skip the
	// disconnect summary.
	connectTime time.Time
}

func NewViewer(sessionID, pin string) (*Viewer, error) {
	sessionID = strings.ToUpper(strings.TrimSpace(sessionID))
	pin = strings.TrimSpace(pin)
	if sessionID == "" {
		return nil, fmt.Errorf("session ID required")
	}
	if err := session.ValidatePIN(pin); err != nil {
		return nil, err
	}
	// box is established per WebSocket connection via the EKE
	// handshake in negotiateSessionKey (see runConnection).
	return &Viewer{
		sessionID:        sessionID,
		pin:              pin,
		id:               newViewerID(),
		pendingDownloads: make(map[string]*pendingDownload),
	}, nil
}

func newViewerID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("v-%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("v-%x", b)
}

func Connect(sessionID, pin string) error {
	v, err := NewViewer(sessionID, pin)
	if err != nil {
		return err
	}
	return v.Run()
}

// NewOwnerViewer builds a viewer that connects PIN-free, authenticating with
// this device's enrolled owner key instead of a PIN.
func NewOwnerViewer(sessionID string) (*Viewer, error) {
	sessionID = strings.ToUpper(strings.TrimSpace(sessionID))
	if sessionID == "" {
		return nil, fmt.Errorf("session ID required")
	}
	return &Viewer{
		sessionID:        sessionID,
		owner:            true,
		pendingDownloads: make(map[string]*pendingDownload),
	}, nil
}

// ConnectOwner connects to a session PIN-free as an enrolled owner device. The
// returned bool reports whether a session was ever established — so the caller
// can tell "the machine doesn't recognise this device" (connected=false, fall
// back to a PIN) from "connected fine, then the session ended" (connected=true).
func ConnectOwner(sessionID string) (connected bool, err error) {
	v, err := NewOwnerViewer(sessionID)
	if err != nil {
		return false, err
	}
	err = v.Run()
	return !v.connectTime.IsZero(), err
}

func (v *Viewer) Run() error {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return fmt.Errorf("stdin is not a terminal")
	}

	// The first connection, handshake included, is made before the terminal
	// goes raw and before anything reads stdin: a wrong PIN comes back as a
	// plain error, and whoever asked for the PIN can ask again on a terminal
	// nobody else is reading. Anything short of that (no network, a relay
	// that asks us to wait, a dropped socket) is retried here, with the same
	// pacing as a reconnect later; Ctrl-C stops it.
	v.notify("Connecting…  (Ctrl-C to stop)")
	for backoff := initialBackoff; ; {
		est, err := v.establish()
		if err == nil {
			v.preconn = est
			break
		}
		var fatal *fatalErr
		if errors.As(err, &fatal) {
			return fatal.err
		}
		wait := backoff
		var rl *rateLimitedError
		if errors.As(err, &rl) {
			if wait = rl.retryAfter; wait < rateLimitMinWait {
				wait = rateLimitMinWait
			}
			v.sayOutage(humanize(err)) // says the wait itself
		} else {
			var say string
			say, wait = v.outageSay(err, wait)
			v.sayOutage(say)
		}
		time.Sleep(wait)
		if backoff *= 2; backoff > maxBackoff {
			backoff = maxBackoff
		}
	}

	oldState, err := term.MakeRaw(fd)
	if err != nil {
		return fmt.Errorf("enable raw mode: %w", err)
	}
	defer term.Restore(fd, oldState)

	setRemoteIndicator(v.sessionID)
	defer clearRemoteIndicator()
	defer v.printDisconnectSummary()

	// One stdin reader for the lifetime of the viewer; per-connection
	// goroutines drain from this channel. A bounded buffer means we drop
	// rather than block during disconnects — blocking would let a user's
	// `rm -rf` typed mid-blackout replay on reconnect long after they
	// walked away. The drop count is surfaced on the next successful
	// connection so it's never silent (see notifyDropped).
	stdinCh := make(chan []byte, 256)
	stdinDone := make(chan struct{})
	// escapeCh fires when the user presses Ctrl-] (telnet's escape key,
	// almost never bound in modern shells). In raw mode local Ctrl+C is
	// forwarded to the remote shell, so this is the only way to cleanly
	// quit the viewer without killing the terminal window.
	escapeCh := make(chan struct{})
	go func() {
		defer close(stdinDone)
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				if i := bytes.IndexByte(buf[:n], escapeKey); i >= 0 {
					// Flush any bytes typed before the escape so the user's
					// last keystrokes aren't lost. Drop anything after; the
					// user's intent is to leave.
					if i > 0 {
						chunk := make([]byte, i)
						copy(chunk, buf[:i])
						select {
						case stdinCh <- chunk:
						default:
							atomic.AddUint64(&v.droppedChunks, 1)
						}
					}
					close(escapeCh)
					return
				}
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				select {
				case stdinCh <- chunk:
				default:
					atomic.AddUint64(&v.droppedChunks, 1)
				}
			}
			if err != nil {
				return
			}
		}
	}()

	// Terminal-resize notifications (SIGWINCH on Unix, a size poller on Windows).
	winCh, stopWinCh := watchResize()
	defer stopWinCh()

	// Ctrl+C / SIGTERM → clean exit.
	intCh := make(chan os.Signal, 1)
	signal.Notify(intCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(intCh)

	backoff := initialBackoff
	first := true
	for {
		select {
		case <-intCh:
			fmt.Fprint(os.Stderr, "\r\n")
			return nil
		case <-escapeCh:
			return nil
		case <-stdinDone:
			return io.EOF
		default:
		}

		if !first && !v.outageSaid {
			v.notify("Reconnecting…")
		}

		start := time.Now()
		err := v.runConnection(stdinCh, winCh, intCh, escapeCh)
		select {
		case <-intCh:
			fmt.Fprint(os.Stderr, "\r\n")
			return nil
		case <-escapeCh:
			return nil
		default:
		}

		// Fatal errors should propagate up; transient errors trigger reconnect.
		var fatal *fatalErr
		if errors.As(err, &fatal) {
			return fatal.err
		}

		// A same-machine session we were attached to has vanished from the local
		// registry — it was killed, or its agent died. There is nothing left to
		// reconnect to locally, and retrying only the relay would spin forever on
		// "are you offline" when there's no network. Exit cleanly instead. (A
		// hot-restart keeps the registry entry, so this doesn't fire on restart;
		// only a real kill/exit clears it.)
		// One asleep is not ended: it comes back on its id when woken, and this
		// terminal waits for that (asleepError says so meanwhile).
		if v.everLocal && !session.IsAsleep(v.sessionID) {
			if _, e := session.ReadActiveByID(v.sessionID); e != nil {
				v.notify(fmt.Sprintf("Session %s ended.", v.sessionID))
				return nil
			}
		}

		if time.Since(start) > stableThresh {
			backoff = initialBackoff
		}

		// Rate-limited path: switch to a long pause so reconnect spam
		// doesn't extend Cloudflare's throttle window. Same handling
		// as the agent.
		var rl *rateLimitedError
		if errors.As(err, &rl) {
			wait := rl.retryAfter
			if wait < rateLimitMinWait {
				wait = rateLimitMinWait
			}
			v.sayOutage(humanize(err))
			select {
			case <-intCh:
				fmt.Fprint(os.Stderr, "\r\n")
				return nil
			case <-escapeCh:
				return nil
			case <-time.After(wait):
			}
			first = false
			backoff = initialBackoff
			continue
		}

		say, wait := v.outageSay(err, backoff)
		v.sayOutage(say)

		select {
		case <-intCh:
			fmt.Fprint(os.Stderr, "\r\n")
			return nil
		case <-escapeCh:
			return nil
		case <-time.After(wait):
		}
		first = false
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

// fatalErr wraps an error that should not trigger reconnect (e.g., bad PIN,
// session expired, lockout). The viewer exits when one is returned.
type fatalErr struct{ err error }

func (e *fatalErr) Error() string { return e.err.Error() }
func (e *fatalErr) Unwrap() error { return e.err }

// localAttachDialTimeout bounds the connect to a same-machine socket — it is a
// local socket, so this is generous; a slow/absent one falls back to the relay.
const localAttachDialTimeout = 2 * time.Second

// localAttachSocket returns a same-machine session's attach socket path if that
// session is in THIS machine's registry and its socket is present — i.e. a local
// attach is possible without the relay. See attach.go.
func localAttachSocket(sessionID string) (string, bool) {
	if _, err := session.ReadActiveByID(sessionID); err != nil {
		return "", false // not a session on this machine
	}
	p, err := attachSockPath(sessionID)
	if err != nil {
		return "", false
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode()&os.ModeSocket == 0 {
		return "", false
	}
	return p, true
}

// dial opens the connection to the session, preferring a same-machine local
// socket over the relay. When the session is running on THIS machine and its
// attach socket is up, it dials that (no relay — works offline and skips the
// cloud round-trip); otherwise, or if the local dial fails, it falls back to the
// relay exactly as before. The local flag tells the caller to skip the
// relay-only auth step; the end-to-end PIN/owner handshake runs either way.
func (v *Viewer) dial() (conn *websocket.Conn, local bool, resp *http.Response, err error) {
	if sock, ok := localAttachSocket(v.sessionID); ok {
		d := websocket.Dialer{
			HandshakeTimeout: localAttachDialTimeout,
			NetDial: func(_, _ string) (net.Conn, error) {
				return net.DialTimeout("unix", sock, localAttachDialTimeout)
			},
		}
		// The host in this URL is a placeholder — NetDial ignores it and dials
		// the socket; the path must match the agent's attach handler.
		if c, _, derr := d.Dial("ws://local/attach", nil); derr == nil {
			return c, true, nil, nil
		}
		// Socket present but unreachable (session just exited, or stale) — fall
		// through to the relay.
	}
	wsURL := config.SessionWS(v.sessionID, string(protocol.RoleViewer))
	conn, resp, err = websocket.DefaultDialer.Dial(wsURL, nil)
	return conn, false, resp, err
}

func (v *Viewer) runConnection(stdinCh <-chan []byte, winCh <-chan os.Signal, intCh <-chan os.Signal, escapeCh <-chan struct{}) (err error) {
	// The viewer processes messages from the agent it connected to; a compromised
	// or buggy agent must not be able to crash the viewer with a crafted message.
	// Recover a handler panic into an error so runViewer reconnects instead of
	// crashing. Mirrors the agent's runConnection recover.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("recovered from panic in viewer connection handler: %v", r)
		}
	}()
	// The owner handshake may need to ask whether to trust a machine this
	// device has not connected to before; on a reconnect it asks through the
	// raw-mode reader.
	v.promptIn, v.promptEsc = stdinCh, escapeCh
	est := v.preconn
	v.preconn = nil
	if est == nil {
		if est, err = v.establish(); err != nil {
			return err
		}
	}
	conn, dialTime := est.conn, est.dialTime
	defer conn.Close()

	// One-time "Connected …" line on the first successful connect. Trust
	// signal (encryption named explicitly), diagnostic (handshake time so
	// users know if the relay is sluggish), and UX (Ctrl-] hint repeated).
	// On reconnect we print a SHORTER but UNMISSABLE confirmation so the
	// user doesn't have to guess "is it back?" — without this they'd see
	// only the reconnect-attempt notices and have to type-and-hope.
	isReconnect := !v.connectTime.IsZero()
	v.helloOnce.Do(func() {
		v.connectTime = time.Now()
		v.notify(fmt.Sprintf("Connected to %s · handshake %v · AES-256-GCM end-to-end · Ctrl-] to disconnect",
			v.sessionID, dialTime.Round(time.Millisecond)))
	})
	v.outageSaid = false
	if isReconnect {
		v.notify(fmt.Sprintf("Reconnected to %s — back online. Press Enter to refresh the prompt.",
			v.sessionID))
	}

	// If we dropped any stdin bytes while reconnecting, surface that now —
	// the user needs to know to retype anything important. Reset on every
	// successful authenticate so the notification reflects the most recent
	// blackout, not lifetime totals.
	if n := atomic.SwapUint64(&v.droppedChunks, 0); n > 0 {
		v.notify(fmt.Sprintf("%d input chunk(s) dropped during the disconnect — retype anything you typed while offline.", n))
	}

	// agentLive tracks whether the relay says the agent is currently connected.
	// We start optimistic; the relay corrects us with agent_offline if needed.
	var agentLive atomic.Bool
	agentLive.Store(true)

	// On (re)connect, resync the terminal size FIRST so any SIGWINCH-
	// triggered redraw on the agent is included in the scrollback replay
	// the agent is about to send. Then request the replay.
	v.sendResizeNow(conn)
	if err := v.sendResume(conn); err != nil {
		return err
	}

	readerDone := make(chan error, 1)
	go func() {
		readerDone <- v.runReader(conn, &agentLive)
	}()

	pingTicker := time.NewTicker(30 * time.Second)
	defer pingTicker.Stop()

	for {
		select {
		case <-intCh:
			return &fatalErr{err: errors.New("interrupted")}
		case <-escapeCh:
			return &fatalErr{err: errors.New("disconnected")}
		case err := <-readerDone:
			if err == nil {
				err = errors.New("relay closed")
			}
			return err
		case data, ok := <-stdinCh:
			if !ok {
				return &fatalErr{err: io.EOF}
			}
			if !agentLive.Load() {
				// Drop input when the agent is offline; otherwise it would
				// be silently consumed by the relay. Count so we can warn
				// the user on the next agent_online transition.
				atomic.AddUint64(&v.droppedChunks, 1)
				continue
			}
			enc, err := v.box.Encrypt(data)
			if err != nil {
				return err
			}
			if err := v.writeMsg(conn, protocol.Message{Type: protocol.TypeData, Data: enc}); err != nil {
				return err
			}
			atomic.AddUint64(&v.bytesSent, uint64(len(data)))
		case <-winCh:
			v.sendResizeNow(conn)
		case <-pingTicker.C:
			if err := v.writeMsg(conn, protocol.Message{Type: protocol.TypePing}); err != nil {
				return err
			}
		}
	}
}

// kexTimeout bounds the PIN handshake. Generous enough to survive a
// slow agent reply over a sluggish relay, short enough that a stuck
// handshake doesn't pin a user-visible terminal forever.
const kexTimeout = 15 * time.Second

// ownerKexTimeout is short: a successful owner handshake completes in
// milliseconds, so if the agent hasn't answered by now this device isn't
// enrolled — return quickly so the caller can fall back to a PIN prompt.
const ownerKexTimeout = 4 * time.Second

// ErrNotOwner means the agent didn't complete an owner handshake — the device
// isn't recognised (or the agent is offline). It's the ONLY owner-connect
// failure the caller may quietly fall back to a PIN for; every other failure
// (a bad machine signature, a changed machine identity) is a security event
// that must be surfaced, not downgraded.
var ErrNotOwner = errors.New("this device isn't a recognised owner of the machine")

// notReadyGrace is how long "session not ready" from the relay is retried
// before it is taken to mean the session is not there: long enough for a
// machine's own reconnect backoff to run its course after a relay outage,
// short enough that a mistyped id still fails soon.
const notReadyGrace = 2 * maxBackoff

func isNotReady(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "session not ready") || strings.Contains(msg, "session not found or not ready")
}

// established is a connection that has passed the relay's check and the
// end-to-end handshake, ready for the session.
type established struct {
	conn     *websocket.Conn
	dialTime time.Duration
}

// establish dials, authenticates with the relay and runs the end-to-end
// handshake. A wrong PIN or a refused machine comes back as a fatalErr.
func (v *Viewer) establish() (*established, error) {
	dialStart := time.Now()
	conn, local, resp, err := v.dial()
	if err != nil {
		if resp != nil && resp.StatusCode == 429 {
			return nil, &rateLimitedError{retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
		}
		if session.IsAsleep(v.sessionID) {
			v.asleepSeen = time.Now()
			return nil, asleepError{v.sessionID} // its socket is gone while it sleeps
		}
		return nil, fmt.Errorf("dial: %w", err)
	}
	if local {
		v.everLocal = true // remember this is a same-machine session (see runViewer)
	}
	conn.SetReadLimit(maxRelayMessageBytes) // untrusted peer — bound frame size
	dialTime := time.Since(dialStart)

	// The relay auth (viewer proves the session is live, gets AuthOK) only
	// exists on the relay path. A local attach connects straight to the agent's
	// socket, so there is no relay to answer it — skip it. The PIN/owner
	// handshake below is the real end-to-end gate and runs identically either
	// way, so a local attach still needs the correct PIN.
	if !local {
		if err := v.authenticate(conn); err != nil {
			conn.Close()
			// "Not ready" is the relay back before the machine has reconnected
			// to it (its own backoff runs to maxBackoff): temporary for a while,
			// then a session that is not there. Anything else is fatal — wrong
			// PIN, locked out, mismatched session.
			if session.IsAsleep(v.sessionID) {
				v.notReadySince, v.asleepSeen = time.Time{}, time.Now()
				return nil, asleepError{v.sessionID} // not gone: it comes back when woken
			}
			if isNotReady(err) {
				if v.notReadySince.IsZero() {
					v.notReadySince = time.Now()
				}
				if time.Since(v.notReadySince) < notReadyGrace {
					return nil, err
				}
			}
			return nil, &fatalErr{err: err}
		}
	}
	v.notReadySince = time.Time{}
	negotiate := v.negotiateSessionKey
	if v.owner {
		negotiate = v.negotiateSessionKeyOwner
	}
	if err := negotiate(conn); err != nil {
		conn.Close()
		if session.IsAsleep(v.sessionID) {
			v.asleepSeen = time.Now()
			return nil, asleepError{v.sessionID} // it went to sleep as this was answered
		}
		if !v.asleepSeen.IsZero() && time.Since(v.asleepSeen) < wakingGrace {
			return nil, wakingError{} // just woken, still starting: tried again
		}
		// A wrong PIN fails the unwrap; a refused machine fails the owner
		// check. Both are fatal: reconnecting would repeat them.
		return nil, &fatalErr{err: err}
	}
	return &established{conn: conn, dialTime: dialTime}, nil
}

// negotiateSessionKey runs the v2 PIN-authenticated X25519 handshake.
// Replaces the deterministic deriveKey(sessionID, pin) used in v1,
// which gave a relay-recorded ciphertext frame only ~20 bits of
// secrecy against offline brute force. See internal/crypto/kex.go.
func (v *Viewer) negotiateSessionKey(conn *websocket.Conn) error {
	exIDHex, exID, err := crypto.NewExID()
	if err != nil {
		return fmt.Errorf("handshake: ex_id: %w", err)
	}
	// Two elements, one handshake: the sid as before (an agent from before
	// the sealed-frames binding answers it) and the sid that names sealed
	// frames (one that knows it answers that, sealed, the answer keyed in).
	st, mine, err := crypto.NewCPace([]byte(v.pin), []byte(pakeChannel), pakeSID(v.sessionID, exID, false), true)
	if err != nil {
		return fmt.Errorf("handshake: %w", err)
	}
	stF, mineF, err := crypto.NewCPace([]byte(v.pin), []byte(pakeChannel), pakeSID(v.sessionID, exID, true), true)
	if err != nil {
		return fmt.Errorf("handshake: %w", err)
	}
	v.resetSeal()
	initMsg := protocol.Message{
		Type:       protocol.TypePakeInit,
		ExID:       exIDHex,
		Data:       base64.StdEncoding.EncodeToString(mine),
		FramesData: base64.StdEncoding.EncodeToString(mineF),
		Frames:     1,
	}
	if err := v.writeMsg(conn, initMsg); err != nil {
		return fmt.Errorf("handshake: send: %w", err)
	}

	deadline := time.Now().Add(kexTimeout)
	busyWaits := 0
	for {
		_ = conn.SetReadDeadline(deadline)
		_, raw, err := conn.ReadMessage()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				// A machine on a reminal from before this handshake never
				// answers it, and that looks exactly like this.
				return fmt.Errorf("no answer from that machine — if its reminal is older than 3.15.6, update it there and try again")
			}
			return fmt.Errorf("handshake: %w", err)
		}
		var msg protocol.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		switch msg.Type {
		case protocol.TypeError:
			return relayError(msg.Error)
		case protocol.TypePakeBusy:
			// The relay is pacing PIN handshakes from this network: wait as
			// asked, then send the same handshake again.
			if msg.ExID != exIDHex {
				continue
			}
			wait := time.Duration(msg.RetryMS) * time.Millisecond
			if busyWaits >= 2 || wait > time.Minute {
				return fmt.Errorf("this machine is busy; try again in a few minutes")
			}
			busyWaits++
			if wait < time.Second {
				wait = time.Second
			}
			v.notify(fmt.Sprintf("This machine is busy. Trying again in %ds", int(wait.Seconds())))
			time.Sleep(wait)
			if err := v.writeMsg(conn, initMsg); err != nil {
				return fmt.Errorf("handshake: send: %w", err)
			}
			deadline = time.Now().Add(kexTimeout)
		case protocol.TypePakeResp:
			if msg.ExID != exIDHex {
				continue // another viewer's handshake
			}
			agentElem, err := base64.StdEncoding.DecodeString(msg.Data)
			if err != nil {
				return fmt.Errorf("handshake: bad agent element encoding")
			}
			wrapped, err := base64.StdEncoding.DecodeString(msg.Wrap)
			if err != nil {
				return fmt.Errorf("handshake: bad wrap encoding")
			}
			// The bound element answered, or the one as before: whichever
			// key unwraps the session key is the one the agent used.
			key, sessionKey, bound, err := pakeOpenEither(stF, st, agentElem, exID, wrapped)
			if err != nil {
				return err
			}
			box, err := crypto.NewBox(sessionKey)
			if err != nil {
				return fmt.Errorf("handshake: box: %w", err)
			}
			if err := v.acceptSeal(sessionKey, key, exID, msg.Seal, bound, "s:"+v.sessionID); err != nil {
				return err
			}
			v.box = box
			// Clear the deadline so runReader's own per-read deadline takes over.
			_ = conn.SetReadDeadline(time.Time{})
			return nil
		default:
			// TypeConnected / TypeAgentOnline / TypePing and the like can
			// arrive in this window; they are idempotent signals the setup
			// after the handshake re-derives, so dropping them here is safe.
		}
	}
}

// negotiateSessionKeyOwner runs the PIN-free (owner) handshake: this device
// proves its enrolled owner key, verifies the machine's identity against the key
// it pinned on first connect (trust-on-first-use), and receives the session key.
// See internal/crypto/owner.go.
func (v *Viewer) negotiateSessionKeyOwner(conn *websocket.Conn) error {
	deviceKey, err := loadOrCreateDeviceKey()
	if err != nil {
		return fmt.Errorf("owner: device key: %w", err)
	}
	devicePub := deviceKey.Public().(ed25519.PublicKey)
	eph, err := crypto.NewEphemeralKey()
	if err != nil {
		return fmt.Errorf("owner: keygen: %w", err)
	}
	exIDHex, exID, err := crypto.NewExID()
	if err != nil {
		return fmt.Errorf("owner: ex_id: %w", err)
	}
	viewerEph := eph.PublicKey().Bytes()
	// Signed twice: the transcript as before (an agent from before the
	// sealed-frames binding checks that one) and the one naming sealed frames.
	deviceSig := crypto.SignOwner(deviceKey, crypto.OwnerClientTranscript(v.sessionID, viewerEph, devicePub))
	framesSig := crypto.SignOwner(deviceKey, crypto.OwnerClientTranscriptFor(v.sessionID, viewerEph, devicePub, true))
	v.resetSeal()
	if err := v.writeMsg(conn, protocol.Message{
		Type:      protocol.TypeOwnerInit,
		ExID:      exIDHex,
		Data:      base64.StdEncoding.EncodeToString(viewerEph),
		DevicePub: base64.StdEncoding.EncodeToString(devicePub),
		DeviceSig: base64.StdEncoding.EncodeToString(deviceSig),
		FramesSig: base64.StdEncoding.EncodeToString(framesSig),
		Frames:    1,
	}); err != nil {
		return fmt.Errorf("owner: send: %w", err)
	}

	deadline := time.Now().Add(ownerKexTimeout)
	for {
		_ = conn.SetReadDeadline(deadline)
		_, raw, err := conn.ReadMessage()
		if err != nil {
			// No own_resp before the deadline: the agent silently refused an
			// unenrolled device, or it's offline. Report ErrNotOwner so the
			// caller can fall back to a PIN — as opposed to a hard refusal
			// below (bad machine signature / changed identity), which is a
			// security event that must surface, never downgrade to a PIN.
			return ErrNotOwner
		}
		var msg protocol.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		switch msg.Type {
		case protocol.TypeError:
			return relayError(msg.Error)
		case protocol.TypeOwnerResp:
			if msg.ExID != exIDHex {
				continue // another viewer's handshake
			}
			agentEph, err := base64.StdEncoding.DecodeString(msg.Data)
			if err != nil || len(agentEph) != crypto.PubKeyBytes {
				return fmt.Errorf("owner: bad agent key encoding")
			}
			machinePub, err := base64.StdEncoding.DecodeString(msg.MachinePub)
			if err != nil || len(machinePub) != ed25519.PublicKeySize {
				return fmt.Errorf("owner: bad machine key encoding")
			}
			machineSig, err := base64.StdEncoding.DecodeString(msg.MachineSig)
			if err != nil {
				return fmt.Errorf("owner: bad machine sig encoding")
			}
			// Mutual auth: the machine must sign the transcript binding both
			// ephemerals and both identities.
			//    Signed with the answer to the sealed-frames offer (bound), or
			//    over the transcript as before by an agent that predates it.
			bound, ok := ownerAnswerVerifies(v.sessionID, viewerEph, agentEph, devicePub, machinePub, machineSig, msg.Seal)
			if !ok {
				return fmt.Errorf("owner: machine signature invalid — refusing (possible relay tampering)")
			}
			if err := v.checkMachineIdentity(ed25519.PublicKey(machinePub)); err != nil {
				return err
			}
			// This device just proved it owns this machine, so note it (or refresh
			// LastSeen) for `reminal machines`. Best-effort — never fail an
			// authenticated connection over a bookkeeping write.
			_ = RecordOwnedMachine(machinePub)
			peerKey, err := crypto.PeerPublicKey(agentEph)
			if err != nil {
				return fmt.Errorf("owner: invalid agent key")
			}
			shared, err := eph.ECDH(peerKey)
			if err != nil {
				return fmt.Errorf("owner: ecdh: %w", err)
			}
			wrapped, err := base64.StdEncoding.DecodeString(msg.Wrap)
			if err != nil {
				return fmt.Errorf("owner: bad wrap encoding")
			}
			sessionKey, err := crypto.UnwrapSessionKey(shared, exID, wrapped)
			if err != nil {
				return fmt.Errorf("owner: session key unwrap failed")
			}
			box, err := crypto.NewBox(sessionKey)
			if err != nil {
				return fmt.Errorf("owner: box: %w", err)
			}
			if err := v.acceptSeal(sessionKey, shared, exID, msg.Seal, bound, "m:"+base64.StdEncoding.EncodeToString(machinePub)); err != nil {
				return err
			}
			v.box = box
			_ = conn.SetReadDeadline(time.Time{})
			return nil
		default:
		}
	}
}

func (v *Viewer) authenticate(conn *websocket.Conn) error {
	// The PIN is deliberately NOT sent to the relay — it authenticates
	// end-to-end via the EKE (negotiateSessionKey), so an untrusted relay never
	// sees it and can't MITM the handshake. The relay auths a viewer on the
	// session being live; a wrong PIN fails the EKE unwrap, which
	// negotiateSessionKey surfaces as a fatal "PIN mismatch".
	if err := v.writeMsg(conn, protocol.Message{Type: protocol.TypeAuth}); err != nil {
		return err
	}

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("auth: %w", err)
		}

		var msg protocol.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}

		switch msg.Type {
		case protocol.TypeError:
			return relayError(msg.Error)
		case protocol.TypeAuthOK:
			return nil
		}
	}
}

func (v *Viewer) runReader(conn *websocket.Conn, agentLive *atomic.Bool) (err error) {
	// This is the viewer's real agent-message loop and it runs in its own goroutine
	// (outside runConnection's recover), so a panic on a crafted agent message would
	// crash the viewer. Recover it into an error so runConnection reconnects.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("recovered from panic in viewer reader: %v", r)
		}
	}()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(readDeadline))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}

		var msg protocol.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		msg, ok, serr := v.admitIn(msg)
		if serr != nil {
			return serr
		}
		if !ok {
			continue
		}

		switch msg.Type {
		case protocol.TypeData:
			data, err := v.box.Decrypt(msg.Data)
			if err != nil {
				continue
			}
			// With multiple viewers, a late-joiner's resume request can
			// cause the agent to replay scrollback that we've already
			// seen. Skip anything with a seq <= our high-water mark.
			// Exception: if seq goes dramatically backward (or hits 1)
			// the source agent restarted in place and its seq counter
			// reset; reset our high-water mark so we don't silently
			// filter the new stream forever.
			if msg.Seq > 0 {
				for {
					cur := atomic.LoadUint64(&v.lastSeq)
					if msg.Seq == 1 || msg.Seq+32 < cur {
						// Restart-detected: reset and accept this msg.
						if atomic.CompareAndSwapUint64(&v.lastSeq, cur, msg.Seq) {
							break
						}
						continue
					}
					if msg.Seq <= cur {
						msg.Seq = 0 // signal "skip" below
						break
					}
					if atomic.CompareAndSwapUint64(&v.lastSeq, cur, msg.Seq) {
						break
					}
				}
				if msg.Seq == 0 {
					continue
				}
			}
			if _, err := os.Stdout.Write(data); err != nil {
				return err
			}
			atomic.AddUint64(&v.bytesReceived, uint64(len(data)))
		case protocol.TypeConnected, protocol.TypeAgentOnline:
			if !agentLive.Swap(true) {
				// Agent reattached. The new process image (after a
				// `reminal restart` hot-exec) keeps the session ID
				// and PIN but generates a fresh sessionKey — our
				// cached AES box is now decrypting against a dead
				// key, so every subsequent data frame fails silently
				// and the terminal appears frozen. Closing the WS
				// here makes runConnection's outer reconnect loop
				// dial a fresh socket, which re-runs the EKE and
				// picks up the new sessionKey transparently.
				v.notify("Agent reconnected — re-keying.")
				if n := atomic.SwapUint64(&v.droppedChunks, 0); n > 0 {
					v.notify(fmt.Sprintf("%d input chunk(s) dropped while the agent was offline — retype if needed.", n))
				}
				return nil
			}
			// Same-agent reattach (no offline→online edge): just
			// re-sync resume position + viewport.
			_ = v.sendResume(conn)
			v.sendResizeNow(conn)
		case protocol.TypeAgentOffline:
			if agentLive.Swap(false) {
				v.notify("This session’s machine is offline. Waiting…")
			}
		case protocol.TypeResize:
			// Agent telling us the PTY's effective size, OR sending a
			// (0,0) sentinel to ask us to re-publish our own size.
			// The latter happens when another viewer disconnects and
			// the agent needs the remaining viewers' dimensions to
			// decide whether to grow the PTY back.
			plaintext, err := v.box.Decrypt(msg.Data)
			if err != nil {
				continue
			}
			var rs protocol.Message
			if json.Unmarshal(plaintext, &rs) == nil && rs.Cols == 0 && rs.Rows == 0 {
				v.sendResizeNow(conn)
			}
			// Non-zero broadcasts of the agent's authoritative size
			// are informational for the Go viewer (it always renders
			// at the local terminal's actual cols/rows, which the
			// SIGWINCH handler keeps in sync); no action needed.
		case protocol.TypeClosed:
			text := msg.Error
			if text == "" {
				text = "session ended"
			}
			return &fatalErr{err: relayError(text)}
		case protocol.TypeError:
			return &fatalErr{err: relayError(msg.Error)}
		case protocol.TypePing:
			_ = v.writeMsg(conn, protocol.Message{Type: protocol.TypePong})
		case protocol.TypeDownload:
			plaintext, err := v.box.Decrypt(msg.Data)
			if err != nil {
				v.notify(fmt.Sprintf("download failed: decrypt: %v", err))
				continue
			}
			v.handleDownload(plaintext)
		case protocol.TypeNotify:
			plaintext, err := v.box.Decrypt(msg.Data)
			if err != nil {
				continue
			}
			var n struct {
				Message string `json:"message"`
			}
			if json.Unmarshal(plaintext, &n) == nil && n.Message != "" {
				// Bell + dim line so the user gets both an audible cue
				// and visible context. xterm.js and most terminals ring
				// the bell on \x07.
				v.notify(fmt.Sprintf("\x07notify: %s", n.Message))
			}
		}
	}
}

func (v *Viewer) sendResume(conn *websocket.Conn) error {
	return v.writeMsg(conn, protocol.Message{
		Type:    protocol.TypeResume,
		FromSeq: atomic.LoadUint64(&v.lastSeq),
	})
}

func (v *Viewer) sendResizeNow(conn *websocket.Conn) {
	cols, rows, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		return
	}
	enc, err := encryptResize(v.box, uint16(cols), uint16(rows), v.id)
	if err != nil {
		return
	}
	_ = v.writeMsg(conn, protocol.Message{Type: protocol.TypeResize, Data: enc})
}

func (v *Viewer) writeMsg(conn *websocket.Conn, msg protocol.Message) error {
	v.writeMu.Lock()
	defer v.writeMu.Unlock()
	data, err := v.sealOut(msg)
	if err != nil {
		return err
	}
	if data == nil {
		if data, err = json.Marshal(msg); err != nil {
			return err
		}
	}
	_ = conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
	return conn.WriteMessage(websocket.TextMessage, data)
}

// notify writes a one-line dim status to stderr. It uses \r and ANSI dim to
// minimize disruption to the live terminal output below.
// sayOutage tells the terminal why the relay can't be reached, once an
// outage: the retries after it are quiet, until it is back.
func (v *Viewer) sayOutage(text string) {
	if v.outageSaid {
		return
	}
	v.outageSaid = true
	v.notify(text)
}

func (v *Viewer) notify(text string) {
	fmt.Fprintf(os.Stderr, "\r\n\x1b[2m[reminal] %s\x1b[0m\r\n", text)
}

// pendingDownload buffers in-flight chunks for a single chunked download
// (a host `reminal send`). Reassembled once len(chunks) == total, or
// dropped if no chunk arrives within uploadStaleTimeout.
type pendingDownload struct {
	name       string
	total      int
	chunks     map[int][]byte
	bytes      int // running sum of decoded chunk bytes (bounds memory)
	staleTimer *time.Timer
}

// handleDownload decrypts a TypeDownload payload (already decrypted at the
// call site), parses it, and either writes a single-shot file straight to
// disk or routes a chunk into the pendingDownloads buffer. The chunked path
// mirrors the agent-side handleUpload semantics so files move both ways
// without surprises.
func (v *Viewer) handleDownload(plaintext []byte) {
	var payload struct {
		DownloadID string `json:"download_id"`
		Index      int    `json:"index"`
		Total      int    `json:"total"`
		Name       string `json:"name"`
		Content    string `json:"content"` // base64 of this chunk
		Size       int    `json:"size"`
	}
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		v.notify(fmt.Sprintf("download failed: parse: %v", err))
		return
	}
	if payload.Name == "" {
		v.notify("download failed: missing filename")
		return
	}
	safe := filepath.Base(payload.Name)
	// Base still yields "..", ".", "/", or "" for degenerate names; ".." makes
	// filepath.Join(dir, safe) resolve to dir's PARENT, letting a hostile host
	// steer the write above ~/Downloads/reminal-incoming. Reject them all.
	if safe == "." || safe == ".." || safe == "/" || safe == "" {
		v.notify("download failed: invalid filename")
		return
	}
	chunk, err := base64.StdEncoding.DecodeString(payload.Content)
	if err != nil {
		v.notify(fmt.Sprintf("download failed: bad base64: %v", err))
		return
	}

	// Single-shot path: legacy agents (no download_id) and small files
	// that fit in one chunk. Write immediately, bypassing the buffer.
	if payload.DownloadID == "" || payload.Total <= 1 {
		v.writeIncoming(safe, chunk)
		return
	}
	if payload.Total > maxUploadChunks {
		// A hostile host could send Total≈2e9 → make(map, Total) OOMs the viewer.
		v.notify(fmt.Sprintf("download failed: too many chunks (%d; max %d)", payload.Total, maxUploadChunks))
		return
	}
	if payload.Index < 0 || payload.Index >= payload.Total {
		v.notify(fmt.Sprintf("download failed: bad chunk index %d/%d", payload.Index, payload.Total))
		return
	}

	v.downloadsMu.Lock()
	dl, ok := v.pendingDownloads[payload.DownloadID]
	if !ok {
		dl = &pendingDownload{
			name:   safe,
			total:  payload.Total,
			chunks: make(map[int][]byte, payload.Total),
		}
		id := payload.DownloadID
		dl.staleTimer = time.AfterFunc(uploadStaleTimeout, func() {
			v.downloadsMu.Lock()
			stale, still := v.pendingDownloads[id]
			if still {
				delete(v.pendingDownloads, id)
			}
			v.downloadsMu.Unlock()
			if still {
				v.notify(fmt.Sprintf("download %q timed out after %s (%d/%d chunks)",
					stale.name, uploadStaleTimeout, len(stale.chunks), stale.total))
			}
		})
		v.pendingDownloads[payload.DownloadID] = dl
		v.notify(fmt.Sprintf("receiving %s (%d chunks)…", safe, payload.Total))
	}
	// Late chunks reset the stale timer. Duplicates are ignored.
	if _, dup := dl.chunks[payload.Index]; !dup {
		if dl.bytes+len(chunk) > downloadMaxBytes {
			dl.staleTimer.Stop()
			delete(v.pendingDownloads, payload.DownloadID)
			v.downloadsMu.Unlock()
			v.notify(fmt.Sprintf("download %q aborted: exceeds %s", dl.name, humanByteSize(downloadMaxBytes)))
			return
		}
		dl.chunks[payload.Index] = chunk
		dl.bytes += len(chunk)
	}
	dl.staleTimer.Reset(uploadStaleTimeout)
	complete := len(dl.chunks) == dl.total
	if complete {
		dl.staleTimer.Stop()
		delete(v.pendingDownloads, payload.DownloadID)
	}
	v.downloadsMu.Unlock()

	if !complete {
		return
	}

	// Assemble in index order.
	totalBytes := 0
	for _, c := range dl.chunks {
		totalBytes += len(c)
	}
	assembled := make([]byte, 0, totalBytes)
	for i := 0; i < dl.total; i++ {
		assembled = append(assembled, dl.chunks[i]...)
	}
	v.writeIncoming(dl.name, assembled)
}

// writeIncoming saves a fully-received download to ~/Downloads/reminal-incoming/,
// deduplicating the filename. Shared by the single-shot and chunked paths.
func (v *Viewer) writeIncoming(safe string, raw []byte) {
	home, err := os.UserHomeDir()
	if err != nil {
		v.notify(fmt.Sprintf("download failed: %v", err))
		return
	}
	dir := filepath.Join(home, "Downloads", "reminal-incoming")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		v.notify(fmt.Sprintf("download failed: mkdir: %v", err))
		return
	}
	path, err := writeUnique(filepath.Join(dir, safe), raw, 0o644)
	if err != nil {
		v.notify(fmt.Sprintf("download failed: write: %v", err))
		return
	}
	v.notify(fmt.Sprintf("downloaded %s (%d bytes)", path, len(raw)))
}

// printDisconnectSummary prints a one-line wrap-up on viewer exit. Skipped if
// we never actually connected (auth failure, network never came up) so a
// rapid-fail run doesn't pollute the user's terminal with bogus stats.
func (v *Viewer) printDisconnectSummary() {
	if v.connectTime.IsZero() {
		// Never actually connected (auth failure, network never came up,
		// or user Ctrl-]'d during the Connecting… line). Still acknowledge
		// the exit so the prompt doesn't appear out of nowhere.
		fmt.Fprint(os.Stderr, "\r\n\x1b[2m[reminal] Disconnected.\x1b[0m\r\n")
		return
	}
	dur := time.Since(v.connectTime).Round(time.Second)
	sent := humanBytes(atomic.LoadUint64(&v.bytesSent))
	recv := humanBytes(atomic.LoadUint64(&v.bytesReceived))
	fmt.Fprintf(os.Stderr, "\x1b[2m[reminal] Disconnected from %s after %v · sent %s · received %s\x1b[0m\r\n",
		v.sessionID, dur, sent, recv)
}

// humanBytes renders byte counts with three significant digits in the largest
// unit that still keeps the integer part to ≤4 digits: 999 B, 1.23 KB, 47 MB.
// Powers of 1024 (KiB-style) would be more accurate but most users read 1KB
// as 1000 bytes; matches `du -h` / `ls -h` convention.
func humanBytes(n uint64) string {
	const (
		kb = 1000
		mb = 1000 * kb
		gb = 1000 * mb
	)
	switch {
	case n < kb:
		return fmt.Sprintf("%d B", n)
	case n < mb:
		return fmt.Sprintf("%.2f KB", float64(n)/kb)
	case n < gb:
		return fmt.Sprintf("%.2f MB", float64(n)/mb)
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/gb)
	}
}

// asleepError is a session of this machine that sleeps (`reminal sleep`): not
// gone, it comes back on its own id and PIN when it is woken, and a terminal
// attached to it waits for that rather than giving up.
type asleepError struct{ id string }

func (e asleepError) Error() string {
	return "it is asleep · this reconnects when it wakes (reminal wake " + e.id + ")"
}

// wakingError is a handshake a session just woken did not answer yet: it is
// still starting.
type wakingError struct{}

func (wakingError) Error() string { return "it is waking up · reconnecting" }

// wakingGrace is how long after a terminal last saw its session asleep an
// unanswered handshake is taken as it still waking.
const wakingGrace = 2 * time.Minute

// asleepWait is how often a terminal waiting on a sleeping session looks
// again: often enough that a wake is followed at once.
const asleepWait = 2 * time.Second

// outageSay is what a terminal says while it cannot reach its session, and
// how long it waits before trying again. The session closing it with
// "asleep" (it is going to sleep) is said as asleep too.
func (v *Viewer) outageSay(err error, backoff time.Duration) (string, time.Duration) {
	var asleep asleepError
	var waking wakingError
	var closed *websocket.CloseError
	if errors.As(err, &waking) {
		return waking.Error(), min(backoff, asleepWait)
	}
	if errors.As(err, &closed) && closed.Text == "asleep" {
		asleep = asleepError{v.sessionID}
		err = asleep
	}
	if errors.As(err, &asleep) {
		return asleep.Error(), min(backoff, asleepWait)
	}
	return humanize(err) + " Retrying until it is back.", backoff
}
