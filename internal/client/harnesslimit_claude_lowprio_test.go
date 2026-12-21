// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"testing"
	"time"
)

// Claude Code 2.1.267's lower-priority mode ending, its notices taken from
// the installed binary's strings (2026-12-21): each but the move to extra
// usage leaves new messages waiting for the usage limit, so each is a usage
// limit (no rate kind), and none says when the limit resets. The last
// one's "again after <time>" is when lower-priority mode may be tried
// again, not the reset.
func TestHarnessLimitClaudeLowerPriorityEnded(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	for _, row := range []string{
		"Lower-priority mode ended · you have reached your weekly usage limit",
		"You've used this week's lower-priority allowance · lower-priority mode ended; it is offered again after your weekly limit resets",
		"Lower-priority mode is no longer available · it has ended; new messages wait for your usage limit to reset",
		"No room for lower-priority work for a while · lower-priority mode stopped; new messages wait for your usage limit to reset",
		"No room for lower-priority work for a while · lower-priority mode stopped; new messages wait for your usage limit to reset · /low-priority again after 3:10pm",
	} {
		screen := "  ⎿  " + row + "\n❯ "
		s := harnessLimitScan(screen, "claude", now)
		if s.n == 0 {
			t.Errorf("limit not seen in %q", screen)
			continue
		}
		if !s.at.IsZero() || s.rate != "" {
			t.Errorf("%q: resets %v, rate %q; want no reset time and a usage limit", screen, s.at, s.rate)
		}
		if hit, _ := harnessLimitIn(screen, "", now); !hit {
			t.Errorf("not seen with the program unknown: %q", screen)
		}
	}
	for _, screen := range []string{
		// Lower-priority mode ended for extra usage: the session goes on.
		"  ⎿  Extra usage is now covering your requests · lower-priority mode ended\n❯ ",
		// An answer quoting the notice and going on.
		"● Lower-priority mode ended · you have reached your weekly usage limit, it said, so I stopped there.\n❯ ",
		"● No room for lower-priority work for a while · lower-priority mode stopped; new messages wait for your usage limit to reset is the row it printed.\n❯ ",
	} {
		if s := harnessLimitScan(screen, "claude", now); s.n != 0 {
			t.Errorf("read as a limit: %q", screen)
		}
	}
}
