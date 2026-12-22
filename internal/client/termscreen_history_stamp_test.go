// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

// A quiet session whose screen still moves (a clock, a spinner, a status
// line redrawn) formatted its whole scrollback again at every restore save:
// any write made History stale, though nothing had scrolled off. History is
// now kept while the scrollback's rows are the ones it was made from.

import (
	"fmt"
	"strings"
	"testing"
	"unsafe"
)

func historyScreen(t *testing.T) *sessionScreen {
	t.Helper()
	s, err := newSessionScreen(80, 24, 1000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for i := 0; i < 200; i++ {
		_, _ = s.Write([]byte(fmt.Sprintf("line %03d\r\n", i)))
	}
	return s
}

func TestARedrawnScreenDoesNotFormatTheHistoryAgain(t *testing.T) {
	s := historyScreen(t)
	h := s.History()
	if len(h) == 0 {
		t.Fatal("no history after 200 lines")
	}
	formatted := 0
	for i := 0; i < 10; i++ {
		_, _ = s.Write([]byte(fmt.Sprintf("\r\x1b[Kclock %02d", i))) // on the screen, nothing scrolls
		if got := s.History(); unsafe.SliceData(got) != unsafe.SliceData(h) {
			formatted++
			h = got
		}
	}
	if formatted > 0 {
		t.Errorf("10 redraws of the screen formatted the whole history %d times, want 0", formatted)
	}
}

// What does change the scrollback still shows in History.
func TestHistoryFollowsWhatScrollsOffAndAClear(t *testing.T) {
	s := historyScreen(t)
	before := s.History()
	_, _ = s.Write([]byte("\r\x1b[Knew line\r\n"))
	after := s.History()
	if len(after) != len(before)+1 || !strings.Contains(after[len(after)-1], "line 177") {
		t.Errorf("a line scrolled off: history %d lines ending %q, want %d ending in line 177", len(after), after[len(after)-1], len(before)+1)
	}
	for i := 0; i < 30; i++ {
		_, _ = s.Write([]byte("\r\n"))
	}
	if got := s.History(); !strings.Contains(strings.Join(got, "\n"), "new line") {
		t.Errorf("the line written last never reached the history: %q", got[max(0, len(got)-3):])
	}
	_, _ = s.Write([]byte("\x1b[3J"))
	if got := s.History(); len(got) != 0 {
		t.Errorf("after a clear the history still holds %d lines", len(got))
	}
}

// A re-wrap to another width is a new history.
func TestHistoryFollowsAResize(t *testing.T) {
	s := historyScreen(t)
	long := strings.Repeat("x", 70)
	for i := 0; i < 30; i++ {
		_, _ = s.Write([]byte(long + "\r\n"))
	}
	before := s.History()
	s.Resize(40, 24)
	after := s.History()
	if unsafe.SliceData(after) == unsafe.SliceData(before) {
		t.Error("a resize kept the history made at the old width")
	}
}
