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

// Gemini CLI 0.74.1 asking to run a tool: its Notification hook writes
// "needs you". Dismissed with Esc, the tool is marked cancelled and
// "ℹ Request cancelled." sits over its empty input box; no hook fires.
// Recorded in Docker (2026-12-19): reminal said "needs you" for as long as
// it was left there, with nobody asked anything. The turn is over: done.
// The question itself, still on the screen, needs you.
func TestGeminiPermissionDismissedIsDone(t *testing.T) {
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	asked := &session.HookState{State: "input", TS: time.Now().Add(-45 * time.Second)}
	state := func(render string) string {
		screen, asking := attnReadScreen("gemini", true, render, 10000, time.Hour, true)
		bottom := attentionProbeTail(render, attnPromptRows)
		got, _ := resolveAttn(screen, attnHookFor("gemini", render, asked), time.Now().Add(-40*time.Second), time.Now().Add(-time.Hour),
			40000, asking, attnLooksBusy(bottom), true, true, attnEmptyBoxAtBottom(bottom), false)
		return got
	}
	if got := state(read("gemini-permission-esc-80")); got != "done" {
		t.Errorf("dismissed: %q, want done", got)
	}
	if got := state(read("gemini-permission-80")); got != "input" {
		t.Errorf("asking: %q, want input", got)
	}
}

// Copilot CLI 1.0.129 with a turn the person cancelled (ctrl+c): it says
// "● Operation cancelled by user" over its location row and input box, each
// conversation row edged by its sidebar's "┃", and fires no hook: the
// "working" its prompt hook wrote stays. Recorded in Docker (2026-12-19):
// reminal said "working" for about 90s after the cancel. The turn is over:
// done. A turn still under way stays working.
func TestCopilotCancelledTurnIsDone(t *testing.T) {
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	working := &session.HookState{State: "working", TS: time.Now().Add(-20 * time.Second)}
	state := func(render string) string {
		screen, asking := attnReadScreen("copilot", true, render, 10000, time.Hour, true)
		bottom := attentionProbeTail(render, attnPromptRows)
		got, _ := resolveAttn(screen, attnHookFor("copilot", render, working), time.Now().Add(-10*time.Second), time.Now().Add(-time.Hour),
			10000, asking, attnLooksBusy(bottom), false, true, attnEmptyBoxAtBottom(bottom), false)
		return got
	}
	if got := state(read("copilot-cancelled-80")); got != "done" {
		t.Errorf("cancelled: %q, want done", got)
	}
	if got := state(read("copilot-working-80")); got != "working" {
		t.Errorf("under way: %q, want working", got)
	}
}

// Qwen Code 0.30.6 asking to run a tool: its Notification hook writes
// "needs you". Dismissed with Esc, the tool's row is marked cancelled
// ("- Shell touch …", its "?" turned to "-") over its empty input box, and
// no hook fires. Recorded in Docker (2026-12-19): reminal said "needs you"
// for as long as it was left there. The turn is over: done. The question
// itself needs you; and a turn under way with a list in its answer above
// the box is not read as cancelled by it.
func TestQwenPermissionDismissedIsDone(t *testing.T) {
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	state := func(render string, hs *session.HookState) string {
		screen, asking := attnReadScreen("qwen", true, render, 10000, time.Hour, true)
		bottom := attentionProbeTail(render, attnPromptRows)
		got, _ := resolveAttn(screen, attnHookFor("qwen", render, hs), time.Now().Add(-40*time.Second), time.Now().Add(-time.Hour),
			40000, asking, attnLooksBusy(bottom), true, true, attnEmptyBoxAtBottom(bottom), false)
		return got
	}
	asked := &session.HookState{State: "input", TS: time.Now().Add(-45 * time.Second)}
	dismissed := read("qwen-permission-esc-80")
	if got := state(dismissed, asked); got != "done" {
		t.Errorf("dismissed: %q, want done", got)
	}
	if got := state(read("qwen-permission-80"), asked); got != "input" {
		t.Errorf("asking: %q, want input", got)
	}
	// Its turn's "working", over the same rows: a cancelled tool in a turn
	// that goes on is not the turn cancelled.
	working := &session.HookState{State: "working", TS: time.Now().Add(-20 * time.Second)}
	if hs := attnHookFor("qwen", dismissed, working); hs.State != "working" {
		t.Errorf("working: hook read as %q", hs.State)
	}
}
