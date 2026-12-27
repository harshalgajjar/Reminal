// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The heals a start runs (`integrate --heal-plugins`, run by every session
// and the daemon as they start; `--heal-hooks`, on a session's word) look
// nothing up on PATH, so they ask no login shell for one: `reminal restart
// --all` had every restarted session's heal ask its login shell (startup
// files and all) as it started. widenPATH, which setup and --check use, does
// ask: the control that the count below sees a probe at all.
func TestTheStartHealsAskNoLoginShell(t *testing.T) {
	home := refreshHome(t)
	t.Setenv("PATH", os.Getenv("PATH")) // widenPATH sets it; put back after
	shell := filepath.Join(home, "shell")
	script := "#!/bin/sh\necho run >> \"" + home + "/shell-runs\"\n"
	if err := os.WriteFile(shell, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	runs := func() int {
		b, _ := os.ReadFile(filepath.Join(home, "shell-runs"))
		return len(strings.Fields(string(b)))
	}
	quiet := func(args ...string) {
		t.Helper()
		old := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = w
		runErr := runIntegrate(args)
		os.Stdout = old
		_ = w.Close()
		_, _ = io.ReadAll(r)
		if runErr != nil {
			t.Fatalf("integrate %v: %v", args, runErr)
		}
	}
	quiet("--heal-plugins")
	quiet("--heal-hooks", "--agent-version=claude=2.1.100")
	if n := runs(); n != 0 {
		t.Fatalf("the start's heals asked the login shell %d times, want none", n)
	}
	widenPATH(home)
	if n := runs(); n != 1 {
		t.Fatalf("control: widenPATH asked the login shell %d times, want 1", n)
	}
}
