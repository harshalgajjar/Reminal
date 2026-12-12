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

// More of Claude Code 2.1.341's walls that stop a session until a person
// acts, each in testdata/claude-rest-2.1.341 as the CLI itself drew it at
// 80x24 and 120x40 (<case>-<cols>x<rows>.ansi):
//   - onhold-400: the service turning a message away with a 400 whose error
//     is "account_on_hold" ("∷ API Error: 400 account_on_hold"). It has a
//     sign-in and the account behind it is held: nothing goes through until
//     its owner acts, as with a subscription it cannot use
//     (claudeSubscriptionRefused), so it reads as a refused sign-in.
var claude2341Rest = map[string]struct {
	refused string // the CLI read as refusing its sign-in, "" for none
	rule    string // the health rule that reads it, "" for none
}{
	"onhold-400": {refused: "claude", rule: "key refused (claude)"},
}

var claude2341RestName = regexp.MustCompile(`^(.+)-(\d+)x(\d+)\.ansi$`)

func TestClaude2341RestWalls(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "claude-rest-2.1.341", "*.ansi"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no screens: %v", err)
	}
	restore := harnessNow
	defer func() { harnessNow = restore }()
	t0 := time.Date(2026, 12, 11, 17, 0, 0, 0, time.UTC)
	seen := map[string]int{}
	for _, f := range files {
		name := filepath.Base(f)
		m := claude2341RestName.FindStringSubmatch(name)
		if m == nil {
			t.Errorf("%s: not <case>-<cols>x<rows>.ansi", name)
			continue
		}
		want, ok := claude2341Rest[m[1]]
		if !ok {
			t.Errorf("%s: no expectation for %q", name, m[1])
			continue
		}
		seen[m[1]]++
		cols, _ := strconv.Atoi(m[2])
		rows, _ := strconv.Atoi(m[3])
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := testScreen(t, cols, rows)
		s.Write([]byte(strings.Join(strings.Split(strings.TrimRight(string(raw), "\n"), "\n"), "\r\n")))
		render := s.Render()
		plain := stripANSI(render)

		// The health reader, its rule named.
		tail := harnessHealthTail(plain, harnessRowsFor("claude"))
		rule := ""
		if _, flat := harnessKeyRefusedRowIn(tail, "claude"); flat != "" {
			rule = "key refused (claude)"
		}
		if rule == "" {
			_, _, rule = harnessProblemRowIn(tail, "claude")
		}
		if rule != want.rule {
			t.Errorf("%s: read by %q, want %q\n%s", name, rule, want.rule, tail)
		}

		// Not a limit.
		if limited, _ := harnessLimitIn(harnessTail(plain, harnessRowsFor("claude")), "claude", t0); limited {
			t.Errorf("%s: read as limited", name)
		}

		// And the session, once it has held.
		a := &Agent{}
		harnessNow = func() time.Time { return t0 }
		a.noteHarnessHealth(render, "claude", false)
		harnessNow = func() time.Time { return t0.Add(harnessDownFor + time.Second) }
		a.noteHarnessHealth(render, "claude", false)
		a.metaMu.Lock()
		down, refused := a.harness.down, a.harness.refused
		a.metaMu.Unlock()
		if down != (want.rule != "") || refused != want.refused {
			t.Errorf("%s: down=%v refused=%q, want down=%v refused=%q", name, down, refused, want.rule != "", want.refused)
		}
	}
	for c := range claude2341Rest {
		if seen[c] != 2 {
			t.Errorf("%s: %d screens in testdata, want both sizes", c, seen[c])
		}
	}
}

// The error reads only as Claude Code draws it: under its own mark, whole.
// Not an answer that quotes it, not a sentence that goes on, not the words
// typed at the prompt, not another 400.
func TestClaude2341RestWallsAreTheCLIsOwnOnly(t *testing.T) {
	box := "\n\n" + claudeBoxWith("")
	const onHold = "API Error: 400 account_on_hold"
	for _, mark := range []string{"∷", "⎿"} {
		screen := "❯ hello\n\n" + mark + " " + onHold + box
		if !harnessKeyRefusedBy(harnessHealthTail(screen, harnessRows), "claude") {
			t.Errorf("under %q: not read as refused:\n%s", mark, screen)
		}
	}
	for _, not := range []struct{ why, screen string }{
		{"an answer", "❯ what did it say?\n\n● " + onHold + box},
		{"carried on", "❯ hello\n\n∷ " + onHold + " was the error before the retry." + box},
		{"carried on, wrapped", "❯ hello\n\n∷ " + onHold + "\n  was the error before the retry." + box},
		{"quoted", "❯ hello\n\n∷ \"" + onHold + "\"" + box},
		{"another error", "❯ hello\n\n∷ API Error: 400 invalid_request" + box},
		{"typed at the prompt", "● Done.\n\n" + claudeBoxWith(onHold)},
	} {
		tail := harnessHealthTail(not.screen, harnessRows)
		if harnessKeyRefusedBy(tail, "claude") || harnessProblemIn(tail, "claude") {
			t.Errorf("on hold, %s: read as signed out:\n%s", not.why, not.screen)
		}
	}
}
