// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"slices"
	"testing"
)

// The child `reminal add owner` runs as the person under sudo gets their home
// and name and a fixed PATH, and nothing of the environment it was run from:
// not sudo's variables, and not a runtime or temp directory (`sudo -E`).
func TestTheNudgeChildIsThePersons(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/0")
	t.Setenv("TMPDIR", "/tmp/planted")
	t.Setenv("SUDO_USER", "ann")
	t.Setenv("REMINAL_NOTES_SOCK", "/tmp/planted/notes.sock")
	got := asUserEnv("/Users/ann", "ann")
	want := []string{"HOME=/Users/ann", "USER=ann", "LOGNAME=ann", "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	if !slices.Equal(got, want) {
		t.Errorf("child environment %v, want exactly %v", got, want)
	}
}
