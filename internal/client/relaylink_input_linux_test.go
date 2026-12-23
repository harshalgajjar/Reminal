// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build linux

package client

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"reminal/internal/protocol"
	"reminal/internal/pty"
)

// linkKeys gives a a terminal whose every key goes, as typed, to a file, and
// returns a reader of what it has had so far.
func linkKeys(t *testing.T, a *Agent) func() string {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "keys")
	script := filepath.Join(dir, "shell")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nstty raw -echo; exec cat > "+out+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := pty.Start(script)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p := s.Pid(); p > 0 {
			_ = syscall.Kill(p, syscall.SIGKILL)
		}
		_ = s.Close()
		_ = s.Wait()
	})
	go func() {
		b := make([]byte, 4096)
		for {
			if _, err := s.Read(b); err != nil {
				return
			}
		}
	}()
	a.term = s
	return func() string {
		b, _ := os.ReadFile(out)
		return string(b)
	}
}

// Input numbered by its viewer is typed once whichever socket carries it:
// pieces sent before the link went dark, and the same pieces again on the
// second socket and, in the overlap, on the first one as well (sealed again,
// and byte for byte), are each typed exactly once, in order.
func TestInputIsTypedOnceAcrossARelaySwitch(t *testing.T) {
	r := newFakeRelay(t)
	a, v := sealedPair(t)
	a.buf = newScrollback(scrollbackBytes)
	a.sessionID = "LINKKEYS"
	a.token = "link-keys-token"
	keys := linkKeys(t, a)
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
	piece := func(n uint64) protocol.Message {
		return fromViewer(t, v, protocol.Message{Type: protocol.TypeData, Data: fmt.Sprintf("k%d", n), Seq: n})
	}

	// What happened when, for a failure to show.
	t0 := time.Now()
	var trail []string
	note := func(format string, args ...any) {
		trail = append(trail, fmt.Sprintf("%7.3fs ", time.Since(t0).Seconds())+fmt.Sprintf(format, args...))
	}
	send := func(s *fakeSock, name string, m protocol.Message) {
		note("%s <- seq %d ctr %d", name, m.Seq, m.Ctr)
		s.asViewer(t, m)
	}

	first := r.nextAuth(t, 5*time.Second, "the first connection")
	send(first, "first", piece(1))
	send(first, "first", piece(2))
	waitFor(t, 5*time.Second, "the first pieces typed", func() bool { return keys() == "k1k2" })

	// In use (so the link is pinged within a second), then dark.
	watching(t, a, first, a.buf.LatestSeq())
	typing(t, a)
	time.Sleep(1500 * time.Millisecond)
	darken(a, first)
	note("first dark")
	second := r.nextAuth(t, 8*time.Second, "after the link went dark")
	note("second authenticated")

	// The overlap: the viewer sends what it holds unconfirmed again on the
	// new socket, and the old one delivers late copies too.
	four := piece(4)
	first.silent.Store(false)
	note("first answers again")
	for _, n := range []uint64{2, 3} {
		send(second, "second", piece(n))
		send(first, "first", piece(n))
	}
	send(second, "second", four)
	send(first, "first", four)
	send(second, "second", piece(4))

	deadline := time.Now().Add(5 * time.Second)
	for len(keys()) < len("k1k2k3k4") && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	note("waited: %q", keys())
	time.Sleep(500 * time.Millisecond)
	if got := keys(); got != "k1k2k3k4" {
		t.Errorf("typed %q across the switch; want each piece once, in order: %q", got, "k1k2k3k4")
		if first.endAt.Load() != 0 {
			note("(first closed at %.3fs)", stamp(&first.endAt).Sub(t0).Seconds())
		}
		a.termIn.mu.Lock()
		note("typed through %v, held %v", a.termIn.last, a.termIn.held)
		a.termIn.mu.Unlock()
		a.seal.mu.Lock()
		for id, u := range a.seal.streams {
			note("stream %d: last ctr %d", id, u.last)
		}
		a.seal.mu.Unlock()
		for _, l := range trail {
			t.Log(l)
		}
	}
}

// A program not reading its input while a paste comes in (stage2's case f):
// the paste fills the terminal's input buffer, and the reader waits for the
// program, typing, with the relay's answers to pings unread behind it. A
// local wait, not a dark link: one socket throughout, and the paste typed
// once, whole, when the program reads. Before, the unread answers were taken
// for a dark link, and the switch came again and again.
func TestAPasteIntoAProgramNotReadingKeepsTheLink(t *testing.T) {
	r := newFakeRelay(t)
	a, v := sealedPair(t)
	a.buf = newScrollback(scrollbackBytes)
	a.sessionID = "LINKSLOW"
	a.token = "link-slow-token"
	dir := t.TempDir()
	out := filepath.Join(dir, "keys")
	script := filepath.Join(dir, "shell")
	// Its input not read for 10 s, then all of it, as typed.
	if err := os.WriteFile(script, []byte("#!/bin/sh\nstty raw -echo; sleep 10; exec cat > "+out+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := pty.Start(script)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p := s.Pid(); p > 0 {
			_ = syscall.Kill(p, syscall.SIGKILL)
		}
		_ = s.Close()
		_ = s.Wait()
	})
	go func() {
		b := make([]byte, 4096)
		for {
			if _, err := s.Read(b); err != nil {
				return
			}
		}
	}()
	a.term = s
	shellExit := make(chan struct{})
	done := make(chan struct{})
	go func() { _ = a.serveRelay(shellExit); close(done) }()
	t.Cleanup(func() {
		close(shellExit)
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("the agent's reconnect loop did not end with the session")
		}
	})

	first := r.nextAuth(t, 5*time.Second, "the first connection")
	watching(t, a, first, a.buf.LatestSeq())
	typing(t, a) // output going on: the link pinged every second
	time.Sleep(1500 * time.Millisecond)

	// A 24 KB paste in twelve pieces, past the terminal's 4 KB input buffer.
	var want strings.Builder
	for n := uint64(1); n <= 12; n++ {
		p := fmt.Sprintf("P%02d", n) + strings.Repeat(string(rune('a'+n)), 2000)
		want.WriteString(p)
		first.asViewer(t, fromViewer(t, v, protocol.Message{Type: protocol.TypeData, Data: p, Seq: n}))
	}
	read := func() string { b, _ := os.ReadFile(out); return string(b) }
	deadline := time.Now().Add(20 * time.Second)
	for len(read()) < want.Len() && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if socks, authed, online, offline := r.counts(); socks != 1 || authed != 1 || online != 0 || offline != 0 {
		t.Errorf("%d sockets dialled, %d authenticated, online told %d times, offline %d, while the program was not reading; want the one socket throughout", socks, authed, online, offline)
	}
	if got := read(); got != want.String() {
		t.Errorf("typed %d bytes (want %d, each piece once, in order); ends %q", len(got), want.Len(), got[max(0, len(got)-20):])
	}
}

// A paste into a program not reading, and the link goes dark mid-paste: the
// page, told the agent is back, handshakes again, links its new stream to
// its old count (term_link), and once that is answered, sends again every
// piece not acknowledged, on the new socket. The link is answered at once,
// whatever the program does, and every piece is typed exactly once, in
// order, when the program reads. Before, typing held termIn.mu on the reader
// while the program did not read: the link waited behind it, past the
// page's TERM_LINK_WAIT_MS, so the page kept the pieces for the person
// (undelivered) instead of sending them again, and the ones the old socket
// had brought but not typed were never typed.
func TestUnacknowledgedInputGoesAgainOnTheNewSocketAndIsTypedOnce(t *testing.T) {
	const termLinkWait = 2500 * time.Millisecond // the page's TERM_LINK_WAIT_MS
	r := newFakeRelay(t)
	a, v := sealedPair(t)
	a.buf = newScrollback(scrollbackBytes)
	a.sessionID = "LINKAGIN"
	a.token = "link-again-token"
	dir := t.TempDir()
	out := filepath.Join(dir, "keys")
	script := filepath.Join(dir, "shell")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nstty raw -echo; sleep 10; exec cat > "+out+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := pty.Start(script)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p := s.Pid(); p > 0 {
			_ = syscall.Kill(p, syscall.SIGKILL)
		}
		_ = s.Close()
		_ = s.Wait()
	})
	go func() {
		b := make([]byte, 4096)
		for {
			if _, err := s.Read(b); err != nil {
				return
			}
		}
	}()
	a.term = s
	shellExit := make(chan struct{})
	done := make(chan struct{})
	go func() { _ = a.serveRelay(shellExit); close(done) }()
	t.Cleanup(func() {
		close(shellExit)
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("the agent's reconnect loop did not end with the session")
		}
	})

	first := r.nextAuth(t, 5*time.Second, "the first connection")
	a.noteStreamViewer(v.seal.stream, "tab-again")
	watching(t, a, first, a.buf.LatestSeq())
	typing(t, a)
	time.Sleep(1500 * time.Millisecond)
	var want strings.Builder
	pieces := make([]string, 13)
	for n := uint64(1); n <= 12; n++ {
		pieces[n] = fmt.Sprintf("A%02d", n) + strings.Repeat(string(rune('a'+n)), 2000)
		want.WriteString(pieces[n])
		first.asViewer(t, fromViewer(t, v, protocol.Message{Type: protocol.TypeData, Data: pieces[n], Seq: n}))
	}
	time.Sleep(500 * time.Millisecond)
	darken(a, first) // mid-paste, the program still not reading
	second := r.nextAuth(t, 8*time.Second, "after the link went dark")

	// The page: a new handshake, its stream linked to the old count.
	ns, w := handshake(t, a)
	a.noteStreamViewer(ns, "tab-again")
	asked := time.Now()
	second.asViewer(t, fromViewer(t, w, protocol.Message{Type: protocol.TypeTermLink, Data: fmt.Sprintf(`{"from": %d}`, v.seal.stream)}))
	answered := time.Duration(0)
	for deadline := time.Now().Add(termLinkWait); time.Now().Before(deadline) && answered == 0; {
		select {
		case m := <-second.in:
			if m.Type == protocol.TypeTermLink || (m.Type == protocol.TypeSealed && m.Inner == protocol.TypeTermLink) {
				answered = time.Since(asked)
			}
		case <-time.After(50 * time.Millisecond):
		}
	}
	if answered == 0 {
		t.Errorf("the link was not answered within the page's %s: it keeps the unacknowledged keys for the person instead of sending them again", termLinkWait)
	} else {
		// Answered: every piece not acknowledged goes again, on the new stream.
		for n := uint64(1); n <= 12; n++ {
			second.asViewer(t, fromViewer(t, w, protocol.Message{Type: protocol.TypeData, Data: pieces[n], Seq: n}))
		}
	}
	read := func() string { b, _ := os.ReadFile(out); return string(b) }
	deadline := time.Now().Add(20 * time.Second)
	for len(read()) < want.Len() && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)
	if got := read(); got != want.String() {
		t.Errorf("typed %d bytes; want %d, each piece once, in order (ends %q)", len(got), want.Len(), got[max(0, len(got)-20):])
	}
}

// A second socket that connects just as the first connection ends (the
// watcher, stopping, takes the hedge's win) is closed as it is, never
// authenticated: the reconnect loop dials and authenticates once, so the
// viewers are told the agent is online once, and the input they send again
// is typed once. Before, the switch authenticated it, found the connection
// gone and closed it, and the reconnect authenticated again: online twice.
func TestASwitchWhoseConnectionHasEndedAuthenticatesNothing(t *testing.T) {
	r := newFakeRelay(t)
	a, v := sealedPair(t)
	a.buf = newScrollback(scrollbackBytes)
	a.sessionID = "LINKENDS"
	a.token = "link-ends-token"
	keys := linkKeys(t, a)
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
	piece := func(n uint64) protocol.Message {
		return fromViewer(t, v, protocol.Message{Type: protocol.TypeData, Data: fmt.Sprintf("k%d", n), Seq: n})
	}

	first := r.nextAuth(t, 5*time.Second, "the first connection")
	first.asViewer(t, piece(1))
	waitFor(t, 5*time.Second, "the first piece typed", func() bool { return keys() == "k1" })
	link := a.relayLinkNow.Load()
	if link == nil {
		t.Fatal("no link watched the first connection")
	}

	// The first connection ends (its socket closed at the relay) ...
	_ = first.c.Close()
	waitFor(t, 5*time.Second, "the first connection's end", func() bool { return a.relayLinkNow.Load() != link })
	// ... just as a second socket its hedge dialled has connected.
	c, err := a.dialRelay(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	link.switchTo(relayHandoff{conn: c}, &relayHedge{began: time.Now()})

	again := r.nextAuth(t, 5*time.Second, "the reconnect")
	again.asViewer(t, piece(1))
	again.asViewer(t, piece(2))
	deadline := time.Now().Add(5 * time.Second)
	for len(keys()) < len("k1k2") && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(1500 * time.Millisecond)

	if got := keys(); got != "k1k2" {
		t.Errorf("typed %q; want each piece once: %q", got, "k1k2")
	}
	r.mu.Lock()
	online := r.online
	socks := append([]*fakeSock(nil), r.socks...)
	r.mu.Unlock()
	if online != 1 {
		t.Errorf("the viewers were told the agent is online %d times; want once, for the reconnect", online)
	}
	if len(socks) < 3 {
		t.Fatalf("%d sockets reached the relay; want the first, the second and the reconnect", len(socks))
	}
	if socks[1].authed.Load() {
		t.Error("the second socket authenticated after its connection had ended")
	}
	select {
	case <-socks[1].ended:
	case <-time.After(2 * time.Second):
		t.Error("the second socket was left open")
	}
}

// Two relay sockets read at once, as in the moment of a switch (the first
// socket's reader still taking what it had buffered while the second's
// starts), carrying the same numbered input in any order, sealed again or
// byte for byte: each piece is typed once, in order. Nothing here is new to
// the switch: runReader, the sealed counter and termOrder are as before it.
func TestInputOnTwoSocketsAtOnceIsTypedOnce(t *testing.T) {
	a, v := sealedPair(t)
	keys := linkKeys(t, a)
	piece := func(n uint64) protocol.Message {
		return fromViewer(t, v, protocol.Message{Type: protocol.TypeData, Data: fmt.Sprintf("k%d", n), Seq: n})
	}
	pair := func() *websocket.Conn {
		srv := make(chan *websocket.Conn, 1)
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			c, err := (&websocket.Upgrader{}).Upgrade(w, req, nil)
			if err != nil {
				return
			}
			srv <- c
			for {
				if _, _, err := c.ReadMessage(); err != nil {
					return
				}
			}
		}))
		t.Cleanup(ts.Close)
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		go func() { _ = a.runReader(c, make(chan uint64, 8)) }()
		return <-srv
	}
	one, two := pair(), pair()
	write := func(c *websocket.Conn, m protocol.Message) {
		raw, _ := json.Marshal(m)
		_ = c.WriteMessage(websocket.TextMessage, raw)
	}
	write(one, piece(1))
	waitFor(t, 5*time.Second, "the first piece typed", func() bool { return keys() == "k1" })

	// The first socket has what the viewer sent before the switch, in the
	// order it sealed it; the second, the same pieces again (the viewer
	// sends what it has not seen confirmed, sealed anew, after), led by a
	// few of the first socket's own frames byte for byte. Each socket keeps
	// its order; the two are read at once, at their own pace.
	const last = 12
	var old, again []protocol.Message
	for n := uint64(2); n <= last; n++ {
		old = append(old, piece(n))
	}
	again = append(again, old[:3]...)
	for n := uint64(2); n <= last; n++ {
		again = append(again, piece(n))
	}
	var wg sync.WaitGroup
	for _, side := range []struct {
		c  *websocket.Conn
		ms []protocol.Message
	}{{one, old}, {two, again}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, m := range side.ms {
				write(side.c, m)
				time.Sleep(time.Duration(rand.IntN(300)) * time.Microsecond)
			}
		}()
	}
	wg.Wait()
	var want strings.Builder
	for n := 1; n <= last; n++ {
		fmt.Fprintf(&want, "k%d", n)
	}
	// Pieces that came past a gap are held until it fills, or termHoldMax.
	deadline := time.Now().Add(termHoldMax + 3*time.Second)
	for len(keys()) < want.Len() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if got := keys(); got != want.String() {
		a.termIn.mu.Lock()
		t.Errorf("typed %q from two sockets at once; want each piece once, in order: %q (typed through %v, held %v)", got, want.String(), a.termIn.last, a.termIn.held)
		a.termIn.mu.Unlock()
	}
}
