// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reminal/internal/crypto"
)

// A session's copy of its screen that failed is made again, fresh, from the
// output that follows it: joins, the login and limit reads and transcripts
// come back, instead of going without it for the rest of the session. What
// came before is not replayed into it (it may be what broke the last one).
// One that fails again soon after waits, longer each time, before the next,
// so an output that breaks every copy cannot keep making them. Each drop
// leaves one line, with its cause, in the session's events log. The person
// at the terminal is told nothing of a copy made good at once, and once,
// in words of theirs, when a copy made again fails too.
func TestADroppedScreenIsRebuiltAndBacksOff(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	was := screenNotify
	var notices []string
	screenNotify = func(n string) { notices = append(notices, n) }
	t.Cleanup(func() { screenNotify = was })
	now := time.Now()
	wasNow := screenNow
	screenNow = func() time.Time { return now }
	t.Cleanup(func() { screenNow = wasNow })

	key, _ := crypto.NewSessionKey()
	box, _ := crypto.NewBox(key)
	a := handoverAgent(t, box)
	t.Cleanup(a.closeScreen)
	// What a join is made from: the copy's history and its screen.
	copyText := func() string {
		a.screenMu.Lock()
		defer a.screenMu.Unlock()
		if a.screen == nil {
			return ""
		}
		return stripANSI(strings.Join(a.screen.History(), "\n") + "\n" + a.screen.Render())
	}
	shows := func(what string) bool { return strings.Contains(copyText(), what) }
	fail := func() {
		t.Helper()
		failScreen(a)
		a.record([]byte("MARKBROKEN\r\n"))
		if a.haveScreen() {
			t.Fatal("the failed screen was kept")
		}
	}

	a.record([]byte("MARKOLD\r\n"))
	fail()
	if frame, _ := a.snapshotFrame(); frame != "" {
		t.Fatal("a join was painted from a dropped copy")
	}
	a.record([]byte("after\r\n"))
	if !a.haveScreen() {
		t.Fatal("no copy of the screen was made again after the first failure")
	}
	if !shows("after") || shows("MARKOLD") {
		t.Errorf("the copy made again is not of the output from then on alone: %q", copyText())
	}
	if frame, _ := a.snapshotFrame(); frame == "" {
		t.Error("a join is not painted from the copy made again")
	}

	if len(notices) != 0 {
		t.Errorf("the person at the terminal was told of a copy made good at once: %q", notices)
	}

	// Failing again soon after: none until a wait, longer each time.
	for i, wait := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute} {
		fail()
		a.record([]byte("waiting\r\n"))
		if a.haveScreen() {
			t.Fatalf("failure %d: made again at once", i+2)
		}
		now = now.Add(wait - time.Second)
		a.record([]byte("still waiting\r\n"))
		if a.haveScreen() {
			t.Fatalf("failure %d: made again before its wait of %v", i+2, wait)
		}
		now = now.Add(time.Second)
		a.record([]byte("back\r\n"))
		if !a.haveScreen() {
			t.Fatalf("failure %d: not made again after its wait of %v", i+2, wait)
		}
	}

	// Long after the last one, a failure is made good at once again.
	now = now.Add(time.Hour)
	fail()
	a.record([]byte("again\r\n"))
	if !a.haveScreen() {
		t.Fatal("a failure long after the last was not made good at once")
	}

	if len(notices) != 1 || !strings.Contains(notices[0], "rebuilding this session's screen for viewers") || strings.Contains(notices[0], "test:") {
		t.Errorf("the person at the terminal was told %q; want once, when a copy made again failed too, without the error", notices)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".reminal", "restore", "events.log"))
	var drops []string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, "copy of the screen dropped") {
			drops = append(drops, l)
		}
	}
	if len(drops) != 5 {
		t.Fatalf("%d drops in the events log, want 5:\n%s", len(drops), b)
	}
	if !strings.Contains(drops[0], "write refused") {
		t.Errorf("the drop's cause is not in its line: %s", drops[0])
	}
	if strings.Contains(string(b), "MARKOLD") || strings.Contains(string(b), "MARKBROKEN") {
		t.Error("the screen's content is in the events log")
	}
}
