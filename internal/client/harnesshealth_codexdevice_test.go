// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Codex 0.177's device-code sign-in (tui onboarding/auth/
// headless_chatgpt_login.rs at rust-v0.177.0, drawn as it renders it:
// testdata/harness-screens/codex-device.txt) reads as logged out, by Codex
// only; and its two steps alone, its heading scrolled off a short session,
// still do: its second step now ends "(expires in 15 minutes)", which the
// 0.167 row (no such ending) never matched.
func TestCodexDeviceCodeScreenAsItDrawsIt(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", "codex-device.txt"))
	if err != nil {
		t.Fatal(err)
	}
	screen := string(raw)
	if !harnessProblemIn(screen, "codex") {
		t.Error("its device-code screen was not read as logged out")
	}
	if harnessProblemIn(screen, "claude") {
		t.Error("Codex's device-code screen read as logged out for another CLI")
	}
	i := strings.Index(screen, "  1. Open this link")
	if i < 0 {
		t.Fatal("the fixture has no first step")
	}
	steps := screen[i:]
	if !harnessProblemIn(steps, "codex") {
		t.Errorf("its two steps, without the heading, were not read as logged out:\n%s", steps)
	}
	// An agent's own list with the same first step, and a second that only
	// starts like Codex's, is not it.
	for _, answer := range []string{
		"● Steps:\n  1. Open this link in your browser and sign in\n\n  2. Enter this one-time code after you are signed in (expires in 15 minutes), then tell me it worked.",
		"  2. Enter this one-time code after you are signed in (expires in 15 minutes)",
	} {
		if harnessProblemIn(answer+loginRowFrame, "codex") {
			t.Errorf("an answer read as Codex's device-code login:\n%s", answer)
		}
	}
}
