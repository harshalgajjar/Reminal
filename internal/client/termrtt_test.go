// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"

	"reminal/internal/protocol"
)

// The viewer's Host menu times a round trip to this computer on the path
// its keys go. On the relay it sends a sealed term_ack whose data is
// {"p": nonce}: answered at once, outside the 50 ms batch of acks, with the
// usual ack fields and the nonce (p). A request without p is today's: owed
// an ack, sent with the batch.

// ackRequest is what the agent's reader hands on for a viewer's term_ack
// whose data is data ("" for none).
func ackRequest(t *testing.T, a *Agent, v *Viewer, data string) protocol.Message {
	t.Helper()
	m, ok, _ := a.admit(fromViewer(t, v, protocol.Message{Type: protocol.TypeTermAck, Data: data}))
	if !ok {
		t.Fatal("the sealed request was not admitted")
	}
	return m
}

// readAck reads the next term_ack on the viewer's end within wait, opened.
func readAck(t *testing.T, v *Viewer, c *websocket.Conn, wait time.Duration) (termAckMsg, bool) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(wait))
	for {
		var m protocol.Message
		if err := c.ReadJSON(&m); err != nil {
			return termAckMsg{}, false
		}
		in, ok, err := v.admitIn(m)
		if err != nil || !ok || in.Type != protocol.TypeTermAck {
			continue
		}
		pt, err := v.box.Decrypt(in.Data)
		if err != nil {
			t.Fatalf("the ack did not open: %v", err)
		}
		var ack termAckMsg
		if err := json.Unmarshal(pt, &ack); err != nil {
			t.Fatalf("the ack is not an ack: %s", pt)
		}
		return ack, true
	}
}

func TestANoncedAckRequestIsAnsweredAtOnce(t *testing.T) {
	saved := termAckEvery
	termAckEvery = time.Second // a batched answer could never be the one read here
	defer func() { termAckEvery = saved }()
	a, v := sealedPair(t)
	agentEnd, viewerEnd := wsPair(t)
	s := v.seal.stream
	a.termIn.mu.Lock()
	a.termIn.take(s, 1, false)
	a.termIn.take(s, 2, false)
	a.termIn.mu.Unlock()

	m := ackRequest(t, a, v, `{"p":"n0nce-1"}`)
	start := time.Now()
	a.onTermAckRequest(agentEnd, m.Stream, m.Data)
	ack, ok := readAck(t, v, viewerEnd, 500*time.Millisecond)
	took := time.Since(start)
	if !ok {
		t.Fatal("a request carrying p was not answered within 500 ms")
	}
	if took >= 5*time.Millisecond {
		t.Errorf("a request carrying p was answered after %v, want under 5 ms (not with the batch)", took)
	}
	if ack.P != "n0nce-1" || ack.Stream != s || ack.N != 2 || ack.Epoch != termEpoch {
		t.Errorf("answer %+v, want the usual ack (s %d, n 2, e %s) and p n0nce-1", ack, s, termEpoch)
	}
	// It asked for acks too: the batched acks of its typing go on as today.
	if !a.streamWantsAcks(s) {
		t.Error("a request carrying p did not ask for acks")
	}
	// A nonce is short: a long one is not echoed.
	long := make([]byte, 200)
	for i := range long {
		long[i] = 'x'
	}
	m = ackRequest(t, a, v, `{"p":"`+string(long)+`"}`)
	a.onTermAckRequest(agentEnd, m.Stream, m.Data)
	if ack, ok := readAck(t, v, viewerEnd, 100*time.Millisecond); ok && ack.P != "" {
		t.Errorf("a 200-character nonce was echoed: %q", ack.P)
	}
	a.termAck.mu.Lock()
	a.termAck.owed = nil
	a.termAck.mu.Unlock()
}

// quickAnswersWaiting counts the goroutines writing a quick answer
// (onTermAckRequest's), from every goroutine's stack.
func quickAnswersWaiting() int {
	buf := make([]byte, 1<<22)
	buf = buf[:runtime.Stack(buf, true)]
	n := 0
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "onTermAckRequest.func") {
			n++
		}
	}
	return n
}

// One quick answer in flight per stream: on a relay socket whose writes
// stall, 50 requests leave at most one answer waiting to be written, never
// one per request (those that come while it waits get none). Once the
// write returns none waits, and the next request is answered again.
func TestOneQuickAnswerInFlightPerStream(t *testing.T) {
	saved := termAckEvery
	termAckEvery = time.Hour // only quick answers are written here
	defer func() { termAckEvery = saved }()
	a, v := sealedPair(t)
	agentEnd, viewerEnd := wsPair(t)
	m := ackRequest(t, a, v, `{"p":"stall"}`)

	a.writeMu.Lock() // the socket stalls: every write waits
	for i := 0; i < 50; i++ {
		a.onTermAckRequest(agentEnd, m.Stream, m.Data)
	}
	deadline := time.Now().Add(2 * time.Second)
	for quickAnswersWaiting() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // any more would be started by now
	waiting := quickAnswersWaiting()
	a.writeMu.Unlock()
	if waiting == 0 {
		t.Fatal("no quick answer was waiting on the stalled socket: the test shows nothing")
	}
	if waiting > 1 {
		t.Errorf("%d quick answers waiting on a stalled socket, want at most 1", waiting)
	}
	if ack, ok := readAck(t, v, viewerEnd, time.Second); !ok || ack.P != "stall" {
		t.Fatalf("the answer in flight: %+v (%v), want p stall", ack, ok)
	}
	deadline = time.Now().Add(2 * time.Second)
	for quickAnswersWaiting() > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := quickAnswersWaiting(); n != 0 {
		t.Errorf("%d quick answers still waiting after the write returned, want 0", n)
	}
	// The next request is answered again (past any more of "stall": a read
	// that times out ends the socket's reads, so none is waited out here).
	m = ackRequest(t, a, v, `{"p":"again"}`)
	a.onTermAckRequest(agentEnd, m.Stream, m.Data)
	stalls := 0
	for {
		ack, ok := readAck(t, v, viewerEnd, time.Second)
		if !ok {
			t.Fatal("after the stall the next request was not answered")
		}
		if ack.P == "again" {
			break
		}
		stalls++
	}
	if stalls > 0 {
		t.Errorf("%d more answers of the stalled requests came, want none (dropped while one was in flight)", stalls)
	}
	a.termAck.mu.Lock()
	a.termAck.owed = nil
	a.termAck.mu.Unlock()
}

// A request without p is today's: an ack owed, sent with the batch, never
// at once and never with p.
func TestAnAckRequestWithoutPIsAsToday(t *testing.T) {
	saved := termAckEvery
	termAckEvery = time.Hour // what is owed is looked at; nothing batched goes
	defer func() { termAckEvery = saved }()
	a, v := sealedPair(t)
	agentEnd, viewerEnd := wsPair(t)
	s := v.seal.stream
	for _, data := range []string{"", `{"x":1}`, `{"p":""}`} {
		m := ackRequest(t, a, v, data)
		a.onTermAckRequest(agentEnd, m.Stream, m.Data)
		if ack, ok := readAck(t, v, viewerEnd, 60*time.Millisecond); ok {
			t.Errorf("data %q: answered at once (%+v), want the batch", data, ack)
		}
		a.termAck.mu.Lock()
		owed := a.termAck.owed[termAckKey{termAckPath{conn: agentEnd}, s}]
		a.termAck.owed = nil
		a.termAck.mu.Unlock()
		if !owed {
			t.Errorf("data %q: no ack owed", data)
		}
	}
	// Unsealed (no stream): nothing.
	a.onTermAckRequest(agentEnd, 0, `{"p":"n"}`)
	if _, ok := readAck(t, v, viewerEnd, 60*time.Millisecond); ok {
		t.Error("an unsealed request was answered")
	}
}

// rtcTermPair is a real pion connection: the agent's term channel, wired
// as handleWebRTCHello wires it, and the viewer's end of it.
func rtcTermPair(t *testing.T, a *Agent) (*rtcPeer, *webrtc.DataChannel, chan string) {
	t.Helper()
	offerer, err := rtcAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Skipf("no peer connection in this environment: %v", err)
	}
	t.Cleanup(func() { _ = offerer.Close() })
	answerer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Skipf("no peer connection in this environment: %v", err)
	}
	t.Cleanup(func() { _ = answerer.Close() })
	term, err := offerer.CreateDataChannel("term", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Its viewer takes no acks here: what the channel brings back is the
	// answer to a ping, or nothing.
	peer := &rtcPeer{id: "p1", term: term}
	term.OnMessage(func(m webrtc.DataChannelMessage) { a.onRTCTerm(peer, append([]byte(nil), m.Data...)) })
	offerer.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c != nil {
			_ = answerer.AddICECandidate(c.ToJSON())
		}
	})
	answerer.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c != nil {
			_ = offerer.AddICECandidate(c.ToJSON())
		}
	})
	got := make(chan string, 16)
	ready := make(chan *webrtc.DataChannel, 1)
	answerer.OnDataChannel(func(d *webrtc.DataChannel) {
		d.OnMessage(func(m webrtc.DataChannelMessage) { got <- string(m.Data) })
		d.OnOpen(func() { ready <- d })
	})
	offer, err := offerer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := offerer.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	if err := answerer.SetRemoteDescription(offer); err != nil {
		t.Fatal(err)
	}
	answer, err := answerer.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := answerer.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	if err := offerer.SetRemoteDescription(answer); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-ready:
		for term.ReadyState() != webrtc.DataChannelStateOpen {
			time.Sleep(5 * time.Millisecond)
		}
		return peer, d, got
	case <-time.After(15 * time.Second):
		t.Skip("the term channel did not open in this environment")
	}
	return nil, nil, nil
}

func nextOn(got chan string, wait time.Duration) (string, bool) {
	select {
	case s := <-got:
		return s, true
	case <-time.After(wait):
		return "", false
	}
}

// On the direct channel: {"p": nonce} is answered {"pong": nonce} and types
// nothing, whatever else it carries; input without p is typed as today.
func TestATermChannelPingIsAnsweredAndTypesNothing(t *testing.T) {
	a, v := sealedPair(t)
	a.typedHolding = true // what is typed is kept here, not written to a terminal
	s := v.seal.stream
	_, d, got := rtcTermPair(t, a)
	enc, err := a.box.Encrypt([]byte("a"))
	if err != nil {
		t.Fatal(err)
	}
	typed := func() string {
		a.typedMu.Lock()
		defer a.typedMu.Unlock()
		return string(a.typedHeld)
	}

	if err := d.SendText(`{"p":"n1"}`); err != nil {
		t.Fatal(err)
	}
	if msg, ok := nextOn(got, 5*time.Second); !ok || msg != `{"pong":"n1"}` {
		t.Fatalf(`{"p":"n1"} answered %q (%v), want {"pong":"n1"}`, msg, ok)
	}
	// p with input in it: answered, and nothing typed.
	withInput, _ := json.Marshal(map[string]any{"p": "n2", "s": s, "n": 1, "data": enc})
	if err := d.SendText(string(withInput)); err != nil {
		t.Fatal(err)
	}
	if msg, ok := nextOn(got, 5*time.Second); !ok || msg != `{"pong":"n2"}` {
		t.Fatalf("answered %q (%v), want {\"pong\":\"n2\"}", msg, ok)
	}
	if typed() != "" {
		t.Fatalf("a ping on the channel typed %q", typed())
	}
	// Input without p: typed, as today (the control).
	plainIn, _ := json.Marshal(map[string]any{"s": s, "n": 1, "data": enc})
	if err := d.SendText(string(plainIn)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for typed() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if typed() != "a" {
		t.Fatalf("input without p typed %q, want \"a\"", typed())
	}
	if msg, ok := nextOn(got, 100*time.Millisecond); ok {
		t.Errorf("input without p was answered %q", msg)
	}
}

// readAckFields reads the next term_ack on the viewer's end within wait,
// opened, as its raw fields: what the page sees, a field left out included.
func readAckFields(t *testing.T, v *Viewer, c *websocket.Conn, wait time.Duration) map[string]any {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(wait))
	for {
		var m protocol.Message
		if err := c.ReadJSON(&m); err != nil {
			t.Fatalf("no answer within %v: %v", wait, err)
		}
		in, ok, err := v.admitIn(m)
		if err != nil || !ok || in.Type != protocol.TypeTermAck {
			continue
		}
		pt, err := v.box.Decrypt(in.Data)
		if err != nil {
			t.Fatalf("the ack did not open: %v", err)
		}
		var f map[string]any
		if err := json.Unmarshal(pt, &f); err != nil {
			t.Fatalf("the ack is not an ack: %s", pt)
		}
		return f
	}
}

// The answer to a nonced request carries this computer's own round trip to
// the relay (rr, in ms): the median of the last ones its relay link measured
// with the pings that already watch the link. With no link, or before its
// first answer, rr is left out: the page then falls back to its own
// difference of round trips.
func TestTheAnswerCarriesThisComputersRelayRoundTrip(t *testing.T) {
	saved := termAckEvery
	termAckEvery = time.Hour // only quick answers are written here
	defer func() { termAckEvery = saved }()
	a, v := sealedPair(t)
	agentEnd, viewerEnd := wsPair(t)
	ask := func(nonce string) map[string]any {
		t.Helper()
		m := ackRequest(t, a, v, `{"p":"`+nonce+`"}`)
		a.onTermAckRequest(agentEnd, m.Stream, m.Data)
		f := readAckFields(t, v, viewerEnd, time.Second)
		if f["p"] != nonce {
			t.Fatalf("answer %v, want p %s", f, nonce)
		}
		// One answer in flight per stream: the next request waits for this
		// one's write to be over.
		a.seal.mu.Lock()
		u := a.seal.streams[m.Stream]
		a.seal.mu.Unlock()
		waitFor(t, time.Second, "the answer's write", func() bool { return !u.answering.Load() })
		return f
	}
	rrOf := func(f map[string]any) (float64, bool) {
		x, ok := f["rr"]
		if !ok {
			return 0, false
		}
		n, isNum := x.(float64)
		if !isNum {
			t.Fatalf("rr is %T %v, want a number of ms", x, x)
		}
		return n, true
	}
	if f := ask("no-link"); f["rr"] != nil {
		t.Errorf("with no relay link the answer says rr %v, want it left out", f["rr"])
	}
	l := a.newRelayLink(agentEnd, 0)
	a.relayLinkNow.Store(l)
	defer a.relayLinkNow.CompareAndSwap(l, nil)
	if f := ask("no-sample"); f["rr"] != nil {
		t.Errorf("before the link's first answer the answer says rr %v, want it left out", f["rr"])
	}
	// One of the link's own pings: asked for, written, answered d later.
	round := func(d time.Duration) {
		l.askPing(time.Now())
		l.wrote(pingFrame, 0)
		l.mu.Lock()
		l.waitFrom = l.waitFrom.Add(-d)
		l.mu.Unlock()
		l.heard(pongFrame)
	}
	round(40 * time.Millisecond)
	if rr, ok := rrOf(ask("one")); !ok || rr < 40 || rr >= 45 {
		t.Errorf("after one 40 ms round trip the answer says rr %v (sent: %v), want 40", rr, ok)
	}
	round(10 * time.Millisecond)
	round(25 * time.Millisecond)
	if rr, ok := rrOf(ask("three")); !ok || rr < 25 || rr >= 30 {
		t.Errorf("after 40, 10 and 25 ms round trips the answer says rr %v (sent: %v), want their median, 25", rr, ok)
	}
	// Only the recent ones count: after five more of 100 ms, the old are gone.
	for i := 0; i < 5; i++ {
		round(100 * time.Millisecond)
	}
	if rr, ok := rrOf(ask("recent")); !ok || rr < 100 || rr >= 105 {
		t.Errorf("after five 100 ms round trips the answer says rr %v (sent: %v), want 100", rr, ok)
	}
	// Another socket's link is not this one's: an answer on a socket the
	// link does not watch says nothing of it.
	other, otherViewer := wsPair(t)
	m := ackRequest(t, a, v, `{"p":"other"}`)
	a.onTermAckRequest(other, m.Stream, m.Data)
	if f := readAckFields(t, v, otherViewer, time.Second); f["rr"] != nil {
		t.Errorf("an answer on a socket the link does not watch says rr %v, want it left out", f["rr"])
	}
}

// The offer says the computer answers {"p"} on its channel, next to termAck.
func TestTheOfferSaysItAnswersRoundTrips(t *testing.T) {
	raw, err := json.Marshal(rtcSDPMsg{Peer: "p", TermAck: true, RTT: true})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if m["rtt"] != true {
		t.Fatalf("the offer says %s, want rtt:true", raw)
	}
	src, err := os.ReadFile("webrtc.go")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`protocol\.TypeWebRTCOffer, rtcSDPMsg\{[^}]*TermAck: true, RTT: true`).Match(src) {
		t.Error("the offer handleWebRTCHello sends does not say rtt next to termAck")
	}
}
