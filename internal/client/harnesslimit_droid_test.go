// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"testing"
)

// Droid 1.31.0 stops a turn when its free usage is used up: a system
// message in its conversation, "You're out of free usage." and what to do
// next under it ("To keep going:", then its two ways). Recorded in Docker
// at 120 and 80 columns, its service answered by a stand-in with the code
// it sends then (testdata/harness-screens/droid-free-usage*.txt). The
// service's own words under the same headline, and its banner over the
// input box with no plan and no key of its own ("No plan yet. To get
// replies, …"), are from its bundle's strings, drawn the same way.
const droidFrame = "\n\n Auto (Med) · allow reversible commands                    Opus 5.5 (Medium)\n" +
	"╭──────────────────────────────────────╮\n│ >                                    │\n╰──────────────────────────────────────╯\n? for help"

func TestDroidFreeUsageStopIsALimit(t *testing.T) {
	for _, name := range []string{"droid-free-usage", "droid-free-usage-80"} {
		raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		tail := harnessTail(string(raw), harnessRowsFor("droid"))
		for _, prog := range []string{"droid", ""} {
			if hit, _ := harnessLimitIn(tail, prog, limitTestNow); !hit {
				t.Errorf("%s (as %q): its free usage stop was not read as a limit", name, prog)
			}
		}
		if hit, _ := harnessLimitIn(tail, "claude", limitTestNow); hit {
			t.Errorf("%s: read as another agent's limit", name)
		}
	}
	for _, s := range []string{
		// The service's own words under the headline, and wrapped.
		"   say hi\n\n●  You're out of free usage.\n   Connect ChatGPT or add your own API key to keep going." + droidFrame,
		"   hi\n\n●  You're out of free usage.\n   Connect ChatGPT or add your own API\n   key to keep going." + droidFrame,
		// Its banner with no plan, over the input box, and wrapped.
		"\n No plan yet. To get replies, add your own API key with /model → Manage custom models, or subscribe with /billing." + droidFrame,
		"\n No plan yet. To get replies, add your own API key with /model →\n Manage custom models, or subscribe with /billing." + droidFrame,
	} {
		tail := harnessTail(s, harnessRowsFor("droid"))
		for _, prog := range []string{"droid", ""} {
			if hit, _ := harnessLimitIn(tail, prog, limitTestNow); !hit {
				t.Errorf("as %q: not read as a limit:\n%s", prog, s)
			}
		}
	}
}

// An agent's sentence about free usage, the headline alone or run on into
// words of its own, a quote, a person's message, or droid's words under
// another agent are not a limit.
func TestDroidFreeUsageStopIsOnlyItsOwnRows(t *testing.T) {
	for _, c := range []struct{ prog, screen, why string }{
		{"droid", "   why?\n\n●  You're out of free usage on this plan, so I switched to my own key." + droidFrame, "a sentence that goes on"},
		{"droid", "   why?\n\n●  The free usage ran out yesterday; I added a key and carried on." + droidFrame, "an answer about free usage"},
		{"droid", "   why?\n\n●  You're out of free usage." + droidFrame, "the headline alone"},
		{"droid", "   why?\n\n●  You're out of free usage.\n   To keep going, I added my own key." + droidFrame, "an answer that goes on"},
		{"droid", "   why?\n\n●  You're out of free usage.\n   To keep going: add your own key and send it again." + droidFrame, "its lead run on into words of its own"},
		{"droid", "   why?\n\n●  You're out of free usage.\n   Connect ChatGPT or add your own API key to keep going, it said." + droidFrame, "the service's words run on"},
		{"droid", "   why?\n\n●  It said You're out of free usage. To keep going: and stopped." + droidFrame, "quoted in an answer"},
		{"droid", "   why?\n   \"You're out of free usage.\n   To keep going:\"" + droidFrame, "a quoted string"},
		{"droid", "> You're out of free usage.\n  To keep going:" + droidFrame, "a person's message"},
		{"droid", "\n No plan yet. To get replies, add your own API key with /model → Manage custom models, or subscribe with /billing, the docs say." + droidFrame, "the banner's words run on"},
		{"droid", "\n No plan yet, so I used the free model." + droidFrame, "a sentence about a plan"},
		{"claude", "●  You're out of free usage.\n   To keep going:\n     • Use your own API key: /model → Manage custom models\n❯ ", "under another agent"},
	} {
		if hit, _ := harnessLimitIn(harnessTail(c.screen, harnessRowsFor(c.prog)), c.prog, limitTestNow); hit {
			t.Errorf("%s (%s): read as at its limit:\n%s", c.prog, c.why, c.screen)
		}
	}
}
