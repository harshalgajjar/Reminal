// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"testing"
)

// Claude Code 2.1.346 (from its strings, not a recorded screen): the
// organization sign-in has ended, so Claude Code starts no new session until
// the person signs in again. Two forms, each longer than a row, read as a whole
// paragraph: the notice whole (wrapped as a screen draws it, alone or under the
// input box) is a sign-in problem; the same words carried on or quoted in an
// answer, and the opening sentence on its own, are not.
func TestClaudeEndedOrganizationSignInIsASignIn(t *testing.T) {
	forms := []string{
		"Your earlier sign-in to your organization has ended. Claude Code does not start new sessions. To sign in again, run /login. If you cannot sign in again, ask your administrator for help.",
		"Your earlier sign-in to your organization has ended. Claude Code does not start new sessions. To sign in again, run claude auth login. If you cannot sign in again, ask your administrator for help.",
		"Your earlier sign-in to your organization has ended. To start new Claude Code sessions, run /login from an interactive terminal to authenticate.",
	}
	box := "\n\n────────────────────────────────────────\n❯ \n────────────────────────────────────────\n  ? for shortcuts"
	wrap := func(s string, w int) string {
		out, row := "", ""
		for _, word := range splitWords(s) {
			if len(row)+len(word)+1 > w && row != "" {
				out += row + "\n     "
				row = ""
			}
			if row != "" {
				row += " "
			}
			row += word
		}
		return out + row
	}
	for fi, words := range forms {
		for _, c := range []struct {
			name, screen string
			want         bool
		}{
			{"its notice, wrapped at 80, under the box", "  ⎿  " + wrap(words, 72) + box, true},
			{"its notice, wrapped at 120, under the box", "  ⎿  " + wrap(words, 112) + box, true},
			{"its notice, alone on screen", "  ⎿  " + wrap(words, 72), true},
			{"carried on in an answer", "● " + wrap(words+" So I ran it and the session started again.", 112) + box, false},
			{"quoted in an answer", "● It said \"" + wrap(words, 100) + "\" and then I signed in." + box, false},
		} {
			name := fmt.Sprintf("form %d: %s", fi+1, c.name)
			if got := harnessProblemIn(harnessTail(c.screen, harnessRows), "claude"); got != c.want {
				t.Errorf("%s: read as a sign-in problem %v, want %v:\n%s", name, got, c.want, c.screen)
			}
		}
	}

	// The opening sentence on its own is not the whole notice, so it is not
	// read — on a notice row (an incomplete paragraph) or in an agent's answer.
	// And notices that stay negative: a login-expiry warning while still signed
	// in, and /resume's note about signing in to resume.
	for _, c := range []struct {
		name, screen string
		want         bool
	}{
		{"opening sentence alone on a notice row", "  ⎿  Your earlier sign-in to your organization has ended." + box, false},
		{"opening sentence alone in an answer", "● Your earlier sign-in to your organization has ended." + box, false},
		{"login-expiry warning, still signed in", "  ⎿  Your login expires in 3 days · run /login to renew" + box, false},
		{"resume note", "  ⎿  " + wrap("To resume it, you can sign in to that organization with no API key or token set in its place, or start a new conversation.", 72) + box, false},
	} {
		if got := harnessProblemIn(harnessTail(c.screen, harnessRows), "claude"); got != c.want {
			t.Errorf("%s: read as a sign-in problem %v, want %v:\n%s", c.name, got, c.want, c.screen)
		}
	}
}
