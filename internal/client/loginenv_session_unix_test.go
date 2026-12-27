// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"os"
	"testing"

	"reminal/internal/pty"
)

// The agent's login shell is asked for its session (session.LoginEnvOf),
// whichever way the agent started: a new session's, a restored one's, and a
// hot restart's, which took the shell over (its PTY), all ask it, and all
// fall back to that session's record.
func TestAgentSaysWhichSessionItsLoginShellIsAskedFor(t *testing.T) {
	t.Cleanup(func() { setLoginEnvSession("") })
	got := func() string {
		loginEnvSession.Lock()
		defer loginEnvSession.Unlock()
		return loginEnvSession.id
	}

	a, err := NewAgentWith("test", AgentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if id := got(); id != a.sessionID {
		t.Fatalf("new session: %q, want %q", id, a.sessionID)
	}

	restore := &ResumeState{SessionID: "LOGNREST", PIN: "123456", PinHash: "x"}
	if _, err := NewAgentWith("test", AgentOptions{Resume: restore}); err != nil {
		t.Fatal(err)
	}
	if id := got(); id != "LOGNREST" {
		t.Fatalf("restore: %q, want LOGNREST", id)
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	restart := &ResumeState{SessionID: "LOGNHOTR", PIN: "123456", PinHash: "x", PTY: pty.Attach(r, 0)}
	if _, err := NewAgentWith("test", AgentOptions{Resume: restart}); err != nil {
		t.Fatal(err)
	}
	if id := got(); id != "LOGNHOTR" {
		t.Fatalf("hot restart: %q, want LOGNHOTR", id)
	}
}
