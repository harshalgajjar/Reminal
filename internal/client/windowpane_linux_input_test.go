// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeXdotool puts a stand-in xdotool first on PATH that writes the
// arguments of its last run to the returned file.
func fakeXdotool(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	got := filepath.Join(dir, "args")
	fake := "#!/bin/sh\nprintf '%s ' \"$@\" > \"$XDO_FAKE_OUT\"\n"
	if err := os.WriteFile(filepath.Join(dir, "xdotool"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDO_FAKE_OUT", got)
	return got
}

// TestCmdActsAsCtrlInAWindowOfALinuxHost: a Mac viewer copies, pastes and
// opens tabs with Cmd, while the apps of a Linux host use Ctrl for the same
// things. Cmd pressed in a window pane of a Linux host reaches the window as
// Ctrl, and Cmd and Ctrl held together press Ctrl once.
func TestCmdActsAsCtrlInAWindowOfALinuxHost(t *testing.T) {
	got := fakeXdotool(t)
	for name, want := range map[string]string{
		"cmd+c":       "key --delay 0 ctrl+c ",
		"cmd+v":       "key --delay 0 ctrl+v ",
		"cmd+shift+t": "key --delay 0 ctrl+shift+t ",
		"cmd+left":    "key --delay 0 ctrl+Left ",
		"cmd+ctrl+x":  "key --delay 0 ctrl+x ",
		"ctrl+cmd+x":  "key --delay 0 ctrl+x ",
		"ctrl+c":      "key --delay 0 ctrl+c ",
		"alt+f4":      "key --delay 0 alt+F4 ",
	} {
		if err := (linuxWindows{}).key(winInfo{ID: "0x1"}, name); err != nil {
			t.Errorf("key(%q): %v", name, err)
			continue
		}
		if b, _ := os.ReadFile(got); string(b) != want {
			t.Errorf("key(%q) ran xdotool %q, want %q", name, b, want)
		}
	}
}
