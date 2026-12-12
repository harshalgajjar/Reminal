// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Codex 0.177.3 with no key reaching its provider (recorded in Docker against
// a stand-in that answers 401, testdata/codex-401-0.177.3, at 80x24 and
// 120x40): "■ unexpected status 401 Unauthorized: Missing bearer or basic
// authentication in header, url: …", then its prompt again. It read as done
// (staging, 2026-12-12, its history filling the screen above the box). Its
// recorded rows, from its "›" line to its footer, with the blank rows a fresh
// session pads above the box taken out: a sign-in problem, read as one.
func TestCodexUnauthorizedReadsAsASignInProblem(t *testing.T) {
	for _, size := range []string{"80x24", "120x40"} {
		raw, err := os.ReadFile(filepath.Join("testdata", "codex-401-0.177.3", "refused-"+size+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		var rows []string
		for _, r := range strings.Split(string(raw), "\n") {
			if strings.TrimSpace(r) != "" {
				rows = append(rows, r)
			}
		}
		screen := strings.Join(rows, "\n")
		if !strings.Contains(screen, "■ unexpected status 401 Unauthorized: Missing bearer") {
			t.Fatalf("%s: the recording has no 401 row:\n%s", size, screen)
		}
		if !harnessKeyRefusedBy(attentionProbeTail(screen, harnessRows), "codex") {
			t.Errorf("%s: Codex's 401 was not read as a sign-in problem:\n%s", size, screen)
		}
	}
}

// codex401Idle: Codex at its prompt (as harnesshealth_test.go's codexIdle).
const codex401Idle = "\n› Ask Codex to do anything\n\n  gpt-5.5 high · ~/project\n  ? for shortcuts"

// Not it: the same words in a tool's output, in the agent's answer, or a
// refusal a later turn has gone past.
func TestCodexUnauthorizedWordsElsewhereAreNotIt(t *testing.T) {
	const words = "unexpected status 401 Unauthorized: Missing bearer or basic authentication in header"
	for _, c := range []struct{ name, screen string }{
		{"a tool's output", "• Ran curl -s https://api.example.com/v1/x\n  └ " + words + "\n\n• The API wants a key.\n" + codex401Idle},
		{"the agent's answer", "• The log says " + words + ", so the key is missing.\n" + codex401Idle},
		{"a later turn", "■ " + words + ", url: http://127.0.0.1:8899/v1/responses\n\n› try again\n\n• Done: it answered.\n" + codex401Idle},
	} {
		if harnessKeyRefusedBy(attentionProbeTail(c.screen, harnessRows), "codex") {
			t.Errorf("%s was read as Codex's sign-in problem:\n%s", c.name, c.screen)
		}
	}
}
