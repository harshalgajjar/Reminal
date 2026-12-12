// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Claude Code 2.1.341, its trial ended, draws a question in place of its
// input box: "Your Claude Code trial has ended." / "What do you want to do?"
// / "1. Upgrade to Max or Ultra" / "2. Add funds to continue with usage
// credits" / "enter to confirm · esc to cancel". Recorded from the CLI itself
// (testdata/claude-trial-2.1.341). Only the person can answer it: it reads as
// waiting for them. Once Esc closed it (-esc) nothing is left of it, and the
// session is back at an empty box.
func TestClaude2341TrialEndedWaitsForYou(t *testing.T) {
	for _, tc := range []struct {
		name   string
		state  string
		asking bool
	}{
		{"trial-ended", "input", true},
		{"trial-ended-esc", "done", false},
	} {
		for _, sz := range claudeAutoModeSizes {
			t.Run(fmt.Sprintf("%s-%dx%d", tc.name, sz[0], sz[1]), func(t *testing.T) {
				render := claudeRecordedScreen(t, "claude-trial-2.1.341", tc.name, sz[0], sz[1]).screen.Render()
				if shown := strings.Contains(render, "Your Claude Code trial has ended."); shown != tc.asking {
					t.Fatalf("the recording shows the question: %v, want %v", shown, tc.asking)
				}
				state, asking := attnReadScreen("claude", true, render, 60000, time.Minute, true)
				if state != tc.state || asking != tc.asking {
					t.Errorf("screen: %q (asking %v), want %q (asking %v)", state, asking, tc.state, tc.asking)
				}
			})
		}
	}
}
