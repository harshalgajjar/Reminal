// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"reminal/internal/client"
	"reminal/internal/session"
)

// signOutOutput is what signOutOpenSessions prints, with each of its steps
// said by the test.
func signOutOutput(t *testing.T, root bool, run func(time.Duration, ...string) (int, error), rekey func() client.RekeyResult) string {
	t.Helper()
	wasA, wasR, wasK := actingForAPerson, runAsPerson, rekeySessions
	actingForAPerson = func() bool { return root }
	runAsPerson, rekeySessions = run, rekey
	defer func() { actingForAPerson, runAsPerson, rekeySessions = wasA, wasR, wasK }()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	signOutOpenSessions()
	os.Stdout = stdout
	w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

// Under sudo, root signs the sessions out through a child running as the
// person (`reminal daemon --sign-out`), and never reads them itself.
func TestRootSignsSessionsOutAsThePerson(t *testing.T) {
	var args []string
	signOutOutput(t, true,
		func(_ time.Duration, a ...string) (int, error) { args = a; return 0, nil },
		func() client.RekeyResult {
			t.Fatal("root read the session records itself")
			return client.RekeyResult{}
		})
	if strings.Join(args, " ") != "daemon --sign-out" {
		t.Errorf("the person's child ran %q, want daemon --sign-out", args)
	}
}

// Root with no person to act for says plainly that nothing was signed out,
// and how to finish it.
func TestRootWithNoPersonSaysSessionsWereNotSignedOut(t *testing.T) {
	out := signOutOutput(t, true,
		func(time.Duration, ...string) (int, error) {
			return 0, errors.New("there is no person to act for")
		},
		func() client.RekeyResult {
			t.Fatal("root read the session records itself")
			return client.RekeyResult{}
		})
	if !strings.Contains(out, "were not signed out") || !strings.Contains(out, "reminal repin --all") {
		t.Errorf("output %q, want it to say the sessions were not signed out and how to finish", out)
	}
}

// The person's child counts as done only when it ran to the end (exit 0):
// one that failed (non-zero) or was stopped (-1: the time limit, a signal)
// is said, with the way to finish; a finished one adds nothing.
func TestASignOutThatDidNotFinishIsSaid(t *testing.T) {
	fatal := func() client.RekeyResult {
		t.Fatal("root read the session records itself")
		return client.RekeyResult{}
	}
	for _, code := range []int{-1, 1, 2} {
		out := signOutOutput(t, true, func(time.Duration, ...string) (int, error) { return code, nil }, fatal)
		if !strings.Contains(out, "did not finish") || !strings.Contains(out, "reminal repin --all") {
			t.Errorf("exit %d: %q, want it said that signing out did not finish, and how to finish", code, out)
		}
	}
	if out := signOutOutput(t, true, func(time.Duration, ...string) (int, error) { return 0, nil }, fatal); out != "" {
		t.Errorf("exit 0: %q, want nothing more (the child said what it did)", out)
	}
}

// As the person, every outcome is said: none open; a session that could not
// be reached, named, with the way to finish.
func TestSignOutIsNeverSilent(t *testing.T) {
	none := signOutOutput(t, false, nil, func() client.RekeyResult { return client.RekeyResult{} })
	if !strings.Contains(none, "No open sessions here") {
		t.Errorf("with no session open: %q, want it said", none)
	}
	unreached := signOutOutput(t, false, nil, func() client.RekeyResult {
		return client.RekeyResult{Unreached: []session.Active{{ID: "GONEX234", Name: "build"}}}
	})
	for _, want := range []string{"could not be signed out", "build (GONEX234)", "reminal repin --all"} {
		if !strings.Contains(unreached, want) {
			t.Errorf("with a session not reached: %q, want %q in it", unreached, want)
		}
	}
	current := signOutOutput(t, false, nil, func() client.RekeyResult {
		return client.RekeyResult{Current: []session.Active{{ID: "CURRE234"}}}
	})
	if !strings.Contains(current, "signed out already") {
		t.Errorf("with a session signed out a moment ago: %q, want it said", current)
	}
}
