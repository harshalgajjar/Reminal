// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"reminal/internal/session"
)

// When MAIN_HELP_PROBE=1 the test binary stands in for `reminal`: it runs
// main() with os.Args from MAIN_HELP_ARGS and exits. Same pattern as
// hook_probe_test.go.
func init() {
	if os.Getenv("MAIN_HELP_PROBE") == "1" {
		os.Args = append([]string{"reminal"}, strings.Fields(os.Getenv("MAIN_HELP_ARGS"))...)
		main()
		os.Exit(0)
	}
}

// runHelpProbe runs this binary as `reminal <args>` in home, with a dead relay
// and stdin not a terminal, and returns its stdout, stderr and exit code. A
// command that acts on the current session instead of showing help either
// hangs (sleep) or asks/errs — the 10 s timeout and the assertions catch both.
func runHelpProbe(t *testing.T, home, args string) (string, string, int) {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin)
	cmd.Env = append(os.Environ(),
		"MAIN_HELP_PROBE=1",
		"MAIN_HELP_ARGS="+args,
		"HOME="+home,
		"USERPROFILE="+home,
		"REMINAL_RELAY=ws://127.0.0.1:1",
		"REMINAL_WEB=http://127.0.0.1:1",
	)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	_ = cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("`reminal %s` did not return within 10s — it acted on the session instead of showing help", args)
	}
	return so.String(), se.String(), cmd.ProcessState.ExitCode()
}

// Each of these commands dropped an unknown "-" argument and then ran on the
// current session, so -h/--help did something. With one live session record
// present, they now answer the flag with the command's usage and nothing else.
func TestHelpFlagNeverActs(t *testing.T) {
	cases := []struct{ name, cmd, args string }{
		{"sleep", "sleep", "sleep --help"},
		{"kill", "kill", "kill --help"},
		{"stop", "stop", "stop -h"},
		{"prune", "prune", "prune --help"},
		{"notify", "notify", "notify --help"},
		{"send", "send", "send --help"},
		{"wake", "wake", "wake --help"},
		{"keep-awake", "keep-awake", "keep-awake --help"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			// A live record (this test process's PID) so a command that acts on
			// the current session has one to resolve.
			if err := session.WriteActive(session.Active{ID: "PROBE234", PID: os.Getpid(), StartedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			so, se, exit := runHelpProbe(t, home, c.args)
			if exit != 0 {
				t.Fatalf("exit = %d, want 0\nstdout: %q\nstderr: %q", exit, so, se)
			}
			if want := "usage: reminal " + c.cmd; !strings.HasPrefix(so, want) {
				t.Fatalf("stdout = %q, want prefix %q (stderr: %q)", so, want, se)
			}
			if all := so + se; strings.Contains(all, "This will") || strings.Contains(all, "Proceed") {
				t.Fatalf("a command asked or acted instead of showing help:\nstdout: %q\nstderr: %q", so, se)
			}
			if c.cmd == "sleep" {
				recs, _ := session.ReadAllActive()
				var found bool
				for _, r := range recs {
					if r.ID == "PROBE234" {
						found = true
					}
				}
				if !found {
					t.Fatalf("the session record is gone after `sleep --help` (records: %+v)", recs)
				}
			}
		})
	}
}

// new --help would start a background session, and kill --help -y would really
// terminate the resolved session, on the base. They are proved only here, on
// the fixed code (the guard answers them first). No live record is seeded, so
// even without the guard neither could touch this test process.
func TestNewAndKillYesHelpShowUsage(t *testing.T) {
	cases := []struct{ name, cmd, args string }{
		{"new", "new", "new --help"},
		{"kill with -y", "kill", "kill --help -y"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			so, se, exit := runHelpProbe(t, home, c.args)
			if exit != 0 || !strings.HasPrefix(so, "usage: reminal "+c.cmd) {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", exit, so, se)
			}
			if recs, _ := session.ReadAllActive(); len(recs) != 0 {
				t.Fatalf("a session record appeared, so the command acted: %+v", recs)
			}
		})
	}
}
