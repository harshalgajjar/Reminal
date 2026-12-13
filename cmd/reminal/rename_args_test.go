// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import "testing"

// `reminal rename` used to take a single argument as the new name without
// exception, so `reminal rename --help` (or -h) renamed the current session to
// "--help". parseRenameArgs answers the help flags and rejects a lone option.
func TestParseRenameArgs(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		target  string
		newName string
		help    bool
		wantErr bool
	}{
		{"no args", []string{}, "", "", false, true},
		{"one name for the current session", []string{"build box"}, "", "build box", false, false},
		{"id and a multi-word name", []string{"X8TP", "build", "box"}, "X8TP", "build box", false, false},
		{"--help shows help", []string{"--help"}, "", "", true, false},
		{"-h shows help", []string{"-h"}, "", "", true, false},
		{"--help after an id still shows help", []string{"X8TP", "--help"}, "", "", true, false},
		{"a lone option is a usage error", []string{"-x"}, "", "", false, true},
		// A name that really begins with "-" is still allowed in the two-arg form.
		{"a dashed name in the two-arg form", []string{"X8TP", "-old-name"}, "X8TP", "-old-name", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			target, newName, help, err := parseRenameArgs(c.args)
			if (err != nil) != c.wantErr {
				t.Fatalf("parseRenameArgs(%q) err = %v, wantErr %v", c.args, err, c.wantErr)
			}
			if help != c.help {
				t.Fatalf("parseRenameArgs(%q) help = %v, want %v", c.args, help, c.help)
			}
			if c.wantErr {
				return
			}
			if target != c.target || newName != c.newName {
				t.Fatalf("parseRenameArgs(%q) = (%q, %q), want (%q, %q)", c.args, target, newName, c.target, c.newName)
			}
		})
	}
}
