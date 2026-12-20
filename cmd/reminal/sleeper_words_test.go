// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"reminal/internal/session"
)

// A session asleep is named to a command that works on a session awake
// (rename, restart, repin, stop, keep-awake...). It said "no active reminal
// session on this machine — start one with `reminal`...", with the session
// right there in `reminal list`: the command now says it is asleep and how
// to wake it. And keep-awake on a session asleep said "is kept awake" while
// it went on sleeping: it says it is asleep and is kept awake once woken.
func napper(t *testing.T) {
	t.Helper()
	isolateHome(t)
	if err := session.WriteRestore(session.Restore{ID: "SLEEPY01", Name: "napper", PIN: "12345678", SavedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := session.MarkAsleep("SLEEPY01", session.Asleep{SleptAt: time.Now(), Why: "asked"}); err != nil {
		t.Fatal(err)
	}
}

func TestASessionAsleepIsSaidAsleepNotMissing(t *testing.T) {
	for _, awake := range []bool{false, true} {
		napper(t)
		if awake {
			writeRec(t, session.Active{ID: "AWAKE001", Name: "busy", Headless: true})
		}
		for _, arg := range []string{"napper", "SLEEPY01", "sleepy"} {
			_, err := resolveActive(arg)
			if err == nil {
				t.Fatalf("%q (awake one there %v): resolved to a session awake", arg, awake)
			}
			msg := err.Error()
			if strings.Contains(msg, "no active") || strings.Contains(msg, "start one") || !strings.Contains(msg, "asleep") || !strings.Contains(msg, "reminal wake SLEEPY01") {
				t.Fatalf("%q (awake one there %v): %q, want it said asleep, with reminal wake SLEEPY01", arg, awake, msg)
			}
		}
		// A name that matches nothing at all is still "no session".
		if _, err := resolveActive("nobody"); err == nil || strings.Contains(err.Error(), "asleep") {
			t.Fatalf("a name matching nothing: %v", err)
		}
	}
}

func TestKeepAwakeOnASessionAsleepSaysItSleepsOn(t *testing.T) {
	napper(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	was := os.Stdout
	os.Stdout = w
	runErr := runKeepAwake([]string{"napper"})
	os.Stdout = was
	w.Close()
	out, _ := io.ReadAll(r)
	if runErr != nil {
		t.Fatal(runErr)
	}
	s := string(out)
	if !strings.Contains(s, "asleep") || !strings.Contains(s, "reminal wake SLEEPY01") {
		t.Fatalf("keep-awake on a session asleep said %q: want it said asleep, kept awake once woken", s)
	}
	if !session.AwakePinned("SLEEPY01") {
		t.Fatal("the pin was not kept for its wake")
	}
}
