// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import "testing"

// Claude Code 2.1.346 (from its strings, not a recorded screen): an
// organization not set up for another provider, so Claude Code cannot start.
// Longer than a row is read at, it is read as a paragraph: its notice whole,
// wrapped as a screen draws it, is a sign-in problem; the same words carried
// on or quoted in an answer are not.
func TestClaudeOrganizationNotSetUpForAProviderIsASignIn(t *testing.T) {
	const words = "Claude Code did not sign you in. The account or organization that you chose is not set up to use Claude through another provider (Amazon Bedrock, Google Vertex AI, Microsoft Foundry or a gateway). Claude Code still cannot start. Sign in again and choose the organization that your administrators manage in Anthropic's Enterprise Admin Console. If you cannot, ask your administrator for help."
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
	for _, c := range []struct {
		name, screen string
		want         bool
	}{
		{"its notice, wrapped at 80", "  ⎿  " + wrap(words, 72) + box, true},
		{"its notice, wrapped at 120", "  ⎿  " + wrap(words, 112) + box, true},
		{"carried on in an answer", "● " + wrap(words+" So I signed in with the other organization and it started.", 112) + box, false},
		{"quoted in an answer", "● It said \"" + wrap(words, 100) + "\" and then I fixed it." + box, false},
	} {
		if got := harnessProblemIn(harnessTail(c.screen, harnessRows), "claude"); got != c.want {
			t.Errorf("%s: read as a sign-in problem %v, want %v:\n%s", c.name, got, c.want, c.screen)
		}
	}
}

func splitWords(s string) []string {
	var out []string
	w := ""
	for _, r := range s {
		if r == ' ' {
			if w != "" {
				out = append(out, w)
			}
			w = ""
			continue
		}
		w += string(r)
	}
	if w != "" {
		out = append(out, w)
	}
	return out
}
