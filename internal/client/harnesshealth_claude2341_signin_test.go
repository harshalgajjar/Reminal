// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Claude Code 2.1.341 changed its sign-in wording: a subscription it cannot
// use ("∷ Claude Code can't use your Claude subscription, usually because a
// payment is past due · Pay or renew at …", and for a team or an enterprise
// plan "∷ Your organization has disabled Claude subscription access for
// Claude Code · …"), which turns every message away until the owner acts;
// and, as it exits, a token it could not check against the organization
// this machine's settings require ("Unable to verify organization for the
// current authentication token. …"). Each screen in
// testdata/claude-signin-2.1.341 was captured from the CLI itself at 80x24
// and 120x40 (<case>-<cols>x<rows>.ansi); the "-real" ones signed in to
// claude.ai the plain way, the others with a token. In the forcelogin
// screens the recording's last rows were the capture rig's own (its note
// that the CLI exited, and the text typed after); they are replaced with the
// shell prompt a terminal shows there, and the organization's id with a
// dummy one. Each is read as the session reads it: drawn into its screen,
// through the health reader, as the live agent would show it.
var claude2341SignIn = map[string]struct {
	prog    string // the program in front: "" once Claude Code has exited
	refused string // the CLI read as refusing its sign-in, "" for a sign-in to make
	rule    string // what reads it
}{
	"sub-pastdue":           {prog: "claude", refused: "claude", rule: "key refused (claude)"},
	"sub-pastdue-real":      {prog: "claude", refused: "claude", rule: "key refused (claude)"},
	"sub-disabled-team":     {prog: "claude", refused: "claude", rule: "key refused (claude)"},
	"sub-disabled-ent-real": {prog: "claude", refused: "claude", rule: "key refused (claude)"},
	"forcelogin-unverified": {prog: "", rule: "exit notice"},
}

var claudeRecordedName = regexp.MustCompile(`^(.+)-(\d+)x(\d+)\.ansi$`)

// claudeRecordedScreens draws each screen recorded from the CLI in
// testdata/<dir> (<case>-<cols>x<rows>.ansi) at its size, as the session
// holds it, and hands its case and the rendered screen to each.
func claudeRecordedScreens(t *testing.T, dir string, each func(name, kase, render string)) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", dir, "*.ansi"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no screens in %s: %v", dir, err)
	}
	for _, f := range files {
		name := filepath.Base(f)
		m := claudeRecordedName.FindStringSubmatch(name)
		if m == nil {
			t.Errorf("%s: not <case>-<cols>x<rows>.ansi", name)
			continue
		}
		cols, _ := strconv.Atoi(m[2])
		rows, _ := strconv.Atoi(m[3])
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := testScreen(t, cols, rows)
		s.Write([]byte(strings.Join(strings.Split(strings.TrimRight(string(raw), "\n"), "\n"), "\r\n")))
		each(name, m[1], s.Render())
	}
}

// harnessHeldOn is the session after a screen has held across
// harnessDownFor: down or not, and refused or not.
func harnessHeldOn(render, prog string) (down bool, refused string) {
	restore := harnessNow
	defer func() { harnessNow = restore }()
	t0 := time.Unix(1_800_000_000, 0)
	a := &Agent{}
	harnessNow = func() time.Time { return t0 }
	a.noteHarnessHealth(render, prog, false)
	harnessNow = func() time.Time { return t0.Add(harnessDownFor + time.Second) }
	a.noteHarnessHealth(render, prog, false)
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	return a.harness.down, a.harness.refused
}

func TestClaude2341SignInWallsReadAsSignedOut(t *testing.T) {
	seen := map[string]int{}
	claudeRecordedScreens(t, "claude-signin-2.1.341", func(name, kase, render string) {
		want, ok := claude2341SignIn[kase]
		if !ok {
			t.Errorf("%s: no expectation for %q", name, kase)
			return
		}
		seen[kase]++

		// The reader the agent goes by, its rule named.
		tail := harnessHealthTail(stripANSI(render), harnessRowsFor(want.prog))
		rule := ""
		if want.prog != "" {
			if _, flat := harnessKeyRefusedRowIn(tail, want.prog); flat != "" {
				rule = "key refused (" + want.prog + ")"
			}
		}
		if rule == "" {
			_, _, rule = harnessProblemRowIn(tail, want.prog)
		}
		if rule != want.rule {
			t.Errorf("%s: read by %q, want %q\n%s", name, rule, want.rule, tail)
			return
		}

		// And the session: down once the wall has held, and refused or not.
		if down, refused := harnessHeldOn(render, want.prog); !down || refused != want.refused {
			t.Errorf("%s: down=%v refused=%q, want down, refused=%q", name, down, refused, want.refused)
		}
	})
	for c := range claude2341SignIn {
		if seen[c] != 2 {
			t.Errorf("%s: %d screens in testdata, want both sizes", c, seen[c])
		}
	}
}

// The walls' words read only as Claude Code draws them: under its own mark
// ("∷", or "⎿" where it leads a notice), whole, at any width; not in an
// answer of the agent's ("● …"), nor carried on into a sentence of its own.
// The exit notice only with a shell in front, as the others of its kind.
func TestClaude2341SignInWallsAreTheCLIsOwnOnly(t *testing.T) {
	box := "\n\n" + claudeBoxWith("")
	wrap := func(mark, text string, width int) string {
		var rows []string
		row := mark + " "
		for _, w := range strings.Fields(text) {
			if len(row)+len(w) > width && strings.TrimSpace(row) != mark {
				rows = append(rows, strings.TrimRight(row, " "))
				row = strings.Repeat(" ", len([]rune(mark))+1)
			}
			row += w + " "
		}
		return strings.Join(append(rows, strings.TrimRight(row, " ")), "\n")
	}
	walls := []string{
		"Claude Code can't use your Claude subscription, usually because a payment is past due · Pay or renew at https://claude.ai/settings/billing (if you just paid, try again shortly), or use an Anthropic API key instead",
		"Your organization has disabled Claude subscription access for Claude Code · Use an Anthropic API key instead, or ask your admin to enable access",
	}
	for _, text := range walls {
		for _, mark := range []string{"∷", "⎿"} {
			for width := 40; width <= 240; width += 9 {
				screen := "❯ hello\n\n" + wrap(mark, text, width) + box
				if !harnessKeyRefusedBy(harnessHealthTail(screen, harnessRows), "claude") {
					t.Errorf("%.30s… under %q at %d columns: not read as refused:\n%s", text, mark, width, screen)
				}
			}
		}
		for _, not := range []struct{ why, screen string }{
			{"an answer", "❯ what did it say?\n\n● " + text + box},
			{"an answer, wrapped", "❯ what did it say?\n\n" + wrap("●", text, 80) + box},
			{"carried on", "❯ hello\n\n∷ " + text + ", so I switched to the API key." + box},
			{"carried on, wrapped", "❯ hello\n\n" + wrap("∷", text+", so I switched to the API key.", 80) + box},
			{"quoted", "❯ hello\n\n∷ \"" + text + "\"" + box},
			{"typed at the prompt", "● Done." + "\n\n" + claudeBoxWith(text)},
		} {
			tail := harnessHealthTail(not.screen, harnessRows)
			if harnessKeyRefusedBy(tail, "claude") || harnessProblemIn(tail, "claude") {
				t.Errorf("%.30s…, %s: read as signed out:\n%s", text, not.why, not.screen)
			}
		}
	}

	exit := "Unable to verify organization for the current authentication token.\nThis machine requires organization 00000000-0000-0000-0000-000000000000 but the token could not be validated.\nThis may be a network error, or the token may have been revoked.\nTry again, or run: claude auth login"
	for _, shell := range []string{"\nme@box:~/w$ ", "\n$ ", "\nwork % ", ""} {
		screen := "me@box:~/w$ claude\n" + exit + shell
		for _, prog := range []string{"", "bash", "zsh"} {
			if !harnessProblemIn(screen, prog) {
				t.Errorf("as %q: the exit notice was not read:\n%s", prog, screen)
			}
		}
		if harnessProblemIn(screen, "claude") {
			t.Errorf("with Claude Code in front, its exit notice was read:\n%s", screen)
		}
	}
	for _, not := range []struct{ why, screen string }{
		{"an answer", "❯ what did it print?\n\n● " + strings.ReplaceAll(exit, "\n", "\n  ") + box},
		{"carried on", strings.TrimSuffix(exit, "login") + "login, which is what the log shows.\n$ "},
		{"its first sentence alone", "Unable to verify organization for the current authentication token.\n$ "},
		{"quoted", "\"" + strings.ReplaceAll(exit, "\n", " ") + "\"\n$ "},
	} {
		for _, prog := range []string{"", "bash", "claude"} {
			if harnessProblemIn(not.screen, prog) {
				t.Errorf("%s, as %q: read as signed out:\n%s", not.why, prog, not.screen)
			}
		}
	}
}
