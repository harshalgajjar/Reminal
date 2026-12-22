// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"reminal/internal/protocol"
)

// redialRig runs the agent's real reader and sender over a websocket pair:
// a page's resume goes in as the relay hands it over, and what the relay is
// given comes out.
type redialRig struct {
	relay *websocket.Conn
	msgs  chan protocol.Message
}

func startRedialRig(t *testing.T, a *Agent) *redialRig {
	t.Helper()
	r := &redialRig{msgs: make(chan protocol.Message, 4096)}
	srv := make(chan *websocket.Conn, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, req, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		srv <- conn
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var m protocol.Message
			if json.Unmarshal(raw, &m) == nil {
				r.msgs <- m
			}
		}
	}))
	t.Cleanup(ts.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	cursorCh := make(chan uint64, 4)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { _ = a.runSender(conn, cursorCh, stop, false); close(done) }()
	go func() { _ = a.runReader(conn, cursorCh) }()
	t.Cleanup(func() { close(stop); <-done })
	r.relay = <-srv
	return r
}

// resume is what the page sends on a (re)connect (sendResume in app.js).
func (r *redialRig) resume(t *testing.T, from uint64) {
	t.Helper()
	raw, _ := json.Marshal(protocol.Message{Type: protocol.TypeResume, FromSeq: from, Viewer: "v-phone", Snap: snapCapParts, SnapAck: true})
	if err := r.relay.WriteMessage(websocket.TextMessage, raw); err != nil {
		t.Fatal(err)
	}
}

// first is the first terminal frame the relay is given: output (data) or a
// snapshot (a snapshot part, or a data frame that is one, tagged latest).
func (r *redialRig) first(t *testing.T) protocol.Message {
	t.Helper()
	for {
		select {
		case m := <-r.msgs:
			if m.Type == protocol.TypeData || m.Type == protocol.TypeSnapshotPart {
				return m
			}
		case <-time.After(5 * time.Second):
			t.Fatal("nothing came after the resume")
		}
	}
}

// isSnapshot: what came is a paint of the whole screen, not the output after
// the page's last seq.
func isSnapshot(t *testing.T, a *Agent, m protocol.Message) bool {
	t.Helper()
	if m.Type == protocol.TypeSnapshotPart {
		return true
	}
	pt, err := a.box.Decrypt(m.Data)
	if err != nil {
		t.Fatal(err)
	}
	// The page's own test of a paint (hasWipeSignature in app.js).
	return strings.Contains(string(pt), "\x1b[2J\x1b[3J")
}

// rolledSession: a session whose buffer has let its oldest entries go (a
// buffer that is full keeps only the newest): its oldest held seq is past 1.
func rolledSession(t *testing.T) *Agent {
	t.Helper()
	a := colouredSession(t, 200, 8<<20)
	a.buf.mu.Lock()
	a.buf.maxBytes = a.buf.bytes / 2
	a.buf.mu.Unlock()
	a.record([]byte("one more line\r\n"))
	if a.buf.OldestSeq() <= 2 {
		t.Fatalf("oldest held seq %d: the buffer did not roll over", a.buf.OldestSeq())
	}
	return a
}

// A page that redials (its socket given up on a slow link) asks to resume
// from the last seq it drew. When the machine still holds every entry after
// it, only those come: never the whole screen again, which over a slow
// mobile link is the big frame that takes seconds.
func TestARedialWhoseSeqIsHeldGetsOnlyWhatCameAfter(t *testing.T) {
	for _, tc := range []struct {
		name string
		from func(a *Agent) uint64
	}{
		// The page drew through a seq well inside what is held.
		{"inside", func(a *Agent) uint64 { return a.buf.LatestSeq() - 5 }},
		// The page drew through the seq just before the oldest held: every
		// entry after it is still here (the oldest is the next it needs).
		{"just before the oldest", func(a *Agent) uint64 { return a.buf.OldestSeq() - 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := rolledSession(t)
			r := startRedialRig(t, a)
			from := tc.from(a)
			r.resume(t, from)
			m := r.first(t)
			if m.Seq != from+1 || isSnapshot(t, a, m) {
				t.Fatalf("after a resume from %d (oldest held %d, latest %d) the first frame was %s seq %d (snapshot %v), want the output entry %d",
					from, a.buf.OldestSeq(), a.buf.LatestSeq(), m.Type, m.Seq, isSnapshot(t, a, m), from+1)
			}
		})
	}
}

// Control: when what the page needs is gone, it gets the whole screen as
// before: an entry after its seq let go (the buffer rolled over), a page
// that has drawn nothing, or a seq this process never reached (another
// process: a restart).
func TestARedialWhoseSeqIsGoneGetsTheWholeScreen(t *testing.T) {
	for _, tc := range []struct {
		name string
		from func(a *Agent) uint64
	}{
		{"rolled over", func(a *Agent) uint64 { return a.buf.OldestSeq() - 2 }},
		{"nothing drawn", func(a *Agent) uint64 { return 0 }},
		{"another process", func(a *Agent) uint64 { return a.buf.LatestSeq() + 500 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := rolledSession(t)
			r := startRedialRig(t, a)
			r.resume(t, tc.from(a))
			if m := r.first(t); !isSnapshot(t, a, m) {
				t.Fatalf("the first frame was %s seq %d, want the whole screen", m.Type, m.Seq)
			}
		})
	}
}
