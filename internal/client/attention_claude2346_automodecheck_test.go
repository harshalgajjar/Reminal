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

// claudeAutoModeCheckScreen draws a screen recorded from Claude Code 2.1.346
// (tmux capture-pane -e, testdata/claude-automode-check-2.1.346/<name>-<size>.ansi)
// into a terminal screen of that size and gives back the agent holding it,
// its hook having said "done".
func claudeAutoModeCheckScreen(t *testing.T, name string, cols, rows int) *Agent {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "claude-automode-check-2.1.346", fmt.Sprintf("%s-%dx%d.ansi", name, cols, rows)))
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

var claudeAutoModeCheckSizes = [][2]int{{80, 24}, {120, 40}}

// Claude Code 2.1.346 in auto mode (its default since 2.1.341) whose requests
// go through a gateway or endpoint that doesn't pass its safety check stops a
// turn with "Auto mode can't check actions in this session": paragraphs,
// with no option list, and under them "enter to stay in auto mode ·
// shift+tab to leave for accept edits mode and stop · esc to cancel" (wrapped
// at 80 columns). Its tool call waits until the person picks one. It must read
// as waiting for them, not done.
func TestClaudeAutoModeCheckWaitsForYou(t *testing.T) {
	for _, sz := range claudeAutoModeCheckSizes {
		t.Run(fmt.Sprintf("%dx%d", sz[0], sz[1]), func(t *testing.T) {
			a := claudeAutoModeCheckScreen(t, "check", sz[0], sz[1])
			render := a.screen.Render()
			if !strings.Contains(render, "Auto mode can't check actions in this session") {
				t.Fatal("the recording does not have the dialog")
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
				t.Errorf("speechBlocked = %q, want %q: voice would answer the dialog", got, speechAsking)
			}
		})
	}
}

// Not the dialog: the same session after Esc, its turn interrupted, back at
// an empty input box.
func TestClaudeAutoModeCheckDeclinedIsNotAQuestion(t *testing.T) {
	for _, sz := range claudeAutoModeCheckSizes {
		t.Run(fmt.Sprintf("%dx%d", sz[0], sz[1]), func(t *testing.T) {
			a := claudeAutoModeCheckScreen(t, "declined", sz[0], sz[1])
			render := a.screen.Render()
			if strings.Contains(render, "Auto mode can't check actions") {
				t.Fatal("the recording still has the dialog")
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
