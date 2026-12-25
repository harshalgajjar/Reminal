// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package helper

import (
	"strings"
	"testing"
)

// An environment that names other folders changes nothing: the program
// folder SYSTEM runs from is the system's, whatever the prompt says.
func TestSystemPathsIgnoreTheEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ProgramFiles", dir)
	t.Setenv("ProgramW6432", dir)
	t.Setenv("ProgramData", dir)
	t.Setenv("SystemDrive", dir) // measured to move ProgramData through the known-folder API
	p, err := SystemPaths()
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range []string{p.Program, p.State, p.Exe(), p.Config(), p.Key()} {
		if strings.HasPrefix(strings.ToLower(got), strings.ToLower(dir)) {
			t.Fatalf("%s follows the environment (%s)", got, dir)
		}
	}
	if !strings.HasSuffix(strings.ToLower(p.Program), `\reminal\helper`) || !strings.HasSuffix(strings.ToLower(p.State), `\reminal-helper`) {
		t.Fatalf("paths = %+v", p)
	}
}
