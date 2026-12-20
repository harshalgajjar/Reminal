// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// grownScreen is a screen whose terminal a long output grew, then a clear of
// its scrollback emptied.
func grownScreen(t *testing.T, extra string) *sessionScreen {
	t.Helper()
	s := testScreen(t, 200, 50)
	var b strings.Builder
	for i := 0; i < 30000; i++ {
		fmt.Fprintf(&b, "\x1b[3%dmline %d %s\x1b[0m\r\n", i%7+1, i, strings.Repeat("z", 150))
	}
	b.WriteString(extra + "\x1b[H\x1b[2J\x1b[3Jafter the clear\r\n$ ")
	if _, err := s.Write([]byte(b.String())); err != nil {
		t.Fatal(err)
	}
	return s
}

// A screen's terminal is made again once it has grown, and what it shows
// is the same; not again until it grows by as much more.
func TestAScreenRenewsItsGrownTerminal(t *testing.T) {
	s := grownScreen(t, "")
	before, history, cursor := s.Render(), strings.Join(s.History(), "\n"), s.CursorPosition()
	grown := s.t.MemorySize()
	if !s.Renew() {
		t.Fatalf("a terminal grown to %.1f MiB was not made again", float64(grown)/(1<<20))
	}
	if now := s.t.MemorySize(); now > grown/4 {
		t.Errorf("made again it holds %.1f MiB, grown %.1f", float64(now)/(1<<20), float64(grown)/(1<<20))
	}
	if s.Render() != before || strings.Join(s.History(), "\n") != history || s.CursorPosition() != cursor {
		t.Error("made again, the screen shows something else")
	}
	if s.Renew() {
		t.Error("made again at once, though it has not grown since")
	}
}

// A program that saved the cursor (DECSC, or SCOSC) may restore it later,
// and a terminal made again would not have it: such a screen keeps its own.
func TestAScreenWithASavedCursorKeepsItsTerminal(t *testing.T) {
	for _, save := range []string{"\x1b7", "\x1b[s"} {
		s := grownScreen(t, "\x1b[5;9H"+save)
		if s.Renew() {
			t.Errorf("%q: made again, losing the saved cursor", save)
		}
	}
	// Split across two writes, it is seen all the same.
	s := grownScreen(t, "")
	for _, p := range []string{"\x1b", "7"} {
		if _, err := s.Write([]byte(p)); err != nil {
			t.Fatal(err)
		}
	}
	if s.Renew() {
		t.Error("a save split across writes: made again, losing the saved cursor")
	}
}

// While a quiet session's screen is made again, its output and its joins
// wait on it only briefly: a full scrollback of indented output at 200
// columns took the screen for seconds, and output stalled the while.
func TestRenewingTheScreenHoldsItOnlyBriefly(t *testing.T) {
	s := testScreen(t, 200, 50)
	var b strings.Builder
	for i := 0; i < 30000; i++ {
		fmt.Fprintf(&b, "%s\x1b[3%dmline %d %s\x1b[0m\r\n", strings.Repeat(" ", 2+i%10), i%7+1, i, strings.Repeat("z", 150))
	}
	if _, err := s.Write([]byte(b.String())); err != nil {
		t.Fatal(err)
	}
	s.History() // a dump's read, as grows it
	a := &Agent{screen: s}
	defer func(f func()) { freeOSMemory = f }(freeOSMemory)
	freeOSMemory = func() {}
	done, waited := make(chan struct{}), make(chan time.Duration)
	go func() {
		var most time.Duration
		for {
			select {
			case <-done:
				waited <- most
				return
			default:
			}
			start := time.Now()
			a.screenMu.Lock()
			s.CursorPosition()
			a.screenMu.Unlock()
			most = max(most, time.Since(start))
			time.Sleep(time.Millisecond)
		}
	}()
	grown := s.t.MemorySize()
	start := time.Now()
	a.renewScreen()
	took := time.Since(start)
	close(done)
	wait := <-waited
	t.Logf("memory %.1f MiB, made again %.1f MiB in %v; the screen waited at most %v",
		float64(grown)/(1<<20), float64(s.t.MemorySize())/(1<<20), took, wait)
	if s.t.MemorySize() >= grown {
		t.Fatal("not made again")
	}
	if wait > 100*time.Millisecond {
		t.Errorf("the screen waited %v on the renew, want at most 100ms", wait)
	}
}

// Output written while the screen is made again is all shown, whether it
// came before the terminal was copied, while it was made again (and so not
// taken), or after.
func TestOutputWhileTheScreenIsRenewedIsKept(t *testing.T) {
	s, ctl := grownScreen(t, ""), grownScreen(t, "")
	renewed := make(chan bool)
	go func() { renewed <- s.Renew() }()
	for i := 0; i < 40; i++ {
		p := []byte(fmt.Sprintf("meanwhile %d\r\n", i))
		s.Write(p)
		ctl.Write(p)
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("made again: %v", <-renewed)
	if s.Render() != ctl.Render() || strings.Join(s.History(), "\n") != strings.Join(ctl.History(), "\n") ||
		s.CursorPosition() != ctl.CursorPosition() {
		t.Fatal("output written while it was made again is not shown")
	}
}
