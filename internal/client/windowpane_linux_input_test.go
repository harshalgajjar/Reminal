// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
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

// wheelNotches scrolls a window of a Linux host by each delta in turn, down
// for positive and up for negative, through a stand-in xdotool, and returns
// the wheel notches it clicked: positive down, negative up.
func wheelNotches(t *testing.T, id string, deltas ...float64) int {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	fake := "#!/bin/sh\nprintf '%s ' \"$@\" >> \"$XDO_FAKE_OUT\"\necho >> \"$XDO_FAKE_OUT\"\n"
	if err := os.WriteFile(filepath.Join(dir, "xdotool"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDO_FAKE_OUT", log)
	for _, d := range deltas {
		if err := (linuxWindows{}).scroll(winInfo{ID: id, W: 100, H: 100}, 0.5, 0.5, 0, d, ""); err != nil {
			t.Fatalf("scroll(%v): %v", d, err)
		}
	}
	b, _ := os.ReadFile(log)
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		for i := 0; i+4 < len(f); i++ {
			if f[i] == "click" && f[i+1] == "--repeat" {
				r, _ := strconv.Atoi(f[i+2])
				switch f[i+5] {
				case "5":
					n += r
				case "4":
					n -= r
				}
			}
		}
	}
	return n
}

// TestASlowTrackpadScrollsAWindowOfALinuxHostSmoothly: X11 scrolls in whole
// wheel notches, and one notch scrolls Chromium about 120 px, so a notch is
// sent for every 120 px of the window the viewer scrolls by. A slow trackpad
// sends many deltas far smaller than that; they add up, and a notch is sent
// once a whole one has built up. Ten 8 px nudges over a window drawn at about
// a third of its size arrive as about 21 px each, 213 px in all: one notch
// and a bit, where a 40 px notch sent five, 600 px for 213.
func TestASlowTrackpadScrollsAWindowOfALinuxHostSmoothly(t *testing.T) {
	wide := []float64{21.3, 21.3, 21.3, 21.3, 21.3, 21.3, 21.3, 21.3, 21.3, 21.3}
	if got := wheelNotches(t, "0xa1", wide...); got != 1 {
		t.Errorf("ten 21.3 px nudges (213 px) scrolled %d notches, want 1", got)
	}
	narrow := []float64{25.3, 25.3, 25.3, 25.3, 25.3, 25.3, 25.3, 25.3, 25.3, 25.3}
	if got := wheelNotches(t, "0xa2", narrow...); got != 2 {
		t.Errorf("ten 25.3 px nudges (253 px) scrolled %d notches, want 2", got)
	}
	if got := wheelNotches(t, "0xa3", 120); got != 1 {
		t.Errorf("one 120 px scroll scrolled %d notches, want 1", got)
	}
	if got := wheelNotches(t, "0xa4", 400); got != 3 {
		t.Errorf("one 400 px flick scrolled %d notches, want 3", got)
	}
	if got := wheelNotches(t, "0xa5", 1200); got != 10 {
		t.Errorf("one 1200 px flick scrolled %d notches, want 10", got)
	}
	if got := wheelNotches(t, "0xa6", 4000); got != 10 {
		t.Errorf("one 4000 px flick scrolled %d notches, want the cap of 10", got)
	}
	up := []float64{-8, -8, -8, -8, -8, -8, -8, -8, -8, -8, -8, -8, -8, -8, -8}
	if got := wheelNotches(t, "0xa7", up...); got != -1 {
		t.Errorf("fifteen 8 px nudges up scrolled %d notches, want 1 up", got)
	}
	// Turning round drops what had built up the other way: 90 down then 90
	// up and 30 more up is one notch up, not none.
	if got := wheelNotches(t, "0xa8", 90, -90, -30); got != -1 {
		t.Errorf("90 down, 90 up, 30 up scrolled %d notches, want 1 up", got)
	}
	// Each window keeps its own remainder.
	if got := wheelNotches(t, "0xa9", 90) + wheelNotches(t, "0xaa", 90); got != 0 {
		t.Errorf("90 px in each of two windows scrolled %d notches, want 0", got)
	}
}

// TestAPausedTrackpadScrollStartsAfresh: what built up is dropped after a
// second without scrolling, so a nudge long after another does not tip over
// into a notch.
func TestAPausedTrackpadScrollStartsAfresh(t *testing.T) {
	if got := wheelNotches(t, "0xb1", 90); got != 0 {
		t.Fatalf("90 px scrolled %d notches, want 0", got)
	}
	time.Sleep(1100 * time.Millisecond)
	if got := wheelNotches(t, "0xb1", 90); got != 0 {
		t.Errorf("90 px a second after 90 px scrolled %d notches, want 0", got)
	}
}
