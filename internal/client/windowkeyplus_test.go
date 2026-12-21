// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"slices"
	"testing"
)

// TestAChordOnThePlusKeyKeepsItsPlus: Ctrl+Plus (zoom in) reaches a window
// pane as "ctrl++", or "ctrl+shift++" where + is shifted. Split on every
// "+", the key itself was lost: the base came out empty, and the window got
// nothing (the xdotool backend refused an empty key).
func TestAChordOnThePlusKeyKeepsItsPlus(t *testing.T) {
	for _, c := range []struct {
		name string
		mods []string
		base string
	}{
		{"ctrl++", []string{"ctrl"}, "+"},
		{"ctrl+shift++", []string{"ctrl", "shift"}, "+"},
		{"cmd++", []string{"cmd"}, "+"},
		{"+", nil, "+"},
		{"ctrl+c", []string{"ctrl"}, "c"},
		{"ctrl+shift+t", []string{"ctrl", "shift"}, "t"},
		{"ctrl-a", []string{"ctrl"}, "a"},
	} {
		mods, base := splitKeyChord(c.name)
		if !slices.Equal(mods, c.mods) || base != c.base {
			t.Errorf("splitKeyChord(%q) = %v %q, want %v %q", c.name, mods, base, c.mods, c.base)
		}
	}
}

// TestXdotoolGetsThePlusKeyByName: xdotool splits its key argument on "+"
// and skips the empty pieces, so "ctrl++" pressed Ctrl alone; the key has to
// go by its keysym name.
func TestXdotoolGetsThePlusKeyByName(t *testing.T) {
	if got := linuxKeySyms["+"]; got != "plus" {
		t.Fatalf(`linuxKeySyms["+"] = %q, want "plus"`, got)
	}
}
