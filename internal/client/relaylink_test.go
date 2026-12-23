// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"reminal/internal/protocol"
)

// fakeRelay stands in for the relay the agent dials, as the session's room
// does it: a ping is answered in place, authenticated or not; an agent socket
// that authenticates replaces the one before it (told it is superseded), and
// the viewers are told the agent is online when it is a replacement; an
// authenticated agent socket that ends with none to replace it is what tells
// them it is offline. A socket can be made silent: nothing is read from it
// (its small receive window soon closes, so nothing sent is acknowledged)
// and nothing is answered or written on it, the connection left open: a link
// gone dark. Made silent no more, it reads on from where it stopped.
type fakeRelay struct {
	t    *testing.T
	srv  *http.Server
	addr string

	mu      sync.Mutex
	ln      net.Listener
	socks   []*fakeSock
	authed  []*fakeSock
	online  int // agent_online the viewers were told: a replacement authenticated
	offline int // agent_offline: an authenticated socket went, none replacing it
	rtt     time.Duration
	hold    chan struct{} // set: a socket after the first waits on it before its upgrade
	held    chan struct{} // a held upgrade arrived
	newAuth chan *fakeSock
	closed  chan struct{} // the test is over: a silent socket stops waiting

	// authDelay holds auth_ok back after the socket replaced is told so, as
	// the room's storage writes between the two can.
	authDelay time.Duration
}

type fakeSock struct {
	r          *fakeRelay
	c          *websocket.Conn
	silent     atomic.Bool
	slowRead   atomic.Int64 // nanoseconds it waits after each frame read: a relay slow to take what it is sent
	authed     atomic.Bool
	superseded atomic.Bool
	authAt     atomic.Int64
	endAt      atomic.Int64
	ended      chan struct{}
	in         chan protocol.Message // what it was sent after authenticating, pings aside
	out        chan timedFrame
}

type timedFrame struct {
	at    time.Time
	data  []byte
	close int // a close frame with this code, instead of data
}

func newFakeRelay(t *testing.T) *fakeRelay {
	t.Helper()
	ln, err := fakeRelayListen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRelay{t: t, ln: ln, addr: ln.Addr().String(), held: make(chan struct{}, 4), newAuth: make(chan *fakeSock, 16), closed: make(chan struct{})}
	r.srv = &http.Server{Handler: http.HandlerFunc(r.serve)}
	go func() { _ = r.srv.Serve(ln) }()
	t.Setenv("REMINAL_RELAY", "ws://"+r.addr+"/ws")
	t.Cleanup(func() {
		close(r.closed)
		_ = r.srv.Close()
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, s := range r.socks {
			_ = s.c.Close()
		}
	})
	return r
}

func (r *fakeRelay) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	hold, n := r.hold, len(r.socks)
	r.mu.Unlock()
	if hold != nil && n > 0 {
		r.held <- struct{}{}
		<-hold
	}
	c, err := (&websocket.Upgrader{}).Upgrade(w, req, nil)
	if err != nil {
		return
	}
	s := &fakeSock{r: r, c: c, ended: make(chan struct{}), in: make(chan protocol.Message, 8192), out: make(chan timedFrame, 1024)}
	r.mu.Lock()
	r.socks = append(r.socks, s)
	r.mu.Unlock()
	go s.writer()
	defer func() {
		s.endAt.Store(time.Now().UnixNano())
		close(s.ended)
		r.mu.Lock()
		if s.authed.Load() && !s.superseded.Load() {
			r.offline++
		}
		r.mu.Unlock()
		_ = c.Close()
	}()
	for {
		for s.silent.Load() { // nothing read, nothing acknowledged
			select {
			case <-r.closed:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
		_, raw, err := c.ReadMessage()
		if err != nil {
			return
		}
		if d := s.slowRead.Load(); d > 0 {
			time.Sleep(time.Duration(d))
		}
		if s.silent.Load() {
			continue
		}
		var m protocol.Message
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		switch {
		case m.Type == protocol.TypePing:
			s.send([]byte(`{"type":"pong"}`))
		case m.Type == protocol.TypeAuth:
			r.auth(s)
		case s.authed.Load():
			select {
			case s.in <- m:
			default:
			}
		}
	}
}

func (r *fakeRelay) auth(s *fakeSock) {
	r.mu.Lock()
	var prior []*fakeSock
	for _, p := range r.authed {
		if !p.superseded.Load() {
			prior = append(prior, p)
		}
	}
	if len(r.authed) > 0 {
		r.online++
	}
	r.authed = append(r.authed, s)
	delay := r.authDelay
	r.mu.Unlock()
	s.authAt.Store(time.Now().UnixNano())
	s.authed.Store(true)
	// As the room does it: the socket replaced is told and closed, then the
	// new one is answered.
	for _, p := range prior {
		p.superseded.Store(true)
		p.send([]byte(`{"type":"error","error":"superseded by a fresh agent connection"}`))
		p.sendClose(4000)
	}
	s.sendIn(delay, []byte(`{"type":"auth_ok"}`))
	r.newAuth <- s
}

func (s *fakeSock) send(data []byte) { s.sendIn(0, data) }

// sendIn sends data after the round trip and d more; what is sent after it
// waits behind it.
func (s *fakeSock) sendIn(d time.Duration, data []byte) {
	s.r.mu.Lock()
	rtt := s.r.rtt
	s.r.mu.Unlock()
	select {
	case s.out <- timedFrame{at: time.Now().Add(rtt + d), data: data}:
	default:
	}
}

func (s *fakeSock) sendClose(code int) {
	select {
	case s.out <- timedFrame{at: time.Now(), close: code}:
	default:
	}
}

// writer writes what the socket is to send, each at its time and in order;
// while it is silent, held (a stalled link's segments, sent when it moves).
func (s *fakeSock) writer() {
	for {
		select {
		case <-s.ended:
			return
		case f := <-s.out:
			time.Sleep(time.Until(f.at))
			for s.silent.Load() {
				select {
				case <-s.ended:
					return
				case <-s.r.closed:
					return
				case <-time.After(10 * time.Millisecond):
				}
			}
			if f.close != 0 {
				_ = s.c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(f.close, "superseded"), time.Now().Add(time.Second))
				continue
			}
			_ = s.c.WriteMessage(websocket.TextMessage, f.data)
		}
	}
}

// asViewer sends what the relay would carry from a viewer.
func (s *fakeSock) asViewer(t *testing.T, m protocol.Message) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	s.send(raw)
}

// down takes the relay off the network: its sockets closed, new ones refused.
func (r *fakeRelay) down() {
	r.mu.Lock()
	defer r.mu.Unlock()
	_ = r.ln.Close()
	for _, s := range r.socks {
		_ = s.c.Close()
	}
}

// up puts it back on the same address.
func (r *fakeRelay) up(t *testing.T) {
	t.Helper()
	ln, err := fakeRelayListen(r.addr)
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.ln = ln
	r.mu.Unlock()
	go func() { _ = r.srv.Serve(ln) }()
}

func (r *fakeRelay) nextAuth(t *testing.T, within time.Duration, what string) *fakeSock {
	t.Helper()
	select {
	case s := <-r.newAuth:
		return s
	case <-time.After(within):
		t.Fatalf("%s: no agent socket authenticated within %s", what, within)
		return nil
	}
}

func (r *fakeRelay) counts() (socks, authed, online, offline int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.socks), len(r.authed), r.online, r.offline
}

func stamp(n *atomic.Int64) time.Time { return time.Unix(0, n.Load()) }

// relayAgent is a session agent with a screen and output, served to the fake
// relay by the real reconnect loop (serveRelay) until the test ends.
func relayAgent(t *testing.T) *Agent {
	t.Helper()
	a := colouredSession(t, 5, 1<<20)
	a.sessionID = "LINKTEST"
	a.token = "link-test-token"
	shellExit := make(chan struct{})
	done := make(chan struct{})
	go func() { _ = a.serveRelay(shellExit); close(done) }()
	t.Cleanup(func() {
		close(shellExit)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the agent's reconnect loop did not end with the session")
		}
	})
	return a
}

// typing keeps the session writing a numbered line every few milliseconds,
// until the test ends: a link in use.
func typing(t *testing.T, a *Agent) {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				a.record([]byte(fmt.Sprintf("tick %d\r\n", i)))
			}
		}
	}()
	t.Cleanup(func() { close(stop); <-done })
}

// watching makes s the relay socket of a viewer that has drawn through from:
// the agent sends it what comes after.
func watching(t *testing.T, a *Agent, s *fakeSock, from uint64) {
	t.Helper()
	s.asViewer(t, protocol.Message{Type: protocol.TypeResume, FromSeq: from, Viewer: "v-link"})
}

// darkLink is a link darken made dark: while its relay socket is silent,
// what the agent wrote on it since is still held in the kernel.
type darkLink struct {
	s    *fakeSock
	from uint64 // written when it went dark
}

// darkLinks: *sentConn -> *darkLink.
var darkLinks sync.Map

// A dark link's kernel holds all that was written on it since it went dark,
// as when the path drops it. A small window is not enough for that: macOS
// grows a receive buffer set small, and takes on what is not read.
func init() {
	kernel := queuedOf
	queuedOf = func(c *sentConn) (uint64, bool) {
		q, ok := kernel(c)
		v, dark := darkLinks.Load(c)
		if !ok || !dark || !v.(*darkLink).s.silent.Load() {
			return q, ok
		}
		return max(q, c.written.Load()-v.(*darkLink).from), true
	}
}

// darken makes s a link gone dark for a, which is writing to it: nothing
// read, nothing answered, and from then on nothing sent leaves the agent's
// kernel (as on a dark link, from its first moment). Two bursts: the relay's
// reader, waiting in a read as it goes silent, takes the first whole.
func darken(a *Agent, s *fakeSock) {
	l := a.relayLinkNow.Load()
	if l == nil || l.sentTCP == nil {
		s.r.t.Fatal("darken: the agent has no counted relay socket")
	}
	darkLinks.Store(l.sentTCP, &darkLink{s: s, from: l.sentTCP.written.Load()})
	s.silent.Store(true)
	burst := []byte(strings.Repeat("dark ", 3200) + "\r\n")
	a.record(burst)
	time.Sleep(50 * time.Millisecond)
	a.record(burst)
}

// outputSeqs drains the output frames s has been given so far.
func outputSeqs(s *fakeSock) []uint64 {
	var seqs []uint64
	for {
		select {
		case m := <-s.in:
			if m.Type == protocol.TypeData && m.Seq > 0 {
				seqs = append(seqs, m.Seq)
			}
		default:
			return seqs
		}
	}
}

// A link that goes dark without closing (nothing answered, nothing closed)
// while it is in use is noticed in seconds: within linkPingBusy and the
// answer floor, a second socket is dialled and authenticated, and the dark
// one is closed only after that. The viewers are told once that the agent is
// online (the replacement) and never that it went offline. Before, nothing
// was noticed until the read deadline, a minute on.
func TestADarkRelayLinkIsReplacedInSeconds(t *testing.T) {
	r := newFakeRelay(t)
	a := relayAgent(t)
	first := r.nextAuth(t, 5*time.Second, "the first connection")
	watching(t, a, first, a.buf.LatestSeq())
	typing(t, a)
	time.Sleep(1500 * time.Millisecond) // answered pings: the round trip is known

	dark := time.Now()
	darken(a, first)
	second := r.nextAuth(t, 8*time.Second, "after the link went dark")
	took := stamp(&second.authAt).Sub(dark)
	if took > 5500*time.Millisecond {
		t.Errorf("the second socket authenticated %s after the link went dark; want within a busy ping, the 3 s floor and a dial", took)
	}
	// The dark socket's relay reads again: the agent has closed it.
	first.silent.Store(false)
	select {
	case <-first.ended:
	case <-time.After(3 * time.Second):
		t.Error("the dark socket was kept after the switch")
	}
	if _, authed, online, offline := r.counts(); authed != 2 || online != 1 || offline != 0 {
		t.Errorf("%d sockets authenticated, the viewers told online %d times and offline %d times; want 2, 1 and 0", authed, online, offline)
	}
}

// A link that stalls (nothing moves) long enough to be switched, and moves
// again just as the second socket authenticates: the relay's word to it that
// it is replaced (sent before the second socket is answered) reaches it and
// ends its connection while the switch is still under way. The switch goes on: the second socket is kept and served, with
// no outage said, no third socket, and the viewers told online once. Before,
// the reconnect loop took the first connection's end for an outage, the
// switch found its connection gone and closed the second socket, and a third
// was dialled a second later: online told twice, and what the viewers had
// sent on the second socket never read.
func TestASwitchGoesOnWhenTheOldSocketIsToldFirst(t *testing.T) {
	r := newFakeRelay(t)
	r.mu.Lock()
	r.authDelay = 300 * time.Millisecond
	r.mu.Unlock()
	a := relayAgent(t)
	first := r.nextAuth(t, 5*time.Second, "the first connection")
	watching(t, a, first, a.buf.LatestSeq())
	typing(t, a)
	time.Sleep(1500 * time.Millisecond)

	darken(a, first)
	second := r.nextAuth(t, 8*time.Second, "after the link stalled")
	first.silent.Store(false) // moving again: what it held, the word it is replaced among it, goes
	watching(t, a, second, a.buf.LatestSeq())
	time.Sleep(3 * time.Second)
	select {
	case <-second.ended:
		t.Error("the second socket was closed after it authenticated")
	default:
	}
	if socks, authed, online, offline := r.counts(); socks != 2 || authed != 2 || online != 1 || offline != 0 {
		t.Errorf("%d sockets dialled, %d authenticated, online told %d times, offline %d; want 2, 2, 1, 0", socks, authed, online, offline)
	}
	if len(outputSeqs(second)) == 0 {
		t.Error("no output on the second socket: it is not the one served")
	}
}

// A relay that cannot be reached for a while (every dial refused) is
// reconnected to within about a second of being back: dials that failed while
// it was away leave no long wait behind them. Before, the backoff had doubled
// to eight seconds by then.
func TestARelayBackAfterAnOutageIsReconnectedAtOnce(t *testing.T) {
	r := newFakeRelay(t)
	relayAgent(t)
	r.nextAuth(t, 5*time.Second, "the first connection")
	r.down()
	time.Sleep(8 * time.Second)
	back := time.Now()
	r.up(t)
	s := r.nextAuth(t, 10*time.Second, "after the relay came back")
	if late := stamp(&s.authAt).Sub(back); late > 2*time.Second {
		t.Errorf("reconnected %s after the relay was back; want within about a second", late)
	}
}

// A healthy link with a long round trip (300 ms, every answer that late) and
// output going out is never taken for dark: one socket, from start to end.
func TestASlowHealthyRelayLinkIsKept(t *testing.T) {
	r := newFakeRelay(t)
	r.mu.Lock()
	r.rtt = 300 * time.Millisecond
	r.mu.Unlock()
	a := relayAgent(t)
	first := r.nextAuth(t, 5*time.Second, "the first connection")
	watching(t, a, first, a.buf.LatestSeq())
	typing(t, a)
	time.Sleep(8 * time.Second)
	if socks, authed, online, offline := r.counts(); socks != 1 || authed != 1 || online != 0 || offline != 0 {
		t.Errorf("%d sockets dialled, %d authenticated, online told %d times, offline %d; want one socket throughout", socks, authed, online, offline)
	}
	if got := len(outputSeqs(first)); got < 100 {
		t.Errorf("only %d output frames came over the slow link", got)
	}
}

// A relay slow to take what it is sent, under a flood of output: the send
// buffers fill, and a ping waits behind megabytes before the relay reads it,
// its answer seconds late. The link is moving all the while (each write that
// had to wait is the relay taking more), so it is never taken for dark: one
// socket throughout. Before, the late answer started a switch, and the next
// one again.
func TestARelaySlowToReadIsNotTakenForDark(t *testing.T) {
	r := newFakeRelay(t)
	a := relayAgent(t)
	first := r.nextAuth(t, 5*time.Second, "the first connection")
	watching(t, a, first, a.buf.LatestSeq())
	time.Sleep(1500 * time.Millisecond) // answered pings: the round trip is known
	first.slowRead.Store(int64(100 * time.Millisecond))
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		line := strings.Repeat("0123456789abcdef", 64) + "\r\n" // about 1 KB
		chunk := strings.Repeat(line, 16)
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
				a.record([]byte(chunk))
			}
		}
	}()
	time.Sleep(12 * time.Second)
	close(stop)
	<-done
	if socks, authed, online, offline := r.counts(); socks != 1 || authed != 1 || online != 0 || offline != 0 {
		t.Errorf("%d sockets dialled, %d authenticated, online told %d times, offline %d; want the one socket throughout", socks, authed, online, offline)
	}
}

// A link that answers again while the second socket is still being dialled is
// kept: the second socket, never authenticated, is closed, and the relay and
// the viewers see no change at all.
func TestARelayLinkThatAnswersAgainIsKept(t *testing.T) {
	r := newFakeRelay(t)
	a := relayAgent(t)
	first := r.nextAuth(t, 5*time.Second, "the first connection")
	r.mu.Lock()
	r.hold = make(chan struct{})
	hold := r.hold
	r.mu.Unlock()
	watching(t, a, first, a.buf.LatestSeq())
	typing(t, a)
	time.Sleep(1500 * time.Millisecond)

	darken(a, first)
	select {
	case <-r.held: // the second socket's dial, held at the relay
	case <-time.After(6 * time.Second):
	}
	first.silent.Store(false) // the link answers again
	time.Sleep(2 * time.Second)
	close(hold)
	time.Sleep(3 * time.Second)

	if _, authed, online, offline := r.counts(); authed != 1 || online != 0 || offline != 0 {
		t.Errorf("%d sockets authenticated, online told %d times, offline %d; want the first alone, nothing told", authed, online, offline)
	}
	r.mu.Lock()
	socks := append([]*fakeSock(nil), r.socks...)
	r.mu.Unlock()
	for i, s := range socks[1:] {
		select {
		case <-s.ended:
		case <-time.After(2 * time.Second):
			t.Errorf("second socket %d was left open", i+1)
		}
	}
	select {
	case <-first.ended:
		t.Fatal("the link that answered again was closed")
	default:
	}
	before := len(outputSeqs(first))
	time.Sleep(time.Second)
	if len(outputSeqs(first)) == 0 && before == 0 {
		t.Error("no output on the link kept")
	}
}

// Across a switch no output is lost or sent twice: the viewer, told the agent
// is back, resumes from the last frame it drew, and the second socket carries
// every frame after it, in order, each once.
func TestNoOutputIsLostOrDoubledAcrossASwitch(t *testing.T) {
	r := newFakeRelay(t)
	a := relayAgent(t)
	first := r.nextAuth(t, 5*time.Second, "the first connection")
	watching(t, a, first, a.buf.LatestSeq())
	typing(t, a)
	time.Sleep(1500 * time.Millisecond)

	darken(a, first)
	drawn := outputSeqs(first)
	if len(drawn) == 0 {
		t.Fatal("no output before the link went dark")
	}
	for i := 1; i < len(drawn); i++ {
		if drawn[i] != drawn[i-1]+1 {
			t.Fatalf("before the switch: frame %d followed %d", drawn[i], drawn[i-1])
		}
	}
	last := drawn[len(drawn)-1]
	second := r.nextAuth(t, 8*time.Second, "after the link went dark")
	watching(t, a, second, last)
	time.Sleep(1500 * time.Millisecond)
	got := outputSeqs(second)
	if len(got) == 0 {
		t.Fatal("no output on the second socket")
	}
	if got[0] != last+1 {
		t.Errorf("the second socket began at frame %d; the viewer had drawn through %d", got[0], last)
	}
	for i := 1; i < len(got); i++ {
		if got[i] != got[i-1]+1 {
			t.Errorf("on the second socket frame %d followed %d", got[i], got[i-1])
		}
	}
}
