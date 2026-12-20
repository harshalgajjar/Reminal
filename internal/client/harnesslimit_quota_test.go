// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// readLimitScreen is a recorded screen's rows as the limit reader is given
// them for prog.
func readLimitScreen(t *testing.T, name, prog string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return harnessTail(stripANSI(string(raw)), harnessRowsFor(prog))
}

// An OpenAI-compatible service's quota used up (HTTP 429,
// "insufficient_quota"), as each CLI shows it, recorded in Docker
// (2026-12-19) against a stand-in answering every turn that way. Each read
// as done (pi, Copilot CLI) or working (OpenCode, Kilo, which
// retry it): the agent can do nothing until the quota is raised. None says
// when that is.
//   - pi 1.10.0: "Error: 429: {…"insufficient_quota"…}", the service's
//     answer as it came, wrapped over the rows below.
//   - Copilot CLI 1.0.129 on a provider of its own: "✗ Failed to get
//     response from the AI model; retried 5 times (…) Last error: 429 You
//     exceeded your current quota, …", each row edged by its sidebar's "┃".
//   - OpenCode 1.19.6 and Kilo 7.10.0: retrying it, said on their status
//     row ("You exceeded your current quota, … [retrying in 28s attempt
//     #5]"); their retries spent, the service's words in the conversation,
//     inside its bar ("┃  You exceeded your current quota, …"), wrapped.
func TestQuotaUsedUpReadsAsTheLimit(t *testing.T) {
	for _, c := range []struct{ name, prog string }{
		{"pi-quota-80", "pi"},
		{"copilot-quota-80", "copilot"},
		{"opencode-quota-retrying-80", "opencode"},
		{"kilo-quota-retrying-80", "kilo"},
		{"opencode-quota-ended-80", "opencode"},
		{"kilo-quota-ended-80", "kilo"},
	} {
		hit, at := harnessLimitIn(readLimitScreen(t, c.name, c.prog), c.prog, limitTestNow)
		if !hit {
			t.Errorf("%s: not read as the limit", c.name)
		}
		if !at.IsZero() {
			t.Errorf("%s: a reset time read (%v) where none is said", c.name, at)
		}
	}
	// The same words in an answer, or another CLI's, are not this CLI's limit.
	for _, c := range []struct{ prog, screen, why string }{
		{"pi", " The API said: Error: 429: {\"message\":\"You exceeded your current quota\"} so I stopped.\n", "an answer quoting it"},
		{"copilot", " I saw: Failed to get response from the AI model; retried 5 times. Last error: 429 You exceeded your current quota.\n", "an answer quoting it"},
		{"opencode", "     You exceeded your current quota, please check your plan and billing details. [retrying in 3s attempt #1]\n", "an answer's words, no spinner"},
		{"opencode", "     You exceeded your current quota, please check your plan and billing details.\n", "an answer's words, outside its bar"},
	} {
		if hit, _ := harnessLimitIn(c.screen, c.prog, limitTestNow); hit {
			t.Errorf("%s: %s read as the limit", c.prog, c.why)
		}
	}
}

// OpenCode 1.19.6 retrying a turn at its limit keeps its spinner turning on
// the row that says so, and its hook at the turn's "working": the screen
// never settles, so the agent read as at work and its limit was never taken
// (recorded in Docker, 2026-12-19: "working" for as long as it retried,
// though the screen reader alone read the limit). A turn retrying at its
// limit waits for it, at work or not: limited, with its reset time where
// it says one. Once it gets through, the notice gone, the limit is over.
func TestRetryingAtTheLimitIsLimitedWhileItsTurnRuns(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 14, 0, 0, time.UTC)
	defer func() { harnessNow = time.Now }()
	harnessNow = func() time.Time { return now }
	turn := now.Add(-time.Minute)
	for _, c := range []struct {
		name, prog string
		resets     time.Time
	}{
		{"opencode-golimit-retrying", "opencode", now.Add(3*time.Hour + 20*time.Minute)},
		{"opencode-quota-retrying-80", "opencode", time.Time{}},
		{"kilo-quota-retrying-80", "kilo", time.Time{}},
	} {
		screen := readLimitScreen(t, c.name, c.prog)
		a := &Agent{}
		a.noteHarnessLimit(screen, c.prog, true, turn, time.Time{}, "")
		a.noteHarnessLimit(screen, c.prog, true, turn, time.Time{}, "")
		l, at := a.harnessLimitedNow()
		if !l {
			t.Errorf("%s: retrying at its limit, at work: not limited", c.name)
			continue
		}
		if !at.Equal(c.resets) {
			t.Errorf("%s: resets %v, want %v", c.name, at, c.resets)
		}
		// Through at last: its answer, no notice, the turn at work.
		answered := "     noted: one more thing\n  ┃\n  ┃  Build · fake model fake\n  ╹▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀\n   ⬝⬝⬝⬝  esc interrupt"
		a.noteHarnessLimit(answered, c.prog, true, turn, time.Time{}, "")
		if l, _ := a.harnessLimitedNow(); l {
			t.Errorf("%s: answered and at work, still limited", c.name)
		}
	}
	// A turn at work with no notice on its screen is not limited.
	a := &Agent{}
	plain := "  ┃\n  ┃  hello\n  ┃\n     ▣  Build · fake model\n  ╹▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀\n   ⬝⬝⬝⬝  esc interrupt"
	a.noteHarnessLimit(plain, "opencode", true, turn, time.Time{}, "")
	a.noteHarnessLimit(plain, "opencode", true, turn, time.Time{}, "")
	if l, _ := a.harnessLimitedNow(); l {
		t.Error("a turn at work read as limited")
	}
}
