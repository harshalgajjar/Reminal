// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

// An agent session killed the moment its agent starts was never brought back
// by itself: its restore record named the agent only once the agent was seen
// in front, a moment after it started (its first output). Killed before then,
// the record named no program, the daemon read it as a plain shell, and left
// it without a word. The agent typed at the shell's prompt is what the
// session knows first: the line that starts it, sent with Return.

import (
	"fmt"
	"testing"

	"reminal/internal/session"
)

func TestAnAgentTypedAtThePromptIsInTheRecordAtOnce(t *testing.T) {
	isolateHome(t)
	for i, c := range []struct {
		line string
		want string
		args []string
	}{
		{"claude\r", "claude", []string{"claude"}},
		{"cd /w && claude --model opus\r", "claude", []string{"claude", "--model", "opus"}},
		{"FOO=1 claude\r", "claude", []string{"claude"}},
	} {
		id := fmt.Sprintf("TYPED%03d", 10+i) // each its own session, no record before it
		a := quietShell(t, `printf '$ '`)
		a.sessionID, a.pin = id, "123456"
		a.feedTyping([]byte(c.line)) // the line sent with Return; the agent not yet in front
		a.saveRestore()
		r, err := session.ReadRestore(id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Fg != c.want || len(r.FgArgs) != len(c.args) || !r.NoTurn {
			t.Errorf("%q: record names %q %q (no turn %v); want %q %q, a fresh one: killed now, it would not be brought back", c.line, r.Fg, r.FgArgs, r.NoTurn, c.want, c.args)
			continue
		}
		for i := range c.args {
			if r.FgArgs[i] != c.args[i] {
				t.Errorf("%q: args %q, want %q", c.line, r.FgArgs, c.args)
				break
			}
		}
	}
}

// Control: a line that starts no agent leaves the record naming none, as before.
func TestALineThatStartsNoAgentLeavesTheRecordAsBefore(t *testing.T) {
	isolateHome(t)
	for i, line := range []string{"ls\r", "echo claude\r", "claude-notes.sh\r"} {
		id := fmt.Sprintf("TYPED%03d", 20+i)
		a := quietShell(t, `printf '$ '`)
		a.sessionID, a.pin = id, "123456"
		a.feedTyping([]byte(line))
		a.saveRestore()
		r, err := session.ReadRestore(id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Fg != "" {
			t.Errorf("%q: record names %q, want none", line, r.Fg)
		}
	}
}
