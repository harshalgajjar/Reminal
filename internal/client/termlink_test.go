// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/rand"
	"fmt"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"

	"reminal/internal/protocol"
)

// A viewer whose relay socket reconnected handshakes again and gets a new
// stream. Linked to the stream it had, its input goes on with the same
// count: a piece numbered on the old stream (its channel copy, a relay copy
// sent before the reconnect) and the same piece on the new one are typed
// once, in order, and the channel need not wait for the relay to start the
// new stream.
func TestTerminalInputGoesOnAcrossARehandshake(t *testing.T) {
	const direct, relay = true, false
	var o termOrder
	for n := uint64(1); n <= 2; n++ {
		if !o.take(1, n, direct) {
			t.Fatalf("input %d on the first stream was not typed", n)
		}
	}
	if !o.link(2, 1) {
		t.Fatal("a new stream with nothing typed was not linked to the viewer's first")
	}
	for i, s := range []struct {
		stream uint32
		n      uint64
		direct bool
		typed  bool
	}{
		{2, 3, direct, true},  // the channel goes on at once, on the new stream's numbering
		{1, 3, relay, false},  // the old socket's late relay copy of it
		{2, 2, relay, false},  // a piece typed before the reconnect, again
		{1, 4, direct, true},  // a channel copy still numbered on the old stream
		{2, 4, relay, false},  // its relay copy on the new socket
		{2, 6, direct, false}, // the channel never gets ahead of what the relay brings
		{2, 5, relay, true},
		{2, 6, relay, true},
	} {
		if got := o.take(s.stream, s.n, s.direct); got != s.typed {
			t.Errorf("step %d (stream %d, input %d, direct %v): typed %v, want %v", i+1, s.stream, s.n, s.direct, got, s.typed)
		}
	}
	// A third socket (make-before-break, again) goes on with the same count,
	// named by either earlier stream.
	if !o.link(3, 2) || o.take(3, 6, direct) || !o.take(3, 7, direct) {
		t.Error("a stream linked through a linked one did not go on with the first count")
	}
	// Never merged mid-way, never to itself, never twice.
	if !o.take(9, 1, relay) || o.link(9, 1) {
		t.Error("a stream that has typed on its own count was linked")
	}
	if o.link(4, 4) || o.link(0, 1) || o.link(4, 0) {
		t.Error("a stream was linked to itself or to none")
	}
	if !o.link(5, 1) || o.link(5, 9) {
		t.Error("a linked stream was linked again")
	}
	if o.link(1, 2) {
		t.Error("a count was linked to a stream going on with it")
	}
}

// The link comes sealed on the new stream, and names a stream a handshake of
// this agent issued; nothing else links.
func TestAgentLinksOnlyASealedStreamToOneItIssued(t *testing.T) {
	a, v := sealedPair(t)
	old := v.seal.stream
	// The viewer handshakes again.
	shared := make([]byte, 32)
	_, _ = rand.Read(shared)
	exID := []byte("fedcba9876543210")
	info := a.sealInfoFor(1, shared, exID, "")
	v2 := &Viewer{box: v.box}
	if err := v2.acceptSeal(a.sessionKey, shared, exID, info, true, ""); err != nil {
		t.Fatal(err)
	}
	cur := v2.seal.stream
	if cur == old {
		t.Fatal("the second handshake issued the same stream")
	}
	a.termIn.take(old, 1, true)
	a.termIn.take(old, 2, true)
	link := func(from uint32) {
		t.Helper()
		m, ok, _ := a.admit(fromViewer(t, v2, protocol.Message{Type: protocol.TypeTermLink, Data: fmt.Sprintf(`{"from": %d}`, from)}))
		if !ok {
			t.Fatal("the sealed link was not admitted")
		}
		a.linkTermInput(nil, m.Stream, m.Data)
	}

	// Naming a stream no handshake issued: nothing.
	link(4000)
	if a.termIn.take(cur, 3, true) {
		t.Fatal("a link to a stream no handshake issued carried a count")
	}
	// Not sealed (no stream): nothing.
	a.linkTermInput(nil, 0, fmt.Sprintf(`{"from": %d}`, old))

	// Neither stream has carried its tab's tag yet: whose they are is not
	// known, so nothing links.
	link(old)
	if a.termIn.take(cur, 3, true) {
		t.Fatal("streams of no known viewer were linked")
	}
	// Another tab's stream: another holder of the key cannot link to it
	// and take its keystrokes.
	a.noteStreamViewer(old, "tab-victim")
	a.noteStreamViewer(cur, "tab-other")
	link(old)
	if a.termIn.take(cur, 3, true) {
		t.Fatal("a stream was linked to another tab's")
	}
	// The tag a stream first carried is its: never changed by a later one.
	a.noteStreamViewer(cur, "tab-victim")
	if a.streamViewer(cur) != "tab-other" {
		t.Fatal("a stream's tab tag was changed after it was known")
	}
}

// The same tab's two streams link (each carried its tag, sealed); a stream
// that has typed on its own count never links, even once input counts were
// forgotten for room.
func TestAgentLinksOnlyTheSameTabsStreamThatTypedNothing(t *testing.T) {
	a, v := sealedPair(t)
	old := v.seal.stream
	issue := func() (uint32, *Viewer) {
		shared := make([]byte, 32)
		_, _ = rand.Read(shared)
		exID := make([]byte, 16)
		_, _ = rand.Read(exID)
		info := a.sealInfoFor(1, shared, exID, "")
		w := &Viewer{box: v.box}
		if err := w.acceptSeal(a.sessionKey, shared, exID, info, true, ""); err != nil {
			t.Fatal(err)
		}
		return w.seal.stream, w
	}
	link := func(w *Viewer, from uint32) {
		t.Helper()
		m, ok, _ := a.admit(fromViewer(t, w, protocol.Message{Type: protocol.TypeTermLink, Data: fmt.Sprintf(`{"from": %d}`, from)}))
		if !ok {
			t.Fatal("the sealed link was not admitted")
		}
		a.linkTermInput(nil, m.Stream, m.Data)
	}
	a.noteStreamViewer(old, "tab-1")
	a.termIn.take(old, 1, true)
	a.termIn.take(old, 2, true)

	cur, w := issue()
	a.noteStreamViewer(cur, "tab-1")
	link(w, old)
	if !a.termIn.take(cur, 3, true) || a.termIn.take(old, 3, false) {
		t.Fatal("the same tab's new stream did not go on with its count, once")
	}

	// A stream that typed on its own count, its count then forgotten.
	typed, w2 := issue()
	a.noteStreamViewer(typed, "tab-1")
	// Typed on its own count, as typeTermInput does after take; then its
	// count forgotten for room.
	if !a.termIn.take(typed, 1, false) {
		t.Fatal("the stream's first input was not taken")
	}
	a.markStreamTyped(typed)
	a.termIn.mu.Lock()
	delete(a.termIn.last, typed)
	a.termIn.mu.Unlock()
	link(w2, old)
	if a.termIn.take(typed, 4, true) {
		t.Fatal("a stream that had typed on its own count was linked after its count was forgotten")
	}
}

// graceAgent is an agent with one peer per tab tag given, not writing its
// active record.
func graceAgent(t *testing.T, tabs ...string) *Agent {
	t.Helper()
	a := &Agent{rtcPeers: map[string]*rtcPeer{}}
	a.paused.Store(true)
	for _, tab := range tabs {
		pc, err := rtcAPI.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Skipf("no peer connection in this environment: %v", err)
		}
		p := &rtcPeer{id: "peer-" + tab, pc: pc, viewer: tab}
		p.open.Store(true)
		p.confirmed.Store(true)
		a.rtcPeers[p.id] = p
	}
	return a
}

func peerKept(a *Agent, id string) bool {
	a.rtcMu.Lock()
	defer a.rtcMu.Unlock()
	_, ok := a.rtcPeers[id]
	return ok
}

// A peer in its grace (a viewer's relay socket closed, not saying whose) is
// sent no frames and is counted as a viewer; seen again, it carries all
// again.
func TestPeerInItsGraceIsSentNoFrames(t *testing.T) {
	saved := rtcViewerGrace
	rtcViewerGrace = time.Hour
	defer func() { rtcViewerGrace = saved }()
	a := graceAgent(t, "tab-1")
	defer a.closeAllRTCPeers()
	if confirmed, _, _ := a.rtcSinks(); len(confirmed) != 1 {
		t.Fatal("a peer out of its grace was not sent frames")
	}
	if a.peersEnterGrace() != 1 || a.peersInGrace() != 1 {
		t.Fatal("the peer did not enter its grace")
	}
	if confirmed, probing, _ := a.rtcSinks(); len(confirmed)+len(probing) != 0 {
		t.Fatal("a peer in its grace, its viewer maybe gone, was sent frames")
	}
	a.peerViewerSeen("tab-1")
	if confirmed, _, _ := a.rtcSinks(); len(confirmed) != 1 || a.peersInGrace() != 0 {
		t.Fatal("a peer whose viewer was seen again stayed in its grace")
	}
}

// Each peer's grace is its own: only its own tab coming back keeps it. One
// viewer's return keeps no one else's channel open.
func TestPeerGraceEndsOnlyForItsOwnViewer(t *testing.T) {
	saved := rtcViewerGrace
	rtcViewerGrace = 150 * time.Millisecond
	defer func() { rtcViewerGrace = saved }()
	a := graceAgent(t, "tab-left", "tab-back")
	defer a.closeAllRTCPeers()
	a.peersEnterGrace()
	time.Sleep(50 * time.Millisecond)
	if !peerKept(a, "peer-tab-left") || !peerKept(a, "peer-tab-back") {
		t.Fatal("a peer was closed as a viewer's socket went, with no grace")
	}
	a.peerViewerSeen("tab-back") // that tab came back (its size, or its hello)
	time.Sleep(250 * time.Millisecond)
	if !peerKept(a, "peer-tab-back") {
		t.Fatal("the peer of the tab that came back was closed")
	}
	if peerKept(a, "peer-tab-left") {
		t.Fatal("the peer of the tab that did not come back outlived its grace: another tab's return kept it")
	}
}

// With no room left for another viewer's count, the one longest unused is
// forgotten, never everyone at once: a viewer still typing keeps its count,
// so a late relay copy of a piece it typed on the channel is not typed again.
func TestTerminalInputCountsAreForgottenOneAtATime(t *testing.T) {
	const direct, relay = true, false
	var o termOrder
	if !o.take(1, 1, direct) {
		t.Fatal("input 1 was not typed")
	}
	for s := uint32(2); s <= termStreamsKept+200; s++ {
		o.take(s, 1, relay)
		if s%100 == 0 {
			// Viewer 1 is still typing: its next piece on the channel.
			n := uint64(s/100) + 1
			if !o.take(1, n, direct) {
				t.Fatalf("viewer 1's input %d on the channel was not typed", n)
			}
		}
	}
	last := uint64((termStreamsKept+200)/100) + 1
	// The late relay copy of the piece viewer 1 typed last on the channel.
	if o.take(1, last, relay) {
		t.Fatal("a late relay copy of a piece typed on the channel was typed again after others were forgotten")
	}
	if len(o.last) > termStreamsKept {
		t.Fatalf("%d counts kept, past termStreamsKept", len(o.last))
	}
	// The longest unused went first.
	if _, kept := o.last[2]; kept {
		t.Error("the count longest unused was kept while newer ones were forgotten")
	}
}

// Every copy of numbered input that reaches the count is owed an
// acknowledgement on the path it came on, once per path and stream however
// many copies came meanwhile, and only to a viewer that asked for them: on
// the relay by TypeTermAck on its stream, on the channel in its hello.
func TestTerminalInputAcksAreOwedOnlyToViewersThatAsk(t *testing.T) {
	saved := termAckEvery
	termAckEvery = time.Hour // nothing is sent here: what is owed is looked at
	defer func() { termAckEvery = saved }()

	a, v := sealedPair(t)
	s := v.seal.stream
	conn := &websocket.Conn{}
	owed := func() int {
		a.termAck.mu.Lock()
		defer a.termAck.mu.Unlock()
		return len(a.termAck.owed)
	}
	relay := termAckPath{conn: conn}

	a.noteTermAck(relay, s)
	if owed() != 0 {
		t.Fatal("a relay copy from a viewer that did not ask was owed an ack")
	}
	a.wantTermAcks(conn, 4000) // a stream no handshake issued
	a.noteTermAck(relay, 4000)
	if owed() != 0 {
		t.Fatal("a stream no handshake issued was acknowledged")
	}
	// Asking is answered at once (how a viewer knows its requests reach this
	// agent through the relay), and many copies meanwhile owe one ack.
	a.wantTermAcks(conn, s)
	if owed() != 1 {
		t.Fatal("a viewer's request for acks was not answered at once")
	}
	for i := 0; i < 3; i++ {
		a.noteTermAck(relay, s)
	}
	if owed() != 1 {
		t.Fatalf("%d acks owed for three relay copies of one stream, want 1", owed())
	}
	quiet := &rtcPeer{id: "old"}
	a.noteTermAck(termAckPath{peer: quiet}, s)
	if owed() != 1 {
		t.Fatal("a peer whose viewer did not ask was owed an ack")
	}
	asks := &rtcPeer{id: "new", termAck: true}
	a.noteTermAck(termAckPath{peer: asks}, s)
	if owed() != 2 {
		t.Fatal("a channel copy from a viewer that asked was not owed its own ack")
	}
	a.termAck.mu.Lock()
	a.termAck.owed = nil
	a.termAck.mu.Unlock()
}

// Every drop in the relay's viewer count starts the peers' graces, and,
// whenever anyone is left, asks them all to re-publish their size: that is
// how each tab still there is seen again and its peer goes on at once, so
// one viewer leaving never stalls the others' windows for a grace.
func TestViewerCountDropAsksTheRestForTheirSize(t *testing.T) {
	for _, c := range []struct {
		prev, count int
		grace, ask  bool
	}{
		{3, 2, true, true},  // one of three left: the two left are asked
		{2, 1, true, true},  // one of two left
		{1, 0, true, false}, // the last left: no one to ask; a tab coming back reports by itself
		{5, 1, true, true},  // several at once
		{1, 2, false, false},
		{2, 2, false, false},
		{0, 0, false, false},
	} {
		grace, ask := viewerCountDrop(c.prev, c.count)
		if grace != c.grace || ask != c.ask {
			t.Errorf("viewers %d -> %d: grace %v ask %v, want grace %v ask %v", c.prev, c.count, grace, ask, c.grace, c.ask)
		}
	}
}

// A peer in its grace is sent the terminal's output: the grace may be
// another tab's leaving while this channel's own viewer, its relay socket
// stalled, has nothing else carrying its terminal. Frames stay refused
// (TestPeerInItsGraceIsSentNoFrames), and a closed channel is sent nothing.
func TestPeerInItsGraceIsSentTerminalOutput(t *testing.T) {
	saved := rtcViewerGrace
	rtcViewerGrace = time.Hour
	defer func() { rtcViewerGrace = saved }()
	a := graceAgent(t, "tab-1")
	defer a.closeAllRTCPeers()
	open := func(*rtcPeer) bool { return true }
	if len(termOutputPeers(a.rtcPeers, open)) != 1 {
		t.Fatal("a peer with its term channel open was not sent output")
	}
	if a.peersEnterGrace() != 1 {
		t.Fatal("the peer did not enter its grace")
	}
	if len(termOutputPeers(a.rtcPeers, open)) != 1 {
		t.Fatal("a peer in its grace, its viewer maybe still there, was sent no terminal output")
	}
	if confirmed, probing, _ := a.rtcSinks(); len(confirmed)+len(probing) != 0 {
		t.Fatal("a peer in its grace was sent frames")
	}
	if len(termOutputPeers(a.rtcPeers, func(*rtcPeer) bool { return false })) != 0 {
		t.Fatal("a peer whose term channel is not open was sent output")
	}
}
