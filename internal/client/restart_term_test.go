// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/rand"
	"fmt"
	"strings"
	"testing"

	"reminal/internal/crypto"
	"reminal/internal/protocol"
)

// nextProcess is the agent a hot restart starts: a new session key, and
// what the process before handed over (env, "" for nothing). termEpoch is
// set as a fresh process's would be first.
func nextProcess(t *testing.T, env []string) *Agent {
	t.Helper()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := crypto.NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	termEpoch = "fresh-process"
	a := &Agent{sessionKey: key, box: box}
	for _, kv := range env {
		a.takeTermInput(strings.TrimPrefix(kv, envResumeTerm+"="))
	}
	return a
}

// handshake is a viewer's handshake with a: its stream, and the viewer.
func handshake(t *testing.T, a *Agent) (uint32, *Viewer) {
	t.Helper()
	shared := make([]byte, 32)
	_, _ = rand.Read(shared)
	exID := make([]byte, 16)
	_, _ = rand.Read(exID)
	info := a.sealInfoFor(1, shared, exID, "")
	w := &Viewer{box: a.box}
	if err := w.acceptSeal(a.sessionKey, shared, exID, info, true, ""); err != nil {
		t.Fatal(err)
	}
	return w.seal.stream, w
}

func linkOn(t *testing.T, a *Agent, w *Viewer, from uint32) {
	t.Helper()
	m, ok, _ := a.admit(fromViewer(t, w, protocol.Message{Type: protocol.TypeTermLink, Data: fmt.Sprintf(`{"from": %d}`, from)}))
	if !ok {
		t.Fatal("the sealed link was not admitted")
	}
	a.linkTermInput(nil, m.Stream, m.Data)
}

// A hot restart hands the typed input over: the next process says the same
// tag, issues no stream number again, links the tab's new stream to its old
// count, and so drops what was typed before the restart and types the rest
// once. Without the hand-over (the control) the same pieces sent again
// would be typed a second time, which is why the viewer used to send none.
func TestTypedInputGoesOnAcrossAHotRestart(t *testing.T) {
	saved := termEpoch
	t.Cleanup(func() { termEpoch = saved })
	termEpoch = "old-process"

	a, v := sealedPair(t)
	old := v.seal.stream
	a.noteStreamViewer(old, "tab-1")
	for n := uint64(1); n <= 3; n++ {
		if !a.termIn.take(old, n, false) {
			t.Fatalf("input %d was not typed before the restart", n)
		}
	}
	env := a.handOverTermInput()
	if len(env) != 1 || !strings.HasPrefix(env[0], envResumeTerm+"=") {
		t.Fatalf("hand-over env = %q", env)
	}

	for _, carry := range []bool{true, false} {
		var b *Agent
		if carry {
			b = nextProcess(t, env)
		} else {
			b = nextProcess(t, nil)
		}
		if got := termEpoch; carry != (got == "old-process") {
			t.Fatalf("carry %v: the next process's tag is %q", carry, got)
		}
		cur, w := handshake(t, b)
		if carry && cur <= old {
			t.Fatalf("the next process issued stream %d again (old stream %d)", cur, old)
		}
		b.noteStreamViewer(cur, "tab-1")
		linkOn(t, b, w, old)
		// The viewer sends again what it holds unacked, on its new stream:
		// 3 was typed (its ack lost to the restart), 4 and 5 were not.
		typed := []bool{b.termIn.take(cur, 3, false), b.termIn.take(cur, 4, false), b.termIn.take(cur, 5, false)}
		if carry && (typed[0] || !typed[1] || !typed[2]) {
			t.Errorf("handed over: pieces 3, 4, 5 typed %v, want false, true, true", typed)
		}
		if !carry && !typed[0] {
			t.Errorf("control: with nothing handed over, piece 3 was not typed again (typed %v): the test proves nothing", typed)
		}
	}
}

// A stream handed over is for linking and counting only: a frame sealed on
// it, under the process before's key, is refused by the next process.
func TestAStreamHandedOverTakesNoFrames(t *testing.T) {
	saved := termEpoch
	t.Cleanup(func() { termEpoch = saved })
	a, v := sealedPair(t)
	old := v.seal.stream
	a.noteStreamViewer(old, "tab-1")
	a.termIn.take(old, 1, false)
	b := nextProcess(t, a.handOverTermInput())
	if _, _ = handshake(t, b); !b.streamKnown(old) {
		t.Fatal("the stream handed over is not known to the next process")
	}
	if _, ok, _ := b.admit(fromViewer(t, v, protocol.Message{Type: protocol.TypeResize, Data: `{"cols":80,"rows":24}`})); ok {
		t.Fatal("a frame on a stream handed over was admitted")
	}
}

// Once handed over, this process types and acknowledges nothing more of the
// numbered input, so the next process's counts stay right; a restart that
// does not happen gives it back.
func TestHandingOverStopsTypingUntilTheRestartFails(t *testing.T) {
	saved := termEpoch
	t.Cleanup(func() { termEpoch = saved })
	a, v := sealedPair(t)
	s := v.seal.stream
	a.termIn.take(s, 1, false)
	a.handOverTermInput()
	enc, err := a.box.Encrypt([]byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.typeTermInput(s, 2, enc, termAckPath{}); err != nil {
		t.Fatal(err)
	}
	if got := a.termIn.last[s]; got != 1 {
		t.Fatalf("a piece read after the hand-over was counted (last %d, want 1)", got)
	}
	a.resumeTermInput()
	a.termIn.mu.Lock()
	over := a.termIn.handedOver
	a.termIn.mu.Unlock()
	if over {
		t.Fatal("a restart that did not happen left input handed over")
	}
}

// What is handed over is bounded, the counts most recently used kept, and
// nothing that does not parse is taken.
func TestTheHandOverIsBounded(t *testing.T) {
	saved := termEpoch
	t.Cleanup(func() { termEpoch = saved })
	a, _ := sealedPair(t)
	for i := 0; i < 1000; i++ {
		s, _ := handshake(t, a)
		a.noteStreamViewer(s, fmt.Sprintf("tab-%04d-%s", i, strings.Repeat("x", 24)))
		a.termIn.take(s, 1, false)
	}
	newest, _ := handshake(t, a)
	a.termIn.take(newest, 7, false)
	env := a.handOverTermInput()
	if n := len(env[0]); n > 64<<10 {
		t.Fatalf("the hand-over is %d bytes", n)
	}
	b := nextProcess(t, env)
	if len(b.termIn.last) != termCarryMax || b.termIn.last[newest] != 7 {
		t.Fatalf("carried %d counts (want %d), newest at %d (want 7)", len(b.termIn.last), termCarryMax, b.termIn.last[newest])
	}
	for _, junk := range []string{"", "not base64!", "e30"} {
		termEpoch = "fresh-process"
		c := &Agent{}
		c.takeTermInput(junk)
		if termEpoch != "fresh-process" || len(c.termIn.last) != 0 {
			t.Fatalf("junk %q was taken", junk)
		}
	}
}
