// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"strings"
	"testing"
)

func TestAsksHelp(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"-h"}, true},
		{[]string{"--help"}, true},
		{[]string{"X8TP", "--help"}, true},
		{[]string{"foo", "-h", "bar"}, true},
		{[]string{"foo"}, false},
		{[]string{"-y"}, false},
		{[]string{"--", "--help"}, false}, // what follows "--" is another program's args
	}
	for _, c := range cases {
		if got := asksHelp(c.args); got != c.want {
			t.Errorf("asksHelp(%q) = %v, want %v", c.args, got, c.want)
		}
	}
}

func TestCommandUsage(t *testing.T) {
	// Every command the guard covers resolves to exactly one usage row.
	for _, cmd := range []string{
		"stop", "kill", "sleep", "wake", "keep-awake", "prune", "new", "send",
		"notify", "copy", "paste", "connections", "list", "ls", "attach",
		"connect", "info", "qr", "own", "owners", "machines", "restore", "add",
		"doctor", "settings", "completion", "daemon",
	} {
		if rows := commandUsage(cmd); len(rows) != 1 {
			t.Errorf("commandUsage(%q) returned %d rows, want 1: %+v", cmd, len(rows), rows)
		}
	}

	// "own" is its own row, not a prefix hit on "owners" or "add owner".
	if got := commandUsage("own"); len(got) != 1 || !strings.HasPrefix(got[0].cmd, "reminal own ") && got[0].cmd != "reminal own" {
		t.Errorf(`commandUsage("own") = %+v, want the "reminal own" row`, got)
	} else if strings.HasPrefix(got[0].cmd, "reminal owners") {
		t.Errorf(`commandUsage("own") matched the owners row: %+v`, got)
	}

	// "ls" is an alias for the "list" row.
	if got := commandUsage("ls"); len(got) != 1 || !strings.HasPrefix(got[0].cmd, "reminal list") {
		t.Errorf(`commandUsage("ls") = %+v, want the list row`, got)
	}

	// Every guarded command has a usage row (no guard entry without one).
	for cmd := range guardHelp {
		if len(commandUsage(cmd)) == 0 {
			t.Errorf("guardHelp[%q] has no usage row", cmd)
		}
	}

	// A command that is not guarded (answers help itself) is not matched here
	// by accident.
	if got := commandUsage("nope"); len(got) != 0 {
		t.Errorf(`commandUsage("nope") = %+v, want none`, got)
	}
}
