// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reminal/internal/session"
)

// claudeAutoModeScreen draws a screen recorded from Claude Code 2.1.341
// (tmux capture-pane -e, testdata/claude-automode-2.1.341/<name>-<size>.ansi)
// into a terminal screen of that size and gives back the agent holding it,
// its hook having said "done".
func claudeAutoModeScreen(t *testing.T, name string, cols, rows int) *Agent {
	t.Helper()
	return claudeRecordedScreen(t, "claude-automode-2.1.341", name, cols, rows)
}

// claudeRecordedScreen is claudeAutoModeScreen for a recording in
// testdata/<dir>.
func claudeRecordedScreen(t *testing.T, dir, name string, cols, rows int) *Agent {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", dir, fmt.Sprintf("%s-%dx%d.ansi", name, cols, rows)))
	if err != nil {
		t.Fatal(err)
	}
	a, _, _ := speechAgent(t)
	a.speech.blocked = nil // the real check
	a.attnFG, a.attnState = "claude", "done"
	a.screen = testScreen(t, cols, rows)
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	_, _ = a.screen.Write([]byte(strings.Join(lines, "\r\n")))
	return a
}

var claudeAutoModeSizes = [][2]int{{80, 24}, {120, 40}}

// Claude Code 2.1.341 started with permissions.defaultMode "acceptEdits" (or
// "plan", or "default") in its settings asks first "Make auto mode your
// default permission mode?": a ❯-marked option list ("Yes, set auto mode as
// my default permission mode" / "No, keep accept edits") under a paragraph,
// and under them its key hints, "enter to confirm · esc to decline". A Return
// typed into it answers Yes. It read as done.
func TestClaudeAutoModeQuestionWaitsForYou(t *testing.T) {
	for _, name := range []string{"question", "question-no", "question-plan"} {
		for _, sz := range claudeAutoModeSizes {
			t.Run(fmt.Sprintf("%s-%dx%d", name, sz[0], sz[1]), func(t *testing.T) {
				a := claudeAutoModeScreen(t, name, sz[0], sz[1])
				render := a.screen.Render()
				if !strings.Contains(render, "Make auto mode your default permission mode?") {
					t.Fatal("the recording does not have the question")
				}
				state, asking := attnReadScreen("claude", true, render, 60000, time.Minute, true)
				if state != "input" || !asking {
					t.Errorf("screen: %q (asking %v), want input (asking)", state, asking)
				}
				hs := &session.HookState{State: "done", TS: time.Now().Add(-time.Minute)}
				if got, _ := resolveAttn(state, hs, time.Now().Add(-time.Minute), time.Time{}, 60000, asking, false, false, false, false, false); got != "input" {
					t.Errorf("with its hook at done: %q, want input", got)
				}
				if got := a.speechBlocked(); got != speechAsking {
					t.Errorf("speechBlocked = %q, want %q: voice would answer the question", got, speechAsking)
				}
			})
		}
	}
}

// Not the question: the same sessions once it was answered (Return on "No,
// keep accept edits") or declined (Esc), back at an empty box; a session that
// never asked, at rest and at work (its spinner's row ends "esc to
// interrupt"); and an answer of the agent's that quotes the question's hints
// in a sentence.
func TestClaudeAutoModeControlsAreNotAQuestion(t *testing.T) {
	for _, name := range []string{"answered", "declined-plan", "idle", "working", "prose"} {
		for _, sz := range claudeAutoModeSizes {
			t.Run(fmt.Sprintf("%s-%dx%d", name, sz[0], sz[1]), func(t *testing.T) {
				a := claudeAutoModeScreen(t, name, sz[0], sz[1])
				render := a.screen.Render()
				if strings.Contains(render, "Make auto mode your default permission mode?") {
					t.Fatal("the recording still has the question")
				}
				if state, asking := attnReadScreen("claude", true, render, 60000, time.Minute, true); state == "input" || asking {
					t.Errorf("screen: %q (asking %v), want it not asking", state, asking)
				}
				if got := a.speechBlocked(); got != "" {
					t.Errorf("speechBlocked = %q, want it allowed", got)
				}
			})
		}
	}
}

// The chooser's hints are read as the row it draws them in, not as words: a
// row of hint segments joined by " · ", under a ❯-marked option. Its notice
// for a key it dropped ("Not answered yet · ↑/↓ to choose · esc to decline",
// seen on a live screen of the same question) is such a row too. The same
// words in a sentence, a hint row with no option above it, and the working
// spinner's "esc to interrupt" are not.
func TestClaudeChooserHintRows(t *testing.T) {
	opts := "  ❯ Yes, set auto mode as my default permission mode\n    No, keep accept edits\n\n"
	for _, tc := range []struct {
		screen string
		want   bool
	}{
		{opts + "  enter to confirm · esc to decline", true},
		{opts + "  Not answered yet · ↑/↓ to choose · esc to decline", true},
		{opts + "  enter to confirm · esc to decline\n  Not answered yet · ↑/↓ to choose · esc to decline", true},
		// The words in a sentence, under a line the person sent.
		{"❯ what does the footer say?\n● It says enter to confirm · esc to decline, and nothing else.", false},
		{"❯ hello\n● Under it: \"Not answered yet · ↑/↓ to choose · esc to decline\".", false},
		// A hint row alone, with no option over it.
		{"● The chooser's footer, as drawn:\n\n  enter to confirm · esc to decline", false},
		// The working spinner's hint.
		{"❯ hello\n✻ Working… (esc to interrupt)\n  ⏵⏵ accept edits on · esc to interrupt", false},
	} {
		if got := attnLooksLikePrompt(tc.screen); got != tc.want {
			t.Errorf("asking=%v, want %v:\n%s", got, tc.want, tc.screen)
		}
	}
}
