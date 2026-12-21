// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"reminal/internal/session"
)

// The hook run by the helper below: its state ("ready"), the session it is
// in, and the home it writes under.
const (
	oneShotHookArg  = "REMINAL_TEST_ONESHOT_HOOK"
	oneShotHookSess = "REMINAL_TEST_ONESHOT_SESSION"
	oneShotHookHome = "REMINAL_TEST_ONESHOT_HOME"
)

// TestOneShotHookHelper is `reminal hook <state>` as a harness runs it: a
// process of its own, under the agent that fired it. Run only by the test
// below.
func TestOneShotHookHelper(t *testing.T) {
	arg := os.Getenv(oneShotHookArg)
	if arg == "" {
		t.Skip("run by TestAOneOffAgentRunInASessionNamesNoConversationOfIt")
	}
	home := os.Getenv(oneShotHookHome)
	os.Setenv("HOME", home)
	os.Setenv("USERPROFILE", home)
	os.Setenv("REMINAL_SESSION", os.Getenv(oneShotHookSess))
	if err := runHook([]string{arg}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// A one-off run of a coding agent inside a session (claude -p, which pi ran
// from its shell tool in a pi session) fires the hooks the session's own
// agent does, in that session. Its conversation is not the session's: it
// never becomes the one a restore resumes (.conv), where it named a Claude
// conversation in a pi session. The same agent run for a conversation (the
// control) still does.
func TestAOneOffAgentRunInASessionNamesNoConversationOfIt(t *testing.T) {
	home := isolateHome(t)
	dir := t.TempDir()
	payload := filepath.Join(dir, "payload.json")
	if err := os.WriteFile(payload, []byte(`{"session_id":"19668a4b-a617-46a0-9285-79cf94bc3692","hook_event_name":"SessionStart","source":"startup"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// "claude": the agent, a script that fires its hook and waits for it,
	// as a harness does (the shell stays, the hook's parent).
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(bin, "claude")
	script := "#!/bin/sh\n\"$REMINAL_TEST_SELF\" -test.run='^TestOneShotHookHelper$' < \"$REMINAL_TEST_PAYLOAD\"\nst=$?\nexit $st\n"
	if err := os.WriteFile(agent, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(id string, args ...string) {
		t.Helper()
		cmd := exec.Command(agent, args...)
		// Its own home to start in: the helper's isolation guards the one
		// it starts in, and it writes in home.
		cmd.Env = append(os.Environ(), "HOME="+dir, "USERPROFILE="+dir,
			"REMINAL_TEST_SELF="+self, "REMINAL_TEST_PAYLOAD="+payload,
			oneShotHookArg+"=ready", oneShotHookSess+"="+id, oneShotHookHome+"="+home)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", agent, args, err, out)
		}
	}

	run("ONESHT23", "-p", "say hi")
	if c := session.ReadConv("ONESHT23"); c != "" {
		t.Errorf("a one-off claude -p run in the session named its conversation as the session's: .conv %q", c)
	}

	run("CONTRL23")
	if c := session.ReadConv("CONTRL23"); c == "" {
		t.Errorf("control: the session's own claude named no conversation: .conv %q", c)
	}
}
