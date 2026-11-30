// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/rand"
	"fmt"
	"testing"
	"time"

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

	// Naming a stream no handshake issued: nothing.
	m, ok, _ := a.admit(fromViewer(t, v2, protocol.Message{Type: protocol.TypeTermLink, Data: `{"from": 4000}`}))
	if !ok {
		t.Fatal("the sealed link was not admitted")
	}
	a.linkTermInput(m.Stream, m.Data)
	if a.termIn.take(cur, 3, true) {
		t.Fatal("a link to a stream no handshake issued carried a count")
	}
	// Not sealed (no stream): nothing.
	a.linkTermInput(0, `{"from": 1}`)

	// Naming the viewer's first stream (the new one has typed nothing: input
	// 3 above was refused): linked.
	m, ok, _ = a.admit(fromViewer(t, v2, protocol.Message{Type: protocol.TypeTermLink, Data: fmt.Sprintf(`{"from": %d}`, old)}))
	if !ok {
		t.Fatal("the sealed link was not admitted")
	}
	a.linkTermInput(m.Stream, m.Data)
	if !a.termIn.take(cur, 3, true) || a.termIn.take(old, 3, false) {
		t.Fatal("the linked stream did not go on with the first stream's count, once")
	}
}

// A lone viewer whose relay socket closed is "the last viewer gone" until its
// new socket is in: its peers, and their term channels, are kept for a grace,
// then closed; a viewer coming meanwhile calls the close off.
func TestLastViewerGoneKeepsPeersForAGrace(t *testing.T) {
	saved := rtcViewerGrace
	rtcViewerGrace = 150 * time.Millisecond
	defer func() { rtcViewerGrace = saved }()

	peers := func(a *Agent) int {
		a.rtcMu.Lock()
		defer a.rtcMu.Unlock()
		return len(a.rtcPeers)
	}
	newAgent := func(t *testing.T) *Agent {
		pc, err := rtcAPI.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			t.Fatal(err)
		}
		return &Agent{rtcPeers: map[string]*rtcPeer{"p": {id: "p", pc: pc}}}
	}

	a := newAgent(t)
	a.closeRTCPeersAfterGrace()
	time.Sleep(50 * time.Millisecond)
	if peers(a) != 1 {
		t.Fatal("the peers were closed as the last viewer's socket went, with no grace")
	}
	time.Sleep(250 * time.Millisecond)
	if peers(a) != 0 {
		t.Fatal("the peers outlived the grace with no viewer on the relay")
	}

	// A viewer came back within the grace (TypeConnected counts it, as here).
	b := newAgent(t)
	b.closeRTCPeersAfterGrace()
	b.viewerCame()
	b.viewerSizeMu.Lock()
	b.viewerCount = 1
	b.viewerSizeMu.Unlock()
	time.Sleep(300 * time.Millisecond)
	if peers(b) != 1 {
		t.Fatal("the peers were closed though a viewer came back within the grace")
	}
	b.closeAllRTCPeers()
}
