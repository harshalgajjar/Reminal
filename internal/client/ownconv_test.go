// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"testing"
	"time"
)

// An agent read from its store: its conversation, and whether it was never
// sent anything, from what reminal itself knows (the restore rig's failures):
// resumed by an id and nothing typed since, that id (F2: codex lost it and
// the next restore opened a picker); nothing typed and no id, never sent
// anything (F3, F4, F5: --last, a shell, a resume of an id never saved;
// F1: an earlier agent's marks made codex "never sent"); a hook's report
// from before this agent started is another agent's (F1).
func TestOwnConvFromWhatWasTypedAndHowItWasStarted(t *testing.T) {
	start := time.Date(2026, 12, 18, 0, 10, 0, 0, time.UTC)
	const id, other = "01a28845-0cfe-7aaa-8bbb-123456789abc", "ses_d77bb6d55ffeAAAA"
	cases := []struct {
		name          string
		prog          string
		args          []string
		matched, hook string
		hookAt        time.Time
		sent          int
		hookThere     bool
		conv          string
		noTurn        bool
	}{
		{"matched by what was typed", "codex", []string{"codex"}, id, "", time.Time{}, 1, false, id, false},
		{"F2: resumed by id, nothing typed since", "codex", []string{"codex", "resume", id}, "", "", time.Time{}, 0, false, id, false},
		{"resumed by id joined", "copilot", []string{"copilot", "--resume=" + id}, "", "", time.Time{}, 0, false, id, false},
		{"F3/F4/F5: never sent anything", "codex", []string{"codex"}, "", "", time.Time{}, 0, false, "", true},
		{"F5: a hook's id, nothing sent", "gemini", []string{"gemini"}, "", "14d76293-aaaa-bbbb-cccc-1234567890ab", start.Add(time.Second), 0, false, "", true},
		{"F1: an earlier agent's hook report", "codex", []string{"codex"}, "", other, start.Add(-time.Minute), 1, false, "", true},
		{"its own hook's switch, typed but not yet stored", "claude", []string{"claude"}, "", id, start.Add(time.Minute), 1, true, id, false},
		// A start-up dialog answered (a folder trusted), nothing stored that
		// was typed here: nothing to resume (R5: qwen refused auto-wake).
		{"typed, none of it stored", "qwen", []string{"qwen"}, "", "", time.Time{}, 1, false, "", true},
		// Its start-up hook named a conversation never written: no resume.
		{"a hook's id never written, a dialog answered", "claude", []string{"claude"}, "", id, start.Add(time.Second), 1, false, "", true},
		// Nothing typed: a start-up hook's conversation, though its agent
		// wrote something in it (Gemini CLI's setup context), is none to resume
		// (the restore rig's never-sent gemini).
		{"a stored hook conversation, nothing typed", "gemini", []string{"gemini"}, "", "5653a212-710e-4b60-8de8-3700ed064e81", start.Add(time.Second), 0, true, "", true},
		{"continue with nothing typed: not never-sent", "claude", []string{"claude", "--continue"}, "", "", time.Time{}, 0, false, "", false},
	}
	for _, c := range cases {
		conv, noTurn := ownConv(c.prog, c.args, c.matched, c.hook, c.hookAt, start, c.sent, c.hookThere, true)
		if conv != c.conv || noTurn != c.noTurn {
			t.Errorf("%s: got %q noTurn %v, want %q %v", c.name, conv, noTurn, c.conv, c.noTurn)
		}
	}
}

// An agent older than the process serving its session (it ran through a
// hot restart: restart --all, an upgrade's move) was typed into before this
// process could see it: "nothing typed since" is not known. Its own hook's
// report of a stored conversation names it; else what the record had is
// kept. Never the id it was launched with, nor "never sent anything" (on one
// machine: Claude sessions saved on the id they were launched with though
// since moved to another, and seven saved with none and "never sent", their
// next cold restore a fresh Claude).
func TestAnAgentThroughAHotRestartKeepsItsConversation(t *testing.T) {
	start := time.Date(2026, 12, 18, 0, 10, 0, 0, time.UTC)
	const launched, now = "accc9962-e7ce-4df4-8ea2-c59b581cce79", "c8acbd29-51cc-4030-b5db-7c8f345eb7d4"
	cases := []struct {
		name      string
		args      []string
		hook      string
		hookThere bool
		conv      string
		noTurn    bool
	}{
		{"launched on one, now in another", []string{"claude", "--resume", launched}, now, true, now, false},
		{"launched fresh, now in one", []string{"claude"}, now, true, now, false},
		// No hook to say: the record's own is kept ("" and not noTurn).
		{"launched fresh, no hook", []string{"claude"}, "", false, "", false},
		{"launched on one, its hook's never stored", []string{"claude", "--resume", launched}, now, false, "", false},
	}
	for _, c := range cases {
		conv, noTurn := ownConv("claude", c.args, "", c.hook, start.Add(time.Hour), start, 0, c.hookThere, false)
		if conv != c.conv || noTurn != c.noTurn {
			t.Errorf("%s: got %q noTurn %v, want %q %v", c.name, conv, noTurn, c.conv, c.noTurn)
		}
	}
}

// A start-up hook's conversation that its agent wrote with nothing of the
// person's in it (Gemini CLI writes a session file's header at its start)
// is no conversation to resume: gemini refuses such an id ("No previous
// sessions found"). The restore rig's never-sent gemini resumed one.
func TestAHookConversationWithNothingSaidIsNotStored(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GEMINI_CLI_HOME", "")
	t0 := time.Now().Add(-time.Minute).Truncate(time.Second)
	const empty, said = "aaaaaaaa-0000-4000-8000-000000000001", "bbbbbbbb-0000-4000-8000-000000000002"
	writeGeminiConv(t, home, "w", "/w", empty, "main", t0)
	writeGeminiConv(t, home, "w", "/w", said, "main", t0, storedSaid{At: t0.Add(5 * time.Second), Text: "my number is 101"})
	if hookStored("gemini", empty, "/w", t0) {
		t.Error("a conversation with nothing said counts as stored")
	}
	if !hookStored("gemini", said, "/w", t0) {
		t.Error("a conversation with the person's words does not count as stored")
	}
}
