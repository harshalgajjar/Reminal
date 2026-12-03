// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"testing"
)

// A service that could not be started gives its reason as one line: the
// first the system printed, or the error's own words when it printed none.
func TestAServiceStartErrorSaysWhyInOneLine(t *testing.T) {
	base := errors.New("exit status 1")
	for _, c := range []struct{ out, want string }{
		{"\n  Failed to start reminal-daemon.service: Unit not found.\nSee system logs.\n", "Failed to start reminal-daemon.service: Unit not found."},
		{"", "exit status 1"},
		{"  \n\t\n", "exit status 1"},
	} {
		err := serviceStartError(base, []byte(c.out))
		var se *ServiceStartError
		if !errors.As(err, &se) || se.Reason != c.want {
			t.Errorf("output %q: reason %v, want %q", c.out, se, c.want)
		}
		if !errors.Is(err, base) {
			t.Errorf("output %q: the cause is not kept", c.out)
		}
	}
}
