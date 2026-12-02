// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"testing"

	"reminal/internal/session"
)

func TestClassifyNotify(t *testing.T) {
	// Isolate hook-state I/O to a temp HOME so the test never touches ~/.reminal
	// (session.WriteHookState/ReadHookState resolve under os.UserHomeDir()).
	isolateHome(t)
	const id = "TESTSESS"

	set := func(state string) {
		if state == "" {
			_ = session.ClearHookState(id)
			return
		}
		if err := session.WriteHookState(id, state); err != nil {
			t.Fatalf("seed hook state: %v", err)
		}
	}

	cases := []struct {
		name    string
		cur     string // current turn state to seed first
		payload string
		want    string
	}{
		// A real permission/approval request always needs you, regardless of turn.
		{"permission while done", "done", `{"message":"Claude needs your permission to use Bash"}`, "input"},
		{"permission no state", "", `{"message":"needs your approval"}`, "input"},

		// An idle "waiting for your input" ping is split by the turn state.
		{"idle after done", "done", `{"message":"Claude is waiting for your input"}`, "done"},
		{"idle no state", "", `{"message":"Claude is waiting for your input"}`, "done"},
		{"idle mid-turn (working)", "working", `{"message":"Claude is waiting for your input"}`, "input"},
		{"idle while already input", "input", `{"message":"Claude is waiting for your input"}`, "input"},

		// A payload that says its kind is read by it. "idle_prompt" is Claude
		// Code's "finished responding about 60 seconds ago": a turn left at
		// "working" by an interrupt (no Stop fires for one) is at rest. One
		// at "needs you" keeps it: a question may still be up, and the screen
		// (the empty-input-box rule) is what tells it was dismissed.
		{"idle_prompt after an interrupted turn", "working", `{"message":"Claude is waiting for your input","notification_type":"idle_prompt"}`, "done"},
		{"idle_prompt keeps a needs-you", "input", `{"message":"Claude is waiting for your input","notification_type":"idle_prompt"}`, "input"},
		{"idle_prompt after done", "done", `{"message":"Claude is waiting for your input","notification_type":"idle_prompt"}`, "done"},
		{"permission_prompt", "done", `{"message":"Claude needs your permission to use Bash","notification_type":"permission_prompt"}`, "input"},
		{"elicitation_dialog", "working", `{"message":"An MCP server is asking for input","notification_type":"elicitation_dialog"}`, "input"},

		// Unknown / unparseable payloads follow the same turn-state rule.
		{"empty after done", "done", `{}`, "done"},
		{"empty mid-turn", "working", ``, "input"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			set(c.cur)
			if got := classifyNotify([]byte(c.payload), id); got != c.want {
				t.Errorf("classifyNotify(%q, cur=%q) = %q, want %q", c.payload, c.cur, got, c.want)
			}
		})
	}
}

func TestQuoteExeFor(t *testing.T) {
	cases := []struct{ exe, goos, want string }{
		{`/usr/local/bin/reminal`, "darwin", `/usr/local/bin/reminal`},
		{`/Applications/reminal.app/Contents/MacOS/reminal`, "darwin", `/Applications/reminal.app/Contents/MacOS/reminal`}, // no space
		{`/Users/a b/reminal`, "darwin", `'/Users/a b/reminal'`},
		// Windows: run via bash → forward slashes (no backslash-eating), single-quote for spaces.
		{`C:\Users\harsh\AppData\Local\Programs\reminal\reminal.exe`, "windows", `C:/Users/harsh/AppData/Local/Programs/reminal/reminal.exe`},
		{`C:\Program Files\reminal\reminal.exe`, "windows", `'C:/Program Files/reminal/reminal.exe'`},
		{`C:\Users\John Doe\reminal.exe`, "windows", `'C:/Users/John Doe/reminal.exe'`},
	}
	for _, c := range cases {
		if got := quoteExeFor(c.exe, c.goos); got != c.want {
			t.Errorf("quoteExeFor(%q, %q) = %q, want %q", c.exe, c.goos, got, c.want)
		}
	}
}
