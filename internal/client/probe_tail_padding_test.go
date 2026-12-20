// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// probeTailProgs: every harness the screens are read for.
var probeTailProgs = []string{"claude", "codex", "gemini", "opencode", "kilo", "pi", "crush", "goose", "qwen", "amp", "kiro", "droid", "cursor-agent", "cline", "agy"}

// probeTailVerdicts: what the attention readers say of render for prog.
func probeTailVerdicts(prog, render string) string {
	state, asking := attnReadScreen(prog, true, render, 60000, time.Minute, true)
	return fmt.Sprintf("state=%s asking=%v problem=%v refused=%v prompt=%v", state, asking,
		harnessProblemIn(attentionProbeTail(render, harnessRows), prog),
		harnessKeyRefusedBy(attentionProbeTail(render, harnessRows), prog),
		attnLooksLikePrompt(attentionProbeTail(render, attnPromptRows)))
}

// probeTailPaddingMoves are the verdicts collapsing blank padding is meant to
// change: screens whose notice sat above the padding, out of the window.
var probeTailPaddingMoves = map[string]bool{
	// Claude Code 2.1.341 limit, rest and sign-in notices at 120x40, above its padding: now read.
	"testdata/claude-limits-2.1.341/e-onhold-120x40.ansi claude":              true,
	"testdata/claude-limits-2.1.341/e-onhold2-120x40.ansi claude":             true,
	"testdata/claude-limits-2.1.341/e-onhold3-120x40.ansi claude":             true,
	"testdata/claude-limits-2.1.341/e-onhold4-120x40.ansi claude":             true,
	"testdata/claude-limits-2.1.341/e-onhold5-120x40.ansi claude":             true,
	"testdata/claude-limits-2.1.341/e-onhold6-120x40.ansi claude":             true,
	"testdata/claude-limits-2.1.341/e-onhold7-120x40.ansi claude":             true,
	"testdata/claude-limits-2.1.341/r-onhold-120x40.ansi claude":              true,
	"testdata/claude-limits-2.1.341/tls-onhold-120x40.ansi claude":            true,
	"testdata/claude-rest-2.1.341/onhold-400-120x40.ansi claude":              true,
	"testdata/claude-signin-2.1.341/sub-disabled-ent-real-120x40.ansi claude": true,
	"testdata/claude-signin-2.1.341/sub-disabled-team-120x40.ansi claude":     true,
	"testdata/claude-signin-2.1.341/sub-pastdue-120x40.ansi claude":           true,
	"testdata/claude-signin-2.1.341/sub-pastdue-real-120x40.ansi claude":      true,
	"testdata/harness-screens/claude-apikey-disabled-120.txt claude":          true,
	"testdata/claude-keyrefused-2.1.346/fresh-120x40.txt claude":              true,
	// Codex: an expired login, a refused key and its 401, above its padding: now read.
	"testdata/codex-401-0.177.3/refused-120x40.txt codex": true,
	"testdata/codex-401-0.177.3/refused-80x24.txt codex":  true,
	"testdata/harness-screens/codex-expired.txt codex":    true,
	"testdata/harness-screens/codex-key.txt codex":        true,
	// Crush asking for a device code (its sign-in screen, its prompt below the padding): now read as waiting for input; for the other harnesses, the corpus read with their rules (never their own screen).
	"testdata/harness-screens/crush-copilot-device.txt agy":          true,
	"testdata/harness-screens/crush-copilot-device.txt amp":          true,
	"testdata/harness-screens/crush-copilot-device.txt claude":       true,
	"testdata/harness-screens/crush-copilot-device.txt cline":        true,
	"testdata/harness-screens/crush-copilot-device.txt codex":        true,
	"testdata/harness-screens/crush-copilot-device.txt crush":        true,
	"testdata/harness-screens/crush-copilot-device.txt cursor-agent": true,
	"testdata/harness-screens/crush-copilot-device.txt droid":        true,
	"testdata/harness-screens/crush-copilot-device.txt gemini":       true,
	"testdata/harness-screens/crush-copilot-device.txt goose":        true,
	"testdata/harness-screens/crush-copilot-device.txt kilo":         true,
	"testdata/harness-screens/crush-copilot-device.txt kiro":         true,
	"testdata/harness-screens/crush-copilot-device.txt opencode":     true,
	"testdata/harness-screens/crush-copilot-device.txt pi":           true,
	"testdata/harness-screens/crush-copilot-device.txt qwen":         true,
	"testdata/harness-screens/crush-hyper-device.txt agy":            true,
	"testdata/harness-screens/crush-hyper-device.txt amp":            true,
	"testdata/harness-screens/crush-hyper-device.txt claude":         true,
	"testdata/harness-screens/crush-hyper-device.txt cline":          true,
	"testdata/harness-screens/crush-hyper-device.txt codex":          true,
	"testdata/harness-screens/crush-hyper-device.txt crush":          true,
	"testdata/harness-screens/crush-hyper-device.txt cursor-agent":   true,
	"testdata/harness-screens/crush-hyper-device.txt droid":          true,
	"testdata/harness-screens/crush-hyper-device.txt gemini":         true,
	"testdata/harness-screens/crush-hyper-device.txt goose":          true,
	"testdata/harness-screens/crush-hyper-device.txt kilo":           true,
	"testdata/harness-screens/crush-hyper-device.txt kiro":           true,
	"testdata/harness-screens/crush-hyper-device.txt opencode":       true,
	"testdata/harness-screens/crush-hyper-device.txt pi":             true,
	"testdata/harness-screens/crush-hyper-device.txt qwen":           true,
	// Kilo, OpenCode, pi and Grok (cursor-agent) key and sign-in notices above their padding: now read (kilo-badkey under codex and opencode: the same words, their rules).
	"testdata/harness-screens/grok-signin.txt cursor-agent":       true,
	"testdata/harness-screens/kilo-badkey.txt codex":              true,
	"testdata/harness-screens/kilo-badkey.txt kilo":               true,
	"testdata/harness-screens/kilo-badkey.txt opencode":           true,
	"testdata/harness-screens/opencode-gitlab-nokey.txt opencode": true,
	"testdata/harness-screens/pi-ultra-expired.txt pi":            true,
	"testdata/harness-screens/pi-ultra-scope.txt pi":              true,
	// Qwen Code 0.30.6 asking to run a tool (its approval, its spinner below the padding): now read as asking; for the other harnesses, the corpus read with their rules.
	"testdata/harness-screens/qwen-permission-80.txt agy":          true,
	"testdata/harness-screens/qwen-permission-80.txt amp":          true,
	"testdata/harness-screens/qwen-permission-80.txt claude":       true,
	"testdata/harness-screens/qwen-permission-80.txt cline":        true,
	"testdata/harness-screens/qwen-permission-80.txt codex":        true,
	"testdata/harness-screens/qwen-permission-80.txt crush":        true,
	"testdata/harness-screens/qwen-permission-80.txt cursor-agent": true,
	"testdata/harness-screens/qwen-permission-80.txt droid":        true,
	"testdata/harness-screens/qwen-permission-80.txt gemini":       true,
	"testdata/harness-screens/qwen-permission-80.txt goose":        true,
	"testdata/harness-screens/qwen-permission-80.txt kilo":         true,
	"testdata/harness-screens/qwen-permission-80.txt kiro":         true,
	"testdata/harness-screens/qwen-permission-80.txt opencode":     true,
	"testdata/harness-screens/qwen-permission-80.txt pi":           true,
	"testdata/harness-screens/qwen-permission-80.txt qwen":         true,
}

// The whole screen corpus (every text screen under testdata), read for every
// harness, with the padding kept and with it taken as one row: only the cases
// above may change their verdict.
func TestProbeTailPaddingMovesOnlyItsCases(t *testing.T) {
	defer func(v bool) { probeTailCollapse = v }(probeTailCollapse)
	var files []string
	_ = filepath.WalkDir("testdata", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (strings.HasSuffix(p, ".txt") || strings.HasSuffix(p, ".ansi")) {
			files = append(files, p)
		}
		return nil
	})
	sort.Strings(files)
	if len(files) < 100 {
		t.Fatalf("only %d screens found: the corpus moved", len(files))
	}
	var moved []string
	read := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		render := stripANSI(string(raw))
		for _, prog := range probeTailProgs {
			probeTailCollapse = false
			before := probeTailVerdicts(prog, render)
			probeTailCollapse = true
			after := probeTailVerdicts(prog, render)
			read++
			if before != after {
				k := f + " " + prog
				moved = append(moved, k)
				if !probeTailPaddingMoves[k] {
					t.Errorf("%s: moved\n  before: %s\n  after:  %s", k, before, after)
				}
			}
		}
	}
	for k := range probeTailPaddingMoves {
		if !strings.Contains(strings.Join(moved, "\n"), k) {
			t.Errorf("%s: meant to move, did not", k)
		}
	}
	t.Logf("%d screens x %d harnesses read both ways; %d verdicts moved: %v", len(files), len(probeTailProgs), len(moved), moved)
}

// A fresh, short Codex session whose provider refuses it (the screens as
// recorded, padding and all, testdata/codex-401-0.177.3): its history at the
// top, its box at the bottom, blank rows between. The window of its bottom
// rows held only those and the box, and its "■ unexpected status 401" row was
// never read: done. Read with the padding taken as one row, it is a sign-in
// problem; with it kept (as before), it is not (the failing case).
func TestAFreshCodexSessionsRefusalAboveItsPaddingIsRead(t *testing.T) {
	defer func(v bool) { probeTailCollapse = v }(probeTailCollapse)
	for _, size := range []string{"80x24", "120x40"} {
		raw, err := os.ReadFile(filepath.Join("testdata", "codex-401-0.177.3", "refused-"+size+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		probeTailCollapse = false
		if harnessKeyRefusedBy(attentionProbeTail(string(raw), harnessRows), "codex") {
			t.Fatalf("%s: read with the padding kept; this case no longer shows the bug", size)
		}
		probeTailCollapse = true
		if !harnessKeyRefusedBy(attentionProbeTail(string(raw), harnessRows), "codex") {
			t.Errorf("%s: Codex's 401 above its padding was not read:\n%s", size, raw)
		}
	}
}

// A transcript is the screen read whole: no row of it, blank or not, is
// dropped by the padding rule.
func TestATranscriptKeepsItsBlankRows(t *testing.T) {
	screen := "one\n\n\n\ntwo\n\nthree"
	if got := attentionProbeTail(screen, 1<<20); got != screen {
		t.Errorf("a transcript lost rows:\n%q\nwant\n%q", got, screen)
	}
}

// A fresh Claude Code 2.1.346 session whose key its service refuses
// (recorded in Docker against a stand-in that answers 401, padding and all,
// testdata/claude-keyrefused-2.1.346): "⎿ Invalid API key · Fix external API
// key" under the line typed, at the top, then blank rows, then its box
// ("Once fixed, resend your message"). At 120x40 the padding pushed it out of
// the window (missed with it kept: the failing case); at 80x24 it fits,
// read either way.
func TestAFreshClaudeSessionsKeyRefusalAboveItsPaddingIsRead(t *testing.T) {
	defer func(v bool) { probeTailCollapse = v }(probeTailCollapse)
	for _, c := range []struct {
		size     string
		keptSees bool
	}{{"80x24", true}, {"120x40", false}} {
		raw, err := os.ReadFile(filepath.Join("testdata", "claude-keyrefused-2.1.346", "fresh-"+c.size+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		probeTailCollapse = false
		if got := harnessKeyRefusedBy(attentionProbeTail(string(raw), harnessRows), "claude"); got != c.keptSees {
			t.Fatalf("%s: with the padding kept read %v, want %v", c.size, got, c.keptSees)
		}
		probeTailCollapse = true
		if !harnessKeyRefusedBy(attentionProbeTail(string(raw), harnessRows), "claude") {
			t.Errorf("%s: Claude Code's key refusal above its padding was not read:\n%s", c.size, raw)
		}
	}
}
