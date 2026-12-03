// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"strings"
	"testing"
)

// Claude Code 2.1.335 turns a session away when it can't be resumed or its
// login can't be read: read as a sign-in problem, in a turn and when printed
// above the shell on exit — and an agent quoting it in a sentence of its own
// is not.
func TestClaudeResumeSignInIsSeen(t *testing.T) {
	bare := func(text string, width int) string {
		var rows []string
		row := ""
		for _, w := range strings.Fields(text) {
			if len(row)+len(w) > width && row != "" {
				rows = append(rows, strings.TrimRight(row, " "))
				row = ""
			}
			row += w + " "
		}
		return strings.Join(append(rows, strings.TrimRight(row, " ")), "\n")
	}
	notices := []string{
		"Not logged in, so this conversation can't be resumed. Log in to the organization it's from with claude auth login or /login, then resume it. If you are logged in, Claude Code couldn't read your login: unlock the keychain (on a Mac, security unlock-keychain) or fix access to the credentials file, then try again.",
		"To continue, exit, then sign in again to the organization this session began on, the same way you signed in before. Then, in this folder, rerun the command that started this session, with --resume and no prompt.",
	}
	box := "\n" + strings.Repeat("─", 40) + "\n❯\n" + strings.Repeat("─", 40) + "\n ⏵⏵ auto mode on"
	for _, text := range notices {
		for width := 40; width <= 200; width += 11 {
			// On exit, above a shell: read for the shell in front.
			exit := "me@box:~/work$ claude --resume\n" + bare(text, width) + "\nme@box:~/work$ "
			for _, prog := range []string{"", "zsh", "bash"} {
				if !harnessProblemIn(exit, prog) {
					t.Errorf("exit %.24s… at %d cols as %q: not read as a sign-in problem\n%s", text, width, prog, exit)
				}
			}
			// In a turn, Claude Code in front, drawn as its own notice.
			in := "● " + strings.ReplaceAll(bare(text, width), "\n", "\n  ") + box
			if !harnessProblemIn(in, "claude") {
				t.Errorf("in-session %.24s… at %d cols: not read as a sign-in problem\n%s", text, width, in)
			}
		}
		// Not an agent's own words about it.
		for _, not := range []struct{ why, screen, prog string }{
			{"carried on", strings.TrimSuffix(text, ".") + ", which is what the log says.\n$ ", ""},
			{"quoted", "\"" + text + "\"\n$ ", ""},
			{"quoted in a sentence", "The tool exits with \"" + text + "\" on a resume.\n$ ", ""},
			{"an answer's second row", "● It printed this and stopped:\n  " + text + "\n\n❯ ", "claude"},
			{"an answer, more rows under it", "● Here is the log:\n  " + text + "\n  I signed in again and it started.\n\n❯ ", "claude"},
			{"typed at a prompt", "❯ " + text, "claude"},
			{"a list item", "- " + text + "\n$ ", ""},
			{"a paraphrase", "Not logged in, I think — the session couldn't be resumed, so I ran /login.\n$ ", ""},
		} {
			if harnessProblemIn(not.screen, not.prog) {
				t.Errorf("%s (%.20s…) read as a sign-in problem, should not be:\n%s", not.why, text, not.screen)
			}
		}
	}
}

// Kiro CLI 3.8.1's signed-out line is read as a sign-in problem.
func TestKiro381SignInLineIsSeen(t *testing.T) {
	line := "You are not logged in. Please log in with `kiro-cli login`."
	screen := "  " + line + "\n\n> "
	if !harnessProblemIn(attentionProbeTail(screen, harnessRows), "kiro") {
		t.Errorf("Kiro 3.8.1's sign-in line not read as a sign-in problem:\n%s", screen)
	}
	if harnessProblemIn(attentionProbeTail("● I told them: "+line+"\n\n❯ ", harnessRows), "kiro") {
		t.Error("an agent quoting Kiro's sign-in line read as a sign-in problem")
	}
}
