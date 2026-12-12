// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"strings"
	"testing"
)

// Claude Code 2.1.341, with its managed settings requiring remote settings
// (forceRemoteSettingsRefresh) and the fetch of them failing, exits before
// it starts: "Your organization requires remote managed settings to load,
// but they could not be loaded. This is a network or server problem, so
// signing in again won't help. Check your network connection, try again in
// a few minutes, or contact your administrator." (or, when only its policy
// limits failed, "… could not be loaded. Check your network connection or
// contact your administrator."). In its own words a sign-in won't help, so
// it is not a sign-out: the session is not read as logged out. Each screen
// in testdata/claude-settings-exit-2.1.341 was captured from the CLI itself
// at 80x24 and 120x40 with the shell in front after it.
func TestClaude2341SettingsExitIsNotASignIn(t *testing.T) {
	seen := map[string]int{}
	claudeRecordedScreens(t, "claude-settings-exit-2.1.341", func(name, kase, render string) {
		seen[kase]++
		if !strings.Contains(strings.Join(strings.Fields(stripANSI(render)), ""), "requiresremotemanagedsettingstoload,buttheycouldnotbeloaded.") {
			t.Errorf("%s: not the settings exit:\n%s", name, render)
		}
		tail := harnessHealthTail(stripANSI(render), harnessRowsFor(""))
		if _, flat, rule := harnessProblemRowIn(tail, ""); rule != "" {
			t.Errorf("%s: read as signed out by %q (%q):\n%s", name, rule, flat, tail)
		}
		if down, refused := harnessHeldOn(render, ""); down || refused != "" {
			t.Errorf("%s: down=%v refused=%q, want neither", name, down, refused)
		}
	})
	for _, c := range []string{"settings-unloaded", "policy-unloaded"} {
		if seen[c] != 2 {
			t.Errorf("%s: %d screens in testdata, want both sizes", c, seen[c])
		}
	}

	// The control: the exit that is a sign-in, drawn the same way, still is.
	claudeRecordedScreens(t, "claude-signin-2.1.341", func(name, kase, render string) {
		if kase != "forcelogin-unverified" {
			return
		}
		tail := harnessHealthTail(stripANSI(render), harnessRowsFor(""))
		if _, _, rule := harnessProblemRowIn(tail, ""); rule != "exit notice" {
			t.Errorf("%s: read by %q, want the exit notice:\n%s", name, rule, tail)
		}
		if down, _ := harnessHeldOn(render, ""); !down {
			t.Errorf("%s: not down", name)
		}
	})
}
