// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reminal/internal/session"
)

// Gemini CLI 0.74.1 with a turn the person cancelled (Esc): it says
// "ℹ Request cancelled." over its empty input box, and fires no hook — the
// "working" its BeforeAgent hook wrote stays. Recorded in Docker
// (2026-12-18): reminal said "working" for 90s after the cancel. The turn
// is over: done. A turn still under way (its spinner over the box) stays
// working, and a cancel a newer message has gone in under is not this
// turn's.
func TestGeminiCancelledTurnIsDone(t *testing.T) {
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	working := &session.HookState{State: "working", TS: time.Now().Add(-20 * time.Second)}
	state := func(render string) string {
		screen, asking := attnReadScreen("gemini", true, render, 10000, time.Hour, true)
		bottom := attentionProbeTail(render, attnPromptRows)
		got, _ := resolveAttn(screen, attnHookFor("gemini", render, working), time.Now().Add(-10*time.Second), time.Now().Add(-time.Hour),
			10000, asking, attnLooksBusy(bottom), true, true, attnEmptyBoxAtBottom(bottom), false)
		return got
	}
	cancelled := read("gemini-cancelled-80")
	if got := state(cancelled); got != "done" {
		t.Errorf("cancelled: %q, want done", got)
	}
	if got := state(read("gemini-working-80")); got != "working" {
		t.Errorf("under way: %q, want working", got)
	}
	box := strings.LastIndex(cancelled, "\n─") // the input box's top rule
	again := cancelled[:box] + "\n > and now this\n" + cancelled[box:]
	if got := state(again); got != "working" {
		t.Errorf("a new message under the cancel: %q, want working", got)
	}
	// Another CLI's screen with the same words: its own hook stands.
	if hs := attnHookFor("claude", cancelled, working); hs.State != "working" {
		t.Errorf("claude: hook read as %q", hs.State)
	}
}
