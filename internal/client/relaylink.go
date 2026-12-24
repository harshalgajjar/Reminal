// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"reminal/internal/config"
	"reminal/internal/protocol"
)

// The relay link: how the agent knows its relay socket still carries, and
// what it does when it stops.
//
// A link can go dark without closing: a Wi-Fi handover, a NAT mapping gone, a
// path that drops everything. Nothing on the socket says so, and the read
// deadline (readDeadlineAgent) only ends it after a minute. So the agent pings
// the relay, which answers in place (the relay's runtime, without waking the
// session), and expects the answer within linkAnswerFloor or three round
// trips, whichever is longer, the round trip measured from those same pings.
//
// An answer that is late does not close the socket: the agent dials a second
// one alongside it and keeps the first. Whichever answers first is kept: the
// first socket's late answer drops the second, which never authenticated, so
// the relay and every viewer saw nothing. The second socket connecting first
// is authenticated, which is the reconnect the relay already knows (it
// replaces the first socket, and tells the viewers once that the agent is
// online); only then is the first socket closed, and the session goes on over
// the second through the same path as any reconnect (runConnection).
const (
	// linkPingIdle is how often an idle link is pinged: some 90 bytes each
	// way with TLS and WebSocket framing, a few bytes a second.
	linkPingIdle = 15 * time.Second
	// linkPingBusy: once something was written, a ping follows within this
	// long, so a link that goes dark while it is used is noticed in seconds.
	linkPingBusy = time.Second
	// linkPingSuspect is how often a link that has not answered is asked again
	// while the second socket is being dialled.
	linkPingSuspect = time.Second
	// linkAnswerFloor is the least time an answer is given, however short the
	// round trip; linkAnswerMax the most, under the read deadline.
	linkAnswerFloor = 3 * time.Second
	linkAnswerMax   = 30 * time.Second
	// linkRTTCap bounds one round-trip sample, so one stall cannot stretch the
	// wait past linkAnswerMax for long.
	linkRTTCap = 10 * time.Second
	// linkSwitchCalm: a switch less than this long after the last one doubles
	// the floor for the next (up to linkSwitchDampMax doublings), so a link
	// that is slow rather than dark is not switched again and again.
	linkSwitchCalm    = 2 * time.Minute
	linkSwitchDampMax = 3

	// relayConnectTimeout bounds one TCP connect to the relay; relayProbeEvery
	// is how often another is started while one is still waiting, up to
	// relayConnectTries in one dial. A link that comes back is then tried
	// within about a second, not after the next SYN retransmit.
	relayConnectTimeout = 4 * time.Second
	relayProbeEvery     = time.Second
	relayConnectTries   = 3
	// relayHandshakeTimeout bounds the TLS and WebSocket handshake of a dial,
	// and the relay's answer to the authentication after it.
	relayHandshakeTimeout = 15 * time.Second
	// While the relay cannot be reached at all, it is dialled again every
	// relayProbeEvery, every relayDownSlowProbe once that has gone on for
	// relayDownSlowAfter.
	relayDownSlowAfter = 2 * time.Minute
	relayDownSlowProbe = 5 * time.Second
)

var (
	pingFrame = []byte(`{"type":"ping"}`)
	pongFrame = []byte(`{"type":"pong"}`)
)

// relayUnreachedError is a dial that got no answer from the relay at all: no
// name, no route, no TCP connection, or one that ended before the relay
// answered (endedUnanswered). Nothing reached the relay, so trying again soon
// costs it nothing.
type relayUnreachedError struct{ err error }

func (e *relayUnreachedError) Error() string { return "dial relay: " + e.err.Error() }
func (e *relayUnreachedError) Unwrap() error { return e.err }

// dialRelay opens the agent's socket to the relay, not yet authenticated.
func (a *Agent) dialRelay(ctx context.Context) (*websocket.Conn, error) {
	netDial := a.relayNetDial
	if netDial == nil {
		netDial = staggeredDial
	}
	d := websocket.Dialer{
		Proxy:            http.ProxyFromEnvironment,
		HandshakeTimeout: relayHandshakeTimeout,
		TLSClientConfig:  a.relayTLS,
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := netDial(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return newSentConn(c), nil
		},
	}
	// answered: the relay's edge said something, its TLS handshake done or
	// (without TLS) the first byte of its answer read. A dial that ends after
	// that reached a relay, an overloaded one perhaps, and is backed off from.
	var answered atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err == nil {
				answered.Store(true)
			}
		},
		GotFirstResponseByte: func() { answered.Store(true) },
	})
	conn, resp, err := d.DialContext(ctx, config.SessionWS(a.sessionID, string(protocol.RoleAgent)), nil)
	if err == nil {
		return conn, nil
	}
	// Cloudflare throttles workers.dev WS upgrades aggressively and returns
	// 429 (a fresh HTML page, no Worker invocation at all). Surface that
	// distinctly so the user sees "throttled — back off 10 min" instead of
	// the misleading "session ended". Re-attempts at sub-minute cadence keep
	// the IP/domain on the bad list.
	if resp != nil && resp.StatusCode == 429 {
		return nil, &rateLimitedError{retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	if resp == nil && !answered.Load() && endedUnanswered(err) {
		return nil, &relayUnreachedError{err}
	}
	return nil, fmt.Errorf("dial relay: %w", err)
}

// endedUnanswered says a dial that got no answer (dialRelay's answered)
// failed in the transport: no TCP connection, or one that was reset, closed
// or timed out before the TLS handshake was done. macOS reports a connect
// its firewall dropped as connected, and the first write (the TLS hello)
// then finds it not connected: that too reached no relay. A TLS alert, or a
// certificate the agent refused, is an answer.
func endedUnanswered(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) {
		switch op.Op {
		case "dial", "read", "write":
			return true
		}
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)
}

// staggeredDial connects to addr, starting another attempt every
// relayProbeEvery while the earlier ones are still waiting (up to
// relayConnectTries), and keeps the first that connects. One attempt started
// while the link was dark resends its SYN only after one, then two, then four
// seconds; a fresh one goes out as soon as it is started.
func staggeredDial(ctx context.Context, network, addr string) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		c   net.Conn
		err error
	}
	out := make(chan result, relayConnectTries)
	start := func() {
		go func() {
			d := net.Dialer{Timeout: relayConnectTimeout}
			c, err := d.DialContext(ctx, network, addr)
			out <- result{c, err}
		}()
	}
	// What is still under way when this returns is closed as it comes.
	closeLate := func(n int) {
		go func() {
			for ; n > 0; n-- {
				if r := <-out; r.c != nil {
					_ = r.c.Close()
				}
			}
		}()
	}
	start()
	started, pending := 1, 1
	next := time.NewTimer(jittered(relayProbeEvery))
	defer next.Stop()
	for {
		select {
		case r := <-out:
			pending--
			if r.err == nil {
				closeLate(pending)
				return r.c, nil
			}
			// A failure that came at once (refused, no route, no name) is
			// the answer: another attempt now would only get it again.
			if pending == 0 {
				return nil, r.err
			}
		case <-next.C:
			if started < relayConnectTries {
				start()
				started++
				pending++
				next.Reset(jittered(relayProbeEvery))
			}
		case <-ctx.Done():
			closeLate(pending)
			return nil, ctx.Err()
		}
	}
}

// sentConn counts the bytes written on a relay socket's TCP connection
// (under TLS, so what TLS writes), for drained.
type sentConn struct {
	net.Conn
	tcp     *net.TCPConn
	written atomic.Uint64
}

func newSentConn(c net.Conn) net.Conn {
	tcp, ok := c.(*net.TCPConn)
	if !ok {
		return c
	}
	return &sentConn{Conn: c, tcp: tcp}
}

func (c *sentConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.written.Add(uint64(max(n, 0)))
	return n, err
}

// queuedOf is what the kernel still holds of what was written on c
// (sendQueued); the tests' dark link stands in for it.
var queuedOf = func(c *sentConn) (uint64, bool) { return sendQueued(c.tcp) }

// drained is how many of the bytes written have left the kernel's send
// buffer, so far: false where the kernel does not say (sendQueued).
func (c *sentConn) drained() (uint64, bool) {
	q, ok := queuedOf(c)
	if !ok {
		return 0, false
	}
	w := c.written.Load()
	if q > w {
		return 0, true
	}
	return w - q, true
}

// sentConnOf is the counted connection under ws, if it was dialled by
// dialRelay.
func sentConnOf(ws *websocket.Conn) *sentConn {
	if ws == nil {
		return nil
	}
	c := ws.NetConn()
	if t, ok := c.(*tls.Conn); ok {
		c = t.NetConn()
	}
	s, _ := c.(*sentConn)
	return s
}

// jittered is d give or take a fifth, so many agents that lost the same link
// do not come back in step.
func jittered(d time.Duration) time.Duration {
	return time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
}

// relayHandoff is a second socket that answered and is authenticated: the
// one the next runConnection goes on with, without a dial.
type relayHandoff struct {
	conn *websocket.Conn
	took time.Duration // its dial and authentication: a first round-trip guess
}

// handRelayOn leaves h for the next runConnection, while l is still the link
// runConnection serves; false once that connection has ended (endRelayLink):
// a later one would never take it.
func (a *Agent) handRelayOn(l *relayLink, h *relayHandoff) bool {
	a.relayNextMu.Lock()
	defer a.relayNextMu.Unlock()
	if a.relayLinkNow.Load() != l || a.relayNext != nil {
		return false
	}
	a.relayNext = h
	return true
}

// endRelayLink is runConnection done with l. A switch under way is waited
// for first: authenticating the second socket is what makes the relay tell
// the first it is replaced, and the first connection ending on that word is
// the switch going through, not an outage (switchTo).
// Decided under relayNextMu, as switchTo marks a switch: either the
// connection ends first, and the switch authenticates nothing, or the switch
// is marked first, and the end waits for it.
func (a *Agent) endRelayLink(l *relayLink) {
	a.relayNextMu.Lock()
	l.mu.Lock()
	switching := l.switching
	l.mu.Unlock()
	if switching == nil {
		a.relayLinkNow.CompareAndSwap(l, nil)
		a.relayNextMu.Unlock()
		return
	}
	a.relayNextMu.Unlock()
	<-switching
	a.relayNextMu.Lock()
	a.relayLinkNow.CompareAndSwap(l, nil)
	a.relayNextMu.Unlock()
}

// takeRelayNext is the socket a switch left, if any.
func (a *Agent) takeRelayNext() *relayHandoff {
	a.relayNextMu.Lock()
	defer a.relayNextMu.Unlock()
	h := a.relayNext
	a.relayNext = nil
	return h
}

// relayNextReady says a switch left a socket to go on with.
func (a *Agent) relayNextReady() bool {
	a.relayNextMu.Lock()
	defer a.relayNextMu.Unlock()
	return a.relayNext != nil
}

// dropRelayNext closes a socket a switch left that will not be used (the
// session ended or was paused), saying why as runConnection's own would.
func (a *Agent) dropRelayNext(why string) {
	if h := a.takeRelayNext(); h != nil {
		closeRelayConn(h.conn, why)
	}
}

// relayLink watches one authenticated relay socket (see the top of this file).
type relayLink struct {
	a    *Agent
	conn *websocket.Conn
	poke chan struct{} // the watcher looks again: a write, or an answer
	ping chan struct{} // the pinger's next ping

	mu       sync.Mutex
	rtt      time.Duration // smoothed round trip; 0 before any sample
	seed     time.Duration // before a sample: the socket's dial and authentication
	floor    time.Duration // linkAnswerFloor, doubled after recent switches
	pings    int           // pings asked for and not answered
	askedAt  time.Time     // when the oldest unanswered ping was asked for
	lastPing time.Time     // when the newest ping was asked for
	wroteAt  time.Time     // the last frame written, pings aside
	answerAt time.Time     // the last answer
	sent     int           // frames written since the last answer
	// switching is closed when a switch under way is decided (switchTo).
	switching chan struct{}

	// recent are the last linkRecentKeep samples, oldest first: their
	// median is this computer's round trip to the relay, as a viewer is
	// told it (recentMillis).
	recent []time.Duration

	// The wait for an answer counts only time spent waiting on the relay
	// (overdue): from when the ping was written (pingOut), and started again
	// while the link is moving (bytes leaving the send buffer, or a write
	// that had to wait for it to drain). Late is no answer and no drain.
	// (The reader never waits on the terminal: what it reads is typed by the
	// typist, termtypist.go.)
	waitFrom time.Time // when the wait last (re)started
	pingOut  bool      // the oldest unanswered ping has been written
	clean    bool      // the wait ran undisturbed: its answer is a round-trip sample
	// sentTCP counts what the socket's TCP connection drained (nil when not
	// dialled by dialRelay); drainFrom is its count at waitFrom. Bytes
	// leaving the send buffer while an answer is awaited are the link
	// moving: the answer may be queued behind them (overdue).
	sentTCP   *sentConn
	drainFrom uint64
}

func (a *Agent) newRelayLink(conn *websocket.Conn, seed time.Duration) *relayLink {
	floor := linkAnswerFloor
	if time.Since(time.Unix(0, a.relaySwitchAt.Load())) < linkSwitchCalm {
		floor <<= a.relayDamp.Load()
	}
	now := time.Now()
	return &relayLink{a: a, conn: conn, seed: seed, floor: floor, answerAt: now, sentTCP: sentConnOf(conn),
		poke: make(chan struct{}, 1), ping: make(chan struct{}, 1)}
}

// relayLinkFor is the link watching conn, if it is the relay socket.
func (a *Agent) relayLinkFor(conn *websocket.Conn) *relayLink {
	if l := a.relayLinkNow.Load(); l != nil && l.conn == conn {
		return l
	}
	return nil
}

func (l *relayLink) nudge() {
	select {
	case l.poke <- struct{}{}:
	default:
	}
}

// linkDrainWait: a write that took this long waited for the send buffer to
// drain; its end is the relay taking what was sent (the link moving).
const linkDrainWait = 20 * time.Millisecond

// restartWait starts the wait for an answer again, from now. l.mu held.
func (l *relayLink) restartWait(now time.Time) {
	l.waitFrom = now
	if l.sentTCP != nil {
		l.drainFrom, _ = l.sentTCP.drained()
	}
}

// wrote is told of every frame written on the socket (writeRaw), and how
// long the write took.
func (l *relayLink) wrote(data []byte, took time.Duration) {
	now := time.Now()
	l.mu.Lock()
	if bytes.Equal(data, pingFrame) {
		// The ping out: the wait for its answer starts now. Before, it may
		// have waited for its turn behind what was being written.
		if l.pings > 0 && !l.pingOut {
			l.pingOut = true
			l.clean = took < linkDrainWait
			l.restartWait(now)
		}
		l.mu.Unlock()
		return
	}
	l.wroteAt = now
	l.sent++
	if l.pings > 0 && took >= linkDrainWait {
		// Written once the buffer drained: the link is moving, and an
		// answer queued behind what drained is not late yet.
		l.clean = false
		l.restartWait(now)
	}
	idle := l.pings == 0
	l.mu.Unlock()
	if idle {
		l.nudge()
	}
}

// heard is told of every frame read on the socket (runReader). Only the
// answer to a ping says the relay got what was written: anything else may
// have left the relay before the ping reached it.
func (l *relayLink) heard(raw []byte) {
	if !bytes.Equal(raw, pongFrame) {
		return
	}
	now := time.Now()
	l.mu.Lock()
	if l.pings == 0 {
		l.mu.Unlock()
		return
	}
	if l.pings == 1 && l.pingOut && l.clean {
		l.sample(now.Sub(l.waitFrom))
	}
	l.pings = 0
	l.answerAt = now
	l.sent = 0
	l.mu.Unlock()
	l.nudge()
}

// overdue says whether the answer to the oldest ping is late: it has been
// waited for, on the relay, past answerWithin. A ping not yet written, with
// nothing written since it was asked for, is waited for from when it was
// asked: a write stuck that long is the link not moving. Else how long
// until it could be.
func (l *relayLink) overdue(now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pings == 0 {
		return false, linkPingIdle
	}
	within := l.answerWithin()
	from := l.waitFrom
	if !l.pingOut && l.wroteAt.After(from) {
		from = l.wroteAt
	}
	waited := now.Sub(from)
	if waited < within {
		return false, within - waited
	}
	// The wait is up: late, unless the send buffer drained meanwhile (the
	// relay taking what was sent before the ping, the answer behind it).
	if l.sentTCP != nil {
		if d, ok := l.sentTCP.drained(); ok && d > l.drainFrom {
			l.clean = false
			l.restartWait(now)
			return false, within
		}
	}
	return true, 0
}

// sample folds one round trip into the smoothed one (TCP's 1/8). l.mu held.
func (l *relayLink) sample(d time.Duration) {
	d = min(max(d, time.Millisecond), linkRTTCap)
	l.recent = append(l.recent, d)
	if len(l.recent) > linkRecentKeep {
		l.recent = l.recent[len(l.recent)-linkRecentKeep:]
	}
	if l.rtt == 0 {
		l.rtt = d
		return
	}
	l.rtt += (d - l.rtt) / 8
}

// linkRecentKeep is how many of the link's last round trips its median
// (recentMillis) is taken over.
const linkRecentKeep = 5

// recentMillis is the median of the link's last round trips, in whole ms
// (at least 1): this computer's own round trip to the relay. 0 before any
// was measured. Measured by the pings that watch the link (run), so it
// costs nothing more on the socket.
func (l *relayLink) recentMillis() int64 {
	l.mu.Lock()
	s := slices.Clone(l.recent)
	l.mu.Unlock()
	if len(s) == 0 {
		return 0
	}
	slices.Sort(s)
	m := s[len(s)/2]
	if len(s)%2 == 0 {
		m = (s[len(s)/2-1] + m) / 2
	}
	return max(m.Round(time.Millisecond).Milliseconds(), 1)
}

// answerWithin is how long a ping is given: three round trips, never less
// than the floor nor more than linkAnswerMax. l.mu held.
func (l *relayLink) answerWithin() time.Duration {
	rtt := l.rtt
	if rtt == 0 {
		rtt = l.seed
	}
	return min(max(3*rtt, l.floor), linkAnswerMax)
}

func (l *relayLink) askPing(now time.Time) {
	l.mu.Lock()
	if l.pings == 0 {
		l.askedAt = now
		l.pingOut = false
		l.clean = true
		l.restartWait(now)
	}
	l.pings++
	l.lastPing = now
	l.mu.Unlock()
	select {
	case l.ping <- struct{}{}:
	default: // one still waiting to be written: it answers for both
	}
}

// pinger writes the pings, apart from the watcher: a write can wait behind a
// full send buffer, and the watcher must not wait with it.
func (l *relayLink) pinger(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-l.ping:
			if err := l.a.writeMsg(l.conn, protocol.Message{Type: protocol.TypePing}); err != nil {
				return
			}
		}
	}
}

// relayHedge is a second socket being dialled while the first is not answering.
type relayHedge struct {
	cancel context.CancelFunc
	won    chan relayHandoff
	began  time.Time
}

func (l *relayLink) startHedge() *relayHedge {
	ctx, cancel := context.WithCancel(context.Background())
	h := &relayHedge{cancel: cancel, won: make(chan relayHandoff), began: time.Now()}
	go func() {
		wait := relayProbeEvery
		for {
			t0 := time.Now()
			c, err := l.a.dialRelay(ctx)
			if err == nil {
				select {
				case h.won <- relayHandoff{conn: c, took: time.Since(t0)}:
				case <-ctx.Done():
					_ = c.Close()
				}
				return
			}
			var rl *rateLimitedError
			if errors.As(err, &rl) {
				return // throttled: the first socket stays, and the reconnect loop waits it out
			}
			var down *relayUnreachedError
			if errors.As(err, &down) {
				wait = relayProbeEvery // nothing reached the relay: soon again
			} else {
				wait = min(2*wait, maxBackoff) // the relay answered, and refused: back off
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(jittered(wait)):
			}
		}
	}()
	return h
}

// run watches the link until stop closes, or it has switched to a second
// socket (handed on, the first closed).
func (l *relayLink) run(stop <-chan struct{}) {
	go l.pinger(stop)
	l.askPing(time.Now()) // a first answer measures the path at once
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	var h *relayHedge
	defer func() {
		if h != nil {
			h.cancel()
		}
	}()
	for {
		now := time.Now()
		l.mu.Lock()
		pings, asked, last, wrote, within, rtt := l.pings, l.askedAt, l.lastPing, l.wroteAt, l.answerWithin(), l.rtt
		l.mu.Unlock()
		var next time.Time
		var left time.Duration // until the answer could be late
		switch {
		case pings == 0:
			if h != nil {
				h.cancel()
				linkDebug("the link answered after %s; the second socket is dropped", now.Sub(asked).Round(time.Millisecond))
				h = nil
			}
			next = last.Add(linkPingIdle)
			if wrote.After(last) {
				next = minTime(next, maxTime(wrote, last.Add(linkPingBusy)))
			}
		case h == nil:
			var late bool
			if late, left = l.overdue(now); late {
				linkDebug("no answer in %s (round trip %s); dialling a second socket", within, rtt.Round(time.Millisecond))
				h = l.startHedge()
				continue
			}
		default:
			next = last.Add(linkPingSuspect)
		}
		if !next.IsZero() && !now.Before(next) {
			l.askPing(now)
			continue
		}
		wait := left
		if !next.IsZero() {
			wait = next.Sub(now)
		}
		timer.Reset(wait)
		var won chan relayHandoff
		if h != nil {
			won = h.won
		}
		select {
		case <-stop:
			return
		case <-l.poke:
		case <-timer.C:
		case c := <-won:
			if l.switchTo(c, h) {
				return
			}
			h.cancel()
			h = l.startHedge()
		}
	}
}

// switchTo authenticates the second socket, hands it on, and closes the
// first. False when it did not authenticate: the first socket stays.
func (l *relayLink) switchTo(c relayHandoff, h *relayHedge) bool {
	// Marked before authenticating: from then on the relay may tell the
	// first socket it is replaced, and its connection ending must wait for
	// the hand-on (endRelayLink). A connection already ended authenticates
	// nothing here: the second socket is closed as it is, and the reconnect
	// loop dials and authenticates once, as after any end.
	l.a.relayNextMu.Lock()
	if l.a.relayLinkNow.Load() != l {
		l.a.relayNextMu.Unlock()
		_ = c.conn.Close()
		return true
	}
	done := make(chan struct{})
	l.mu.Lock()
	l.switching = done
	l.mu.Unlock()
	l.a.relayNextMu.Unlock()
	defer close(done)
	t0 := time.Now()
	if err := l.a.authenticate(c.conn); err != nil {
		_ = c.conn.Close()
		linkDebug("the second socket did not authenticate (%v); the first stays", err)
		return false
	}
	c.took += time.Since(t0)
	l.mu.Lock()
	sent, quiet := l.sent, time.Since(l.answerAt)
	l.mu.Unlock()
	if !l.a.handRelayOn(l, &c) {
		// The connection ended meanwhile (the session, or the first socket
		// on its own): the reconnect loop dials its own.
		_ = c.conn.Close()
		return true
	}
	l.a.noteRelaySwitch()
	linkDebug("switched to the second socket, %s after the last answer (%s after it was dialled); %d frames went out on the first since that answer",
		quiet.Round(time.Millisecond), time.Since(h.began).Round(time.Millisecond), sent)
	_ = l.conn.Close()
	return true
}

// noteRelaySwitch counts a switch for the next link's floor (newRelayLink).
func (a *Agent) noteRelaySwitch() {
	now := time.Now()
	if now.Sub(time.Unix(0, a.relaySwitchAt.Swap(now.UnixNano()))) < linkSwitchCalm {
		if a.relayDamp.Load() < linkSwitchDampMax {
			a.relayDamp.Add(1)
		}
		return
	}
	a.relayDamp.Store(0)
}

// relayWait is how long serveRelay waits after a try that ended with err,
// and the backoff after it. A dial that reached nothing is tried again every
// relayProbeEvery (relayDownSlowProbe once the outage is relayDownSlowAfter
// old), and leaves the backoff as it was: it cost the relay nothing, and a
// backoff grown while the link was dark is a wait after it is back.
func relayWait(err error, backoff time.Duration, downSince *time.Time) (wait, nextBackoff time.Duration) {
	var down *relayUnreachedError
	if errors.As(err, &down) {
		if downSince.IsZero() {
			*downSince = time.Now()
		}
		wait = relayProbeEvery
		if time.Since(*downSince) > relayDownSlowAfter {
			wait = relayDownSlowProbe
		}
		return jittered(wait), backoff
	}
	*downSince = time.Time{}
	return backoff, min(2*backoff, maxBackoff)
}

func linkDebug(format string, args ...any) {
	if os.Getenv("REMINAL_DEBUG") == "1" {
		agentNotify("  reminal: relay link: "+format+"\n", args...)
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
