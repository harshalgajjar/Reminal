// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"reminal/internal/client"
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

// The turn's final text is read from the turn-end payload: Claude Code's
// and Qwen Code's Stop (last_assistant_message), Gemini CLI's AfterAgent
// (prompt_response). It goes to the session as "turntext <base64>"; a
// payload with no text sends no verb.
func TestTurnTextFromPayload(t *testing.T) {
	for _, f := range []string{"claude-stop.json", "qwen-stop.json"} {
		b, err := os.ReadFile(filepath.Join("testdata", "scheduled", f))
		if err != nil {
			t.Fatal(err)
		}
		if got := turnText(b); got != "Scheduled." {
			t.Errorf("%s: turnText %q, want %q", f, got, "Scheduled.")
		}
		if got, want := turnTextVerb(b), "turntext "+base64.StdEncoding.EncodeToString([]byte("Scheduled.")); got != want {
			t.Errorf("%s: verb %q, want %q", f, got, want)
		}
	}

	// Gemini CLI's AfterAgent input (packages/core/src/hooks/types.ts,
	// AfterAgentInput): the base fields, prompt, prompt_response.
	gemini := `{"session_id":"s1","transcript_path":"/root/.gemini/tmp/x/chats/s1.json","cwd":"/w","hook_event_name":"AfterAgent","timestamp":"2026-12-28T10:00:00.000Z","prompt":"[voice] what time is it","prompt_response":"It is noon.","stop_hook_active":false}`
	if got := turnText([]byte(gemini)); got != "It is noon." {
		t.Errorf("gemini: turnText %q", got)
	}
	both := `{"last_assistant_message":"From Stop.","prompt_response":"From AfterAgent."}`
	if got := turnText([]byte(both)); got != "From Stop." {
		t.Errorf("both fields: %q", got)
	}

	for _, p := range []string{
		`{"hook_event_name":"Stop","stop_hook_active":false}`,
		`{"hook_event_name":"Stop","last_assistant_message":"  \n "}`,
		`{"last_assistant_message":42}`,
		`not json`,
		``,
	} {
		if got := turnText([]byte(p)); got != "" {
			t.Errorf("%q: turnText %q, want none", p, got)
		}
		if got := turnTextVerb([]byte(p)); got != "" {
			t.Errorf("%q: verb %q, want none", p, got)
		}
	}

	// Capped at client.TurnTextMax bytes, whole characters only.
	long := strings.Repeat("é", 6000)
	got := turnText([]byte(`{"last_assistant_message":"` + long + `"}`))
	if len(got) == 0 || len(got) > client.TurnTextMax || !utf8.ValidString(got) || !strings.HasPrefix(long, got) {
		t.Errorf("long text: %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
}
