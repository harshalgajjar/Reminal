// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestEveryWindowBackendKnowsTheFKeys: F1 to F12 pressed in a window pane
// reach the host as "f1".."f12". The macOS and Linux backends had no such
// names and refused them as unknown keys, so no F-key ever reached a window.
func TestEveryWindowBackendKnowsTheFKeys(t *testing.T) {
	mac := map[string]int{
		"f1": 122, "f2": 120, "f3": 99, "f4": 118, "f5": 96, "f6": 97,
		"f7": 98, "f8": 100, "f9": 101, "f10": 109, "f11": 103, "f12": 111,
	}
	for n := 1; n <= 12; n++ {
		name := fmt.Sprintf("f%d", n)
		if got, ok := darwinKeyCodes[name]; !ok || got != mac[name] {
			t.Errorf("darwinKeyCodes[%q] = %d, %v; want %d", name, got, ok, mac[name])
		}
		if got, want := linuxKeySyms[name], fmt.Sprintf("F%d", n); got != want {
			t.Errorf("linuxKeySyms[%q] = %q, want %q", name, got, want)
		}
	}
}

// TestXdotoolPressesF5AsItsKeysym: a window on a Linux host gets F5 as the
// "F5" keysym, with any modifiers held, rather than an "unknown key" error.
func TestXdotoolPressesF5AsItsKeysym(t *testing.T) {
	dir := t.TempDir()
	got := filepath.Join(dir, "args")
	fake := "#!/bin/sh\nprintf '%s ' \"$@\" > \"$XDO_FAKE_OUT\"\n"
	if err := os.WriteFile(filepath.Join(dir, "xdotool"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDO_FAKE_OUT", got)
	for name, want := range map[string]string{
		"f5":        "key --delay 0 F5 ",
		"ctrl+f5":   "key --delay 0 ctrl+F5 ",
		"shift+f10": "key --delay 0 shift+F10 ",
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
