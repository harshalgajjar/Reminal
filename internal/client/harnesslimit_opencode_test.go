// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// OpenCode 1.19.6 at its Go plan's usage limit retries the turn until the
// limit resets, its status row under the input box saying so, the spinner
// at its start ("■■Usage limit reached. It will reset in 3 hours 20
// minutes. To continue using …", then "[retrying in 3h 19m attempt #1]"):
// recorded against a stand-in answering 429 GoUsageLimitError with a
// retry-after. It is held back for hours: limited, with when it resets.
func TestOpenCodeRetryingAtItsUsageLimitIsLimited(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", "opencode-golimit-retrying.txt"))
	if err != nil {
		t.Fatal(err)
	}
	tail := harnessTail(string(raw), harnessRowsFor("opencode"))
	hit, at := harnessLimitIn(tail, "opencode", limitTestNow)
	if !hit {
		t.Fatalf("its usage limit, retrying, was not read as a limit:\n%s", tail)
	}
	if want := limitTestNow.Add(3*time.Hour + 20*time.Minute); !at.Equal(want) {
		t.Errorf("resets at %v, want %v", at, want)
	}
	// The same words in an answer, not on its status row: not a limit.
	answer := "     Usage limit reached. It will reset in 3 hours 20 minutes. [retrying in 3h attempt #1]\n" +
		"  ┃\n  ┃  Build · fake model fake\n  ╹▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀\n   ~/p  ctrl+p commands"
	if hit, _ := harnessLimitIn(harnessTail(answer, harnessRowsFor("opencode")), "opencode", limitTestNow); hit {
		t.Errorf("an answer's words read as the limit")
	}
}
