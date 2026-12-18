// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reminal/internal/session"
)

// A session's conversation is known exactly, for a wake nobody is there to
// pick for, only by the agent's own word: its store holding what was typed
// here, its hook at every start and switch, or the conversation it was
// resumed into with nothing said since; on this computer; named by no other
// session. Nothing ever sent is nothing to resume, no failure. Otherwise a
// reason that completes "reminal can't be sure which conversation is its
// own (…)".
func TestExactConvOnlyByTheAgentsOwnWord(t *testing.T) {
	isolateHome(t)
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	cdir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cdir)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeRollout(t, home, codexA, "/w", `"cli"`, t0, storedSaid{At: t0.Add(10 * time.Second), Text: "my number is 101"})
	writeRollout(t, home, codexB, "/w", `"cli"`, t0, storedSaid{At: t0.Add(20 * time.Second), Text: "my number is 102"})
	own := []typedLine{newTypedLine(t0.Add(9*time.Second), "my number is 101")}
	other := []typedLine{newTypedLine(t0.Add(9*time.Second), "words nobody stored")}
	const claudeConv = "820b88ea-9c71-4351-91d6-5a0fbb3c6f90"
	if err := os.MkdirAll(filepath.Join(cdir, "projects", "w"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cdir, "projects", "w", claudeConv+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, prog string
		args       []string
		recConv    string
		sent       []typedLine
		peers      []session.Restore
		conv, why  string
	}{
		{"codex: its store holds what was typed here", "codex", nil, "", own, nil, codexA, ""},
		{"codex: nothing typed here is stored, nothing to resume", "codex", nil, "", other, nil, "", ""},
		{"claude --continue: what was typed is not stored", "claude", []string{"claude", "--continue"}, "", other, nil, "", whyNoMatch},
		{"codex: never sent anything", "codex", nil, "", nil, nil, "", ""},
		{"codex: resumed by its id, nothing said since", "codex", []string{"codex", "resume", codexB}, codexB, nil, nil, codexB, ""},
		{"codex: the record's id, not what it was started with", "codex", []string{"codex"}, codexB, nil, nil, "", ""},
		{"another session names it", "codex", nil, "", own, []session.Restore{{ID: "OTHER001", Fg: "codex", Conv: codexA}}, "", whyShared},
		{"claude: resumed, its file here", "claude", []string{"claude", "--resume", claudeConv}, claudeConv, nil, nil, claudeConv, ""},
		{"claude: resumed, its file gone", "claude", []string{"claude", "--resume", "11111111-2222-3333-4444-555555555555"}, "11111111-2222-3333-4444-555555555555", nil, nil, "", whyNotHere},
		{"amp", "amp", nil, "", own, nil, "", "Amp doesn’t say which conversation it’s using"},
		{"unknown agent", "someagent", nil, "", own, nil, "", "someagent can’t reopen a past conversation"},
	}
	for _, c := range cases {
		got, why := exactConv(c.prog, 0, "EXACT001", "/w", c.args, c.recConv, c.sent, c.peers)
		if got != c.conv || why != c.why {
			t.Errorf("%s: got %q %q, want %q %q", c.name, got, why, c.conv, c.why)
		}
	}
	// gemini: its store holds what was typed here; a hook's report for this
	// session (another conversation) does not decide it.
	ghome := t.TempDir()
	t.Setenv("GEMINI_CLI_HOME", ghome)
	writeGeminiConv(t, ghome, "w", "/w", gemA, "main", t0, storedSaid{At: t0.Add(10 * time.Second), Text: "my number is 101"})
	if err := session.WriteConv("EXACT006", gemB); err != nil {
		t.Fatal(err)
	}
	if got, why := exactConv("gemini", 0, "EXACT006", "/w", nil, "", own, nil); got != gemA || why != "" {
		t.Errorf("gemini by its store: got %q %q", got, why)
	}
	// At wake: the record's.
	for _, c := range []struct {
		r         session.Restore
		conv, why string
	}{
		{session.Restore{ID: "W1", Fg: "codex", Cwd: "/w", Conv: codexA}, codexA, ""},
		{session.Restore{ID: "W2", Fg: "codex", Cwd: "/w", NoTurn: true}, "", ""},
		{session.Restore{ID: "W3", Fg: "codex", Cwd: "/w"}, "", whyNoMatch},
		{session.Restore{ID: "W5", Fg: "codex", FgArgs: []string{"codex", "resume"}, Cwd: "/w"}, "", "Codex was reopened from its conversation list, and nothing has been typed in it since"},
		{session.Restore{ID: "W4", Fg: "agy", Cwd: "/w", Conv: "ses_x1234567"}, "", "Antigravity doesn’t say which conversation it’s using"},
	} {
		if got, why := ExactConvOf(c.r); got != c.conv || why != c.why {
			t.Errorf("ExactConvOf(%s): got %q %q, want %q %q", c.r.ID, got, why, c.conv, c.why)
		}
	}
}

// A session that only answered its agent's start-up dialog (a folder
// trusted) has nothing stored to resume: it sleeps and wakes afresh, not
// refused (R5: qwen refused auto-wake).
func TestExactConvADialogAnsweredIsNothingToResume(t *testing.T) {
	isolateHome(t)
	t.Setenv("CODEX_HOME", t.TempDir())
	dialog := []typedLine{newTypedLine(time.Now().Add(-time.Minute), "1")}
	if conv, why := exactConv("codex", 0, "EXACT009", "/w", []string{"codex"}, "", dialog, nil); conv != "" || why != "" {
		t.Fatalf("got %q %q, want nothing to resume", conv, why)
	}
}

// A session reopened from its agent's list (a bare `codex resume`: an old
// record held no conversation) is not exact until a line typed in it is
// stored: it can't sleep to be woken with nobody there, and says why
// (records from before held no conversation).
func TestExactConvReopenedFromAListIsNotExactUntilTyped(t *testing.T) {
	isolateHome(t)
	t.Setenv("CODEX_HOME", t.TempDir())
	conv, why := exactConv("codex", 0, "EXACT010", "/w", []string{"codex", "resume"}, "", nil, nil)
	if conv != "" || why != fmt.Sprintf(whyPicked, "Codex") {
		t.Fatalf("got %q %q, want refused: %q", conv, why, fmt.Sprintf(whyPicked, "Codex"))
	}
}
