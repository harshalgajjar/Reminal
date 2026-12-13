// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"os"
	"path/filepath"
	"testing"
)

// A folder that is a real folder when the path is checked, swapped for a link
// out of home before it is made, must not let a folder land outside home. The
// make descends from an open handle on home with O_NOFOLLOW, so the swapped link
// is refused rather than followed, and nothing is created outside home.
func TestMakeSpawnDirRefusesASwapToOutsideHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	outside := t.TempDir() // a real folder NOT under home
	if err := os.Mkdir(filepath.Join(home, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The attacker's move: after the path has been checked (and home opened),
	// swap ~/a for a link to a folder outside home, right before it is walked.
	mkdirUnderHomeRace = func() {
		if err := os.Remove(filepath.Join(home, "a")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(home, "a")); err != nil {
			t.Skipf("symlinks unavailable here: %v", err)
		}
	}
	t.Cleanup(func() { mkdirUnderHomeRace = nil })

	err := makeSpawnDir("~/a/b")
	if err == nil {
		t.Fatal("a folder swapped for a link out of home should be refused")
	}
	if dirExists(filepath.Join(outside, "b")) {
		t.Fatal("a folder was created OUTSIDE home through the swapped link")
	}
	if dirExists(filepath.Join(home, "a", "b")) {
		t.Fatal("b was created under the swapped link")
	}
}
