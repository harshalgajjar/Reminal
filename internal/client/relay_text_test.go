// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"reminal/internal/crypto"
	"reminal/internal/protocol"
)

// relayEnd serves one websocket: it writes msgs, then counts what comes back
// by type until the test ends.
func relayEnd(t *testing.T, msgs ...protocol.Message) (*websocket.Conn, func(protocol.MessageType) int) {
	t.Helper()
	var counts sync32
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for _, m := range msgs {
			if err := c.WriteJSON(m); err != nil {
				return
			}
		}
		for {
			var m protocol.Message
			if err := c.ReadJSON(&m); err != nil {
				return
			}
			if m.Type == protocol.TypeSealed && m.Inner != "" {
				m.Type = m.Inner // the agent seals its answers once frame keys exist
			}
			counts.add(m.Type)
		}
	}))
	t.Cleanup(srv.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn, counts.get
}

type sync32 struct{ hostInfo, other atomic.Int32 }

func (s *sync32) add(t protocol.MessageType) {
	if t == protocol.TypeHostInfo {
		s.hostInfo.Add(1)
	} else {
		s.other.Add(1)
	}
}

func (s *sync32) get(t protocol.MessageType) int {
	if t == protocol.TypeHostInfo {
		return int(s.hostInfo.Load())
	}
	return int(s.other.Load())
}

func shownControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return true
		}
	}
	return false
}

// What the relay says went wrong is printed on the host's terminal (agent.go,
// "Retrying until it is back"). The relay is not trusted with that terminal:
// its text arrives as plain text, whether it came on the first answer
// (authenticate) or later on the open session (runReader).
func TestRelayErrorTextReachesTheTerminalAsPlainText(t *testing.T) {
	hostile := "\x1b]52;c;aGVsbG8=\x07boom\x1b[2J\u009b31m\r\n  reminal: forged line"
	for _, path := range []string{"authenticate", "runReader"} {
		a := pakeAgent(t)
		conn, _ := relayEnd(t, protocol.Message{Type: protocol.TypeError, Error: hostile})
		var err error
		if path == "authenticate" {
			err = a.authenticate(conn)
		} else {
			err = a.runReader(conn, make(chan uint64, 8))
		}
		if err == nil {
			t.Fatalf("%s: the relay's error did not end the read", path)
		}
		if shownControl(err.Error()) || shownControl(humanize(err)) {
			t.Errorf("%s: control characters reach the terminal: %q", path, err.Error())
		}
		if !strings.Contains(err.Error(), "boom") {
			t.Errorf("%s: the relay's words were lost along with its escapes: %q", path, err.Error())
		}
	}
	// The control: a relay's ordinary words are kept as they are, so the
	// messages the agent recognises (classify) still match.
	a := pakeAgent(t)
	conn, _ := relayEnd(t, protocol.Message{Type: protocol.TypeError, Error: "session not found or not ready"})
	if err := a.runReader(conn, make(chan uint64, 8)); err == nil || err.Error() != "session not found or not ready" {
		t.Errorf("a plain relay error changed on the way: %v", err)
	}
}

// A bare host_info (no session key behind it) is answered, for viewers from
// before sealed frames; but anyone who can reach the session can send one, so
// a flood of them is answered at a measured pace, never once each. The last
// asker is still answered, after the pace.
func TestBareReadOnlyRequestsAreAnsweredAtAPace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := pakeAgent(t)
	box, err := crypto.NewBox(a.sessionKey)
	if err != nil {
		t.Fatal(err)
	}
	a.box = box
	var flood []protocol.Message
	for range 40 {
		flood = append(flood, protocol.Message{Type: protocol.TypeHostInfo})
	}
	conn, count := relayEnd(t, flood...)
	go func() { _ = a.runReader(conn, make(chan uint64, 8)) }()

	deadline := time.Now().Add(4 * time.Second)
	for count(protocol.TypeHostInfo) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if count(protocol.TypeHostInfo) == 0 {
		t.Fatal("a bare host_info was not answered at all: the read loop is not serving, so this test proves nothing")
	}
	time.Sleep(bareReadPace + 1500*time.Millisecond)
	n := count(protocol.TypeHostInfo)
	if n > 3 {
		t.Errorf("40 bare host_info requests got %d answers: not paced", n)
	}
	if n < 2 {
		t.Errorf("only %d answer to a burst: the requests after the first were dropped, not answered after the pace", n)
	}
}

// When a viewer's handshake has really completed (its first sealed frame
// opens on the stream that handshake was given: it had the PIN, or is an
// owner), the agent tells the relay which exchange it was, so the relay can
// tell a viewer from a socket that only sent a handshake. Once per stream,
// and never for a frame that does not open.
func TestTheAgentTellsTheRelayWhichHandshakeCompleted(t *testing.T) {
	a, v := sealedPair(t)
	relaySide, far := wsPair(t)
	a.currentConn = relaySide
	forged := fromViewer(t, v, protocol.Message{Type: protocol.TypeResize, Cols: 80, Rows: 24})
	forged.Ctr++
	forged.Data = "AAAA" + forged.Data[4:]
	if _, ok, _ := a.admit(forged); ok {
		t.Fatal("a frame that does not open was admitted: this test proves nothing")
	}
	for range 2 {
		if _, ok, _ := a.admit(fromViewer(t, v, protocol.Message{Type: protocol.TypeResize, Cols: 80, Rows: 24})); !ok {
			t.Fatal("the viewer's sealed frame was refused")
		}
	}
	var told []protocol.Message
	_ = far.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	for {
		var m protocol.Message
		if err := far.ReadJSON(&m); err != nil {
			break
		}
		told = append(told, m)
	}
	if len(told) != 1 || told[0].Type != protocol.TypeViewerProven || told[0].ExID != hex.EncodeToString([]byte("0123456789abcdef")) {
		t.Fatalf("the relay was told %+v, want one viewer_proven for the handshake's exchange", told)
	}
}

// Every error text a relay sends, on any path that may print it (the agent,
// a terminal viewer, a forwarded port, a directory lookup, a transcript
// read), goes through relayError. Read from the source, so a new path that
// prints one as it came fails here.
func TestEveryRelayErrorGoesThroughRelayError(t *testing.T) {
	raw := regexp.MustCompile(`fmt\.Errorf\("%s", *(msg\.Error|resp\.Error|text)\)|errors\.New\((msg|resp)\.Error\)`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if raw.MatchString(line) {
				t.Errorf("%s:%d prints a relay's error text as it came: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}
