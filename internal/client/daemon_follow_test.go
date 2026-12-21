// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"testing"
	"time"

	"reminal/internal/session"
)

// After an upgrade every session kept running the old binary: `reminal
// upgrade` here (and the last step of --all-owned-machines) replaced it and
// restarted the daemon, and nothing moved the sessions. 33 of 33 stayed on
// it, at 400% of the CPU the new one fixed, until a `reminal restart --all`
// by hand. The daemon, started anew on the new binary by every upgrade,
// moves them: each session on an older one, or one that does not say (from
// before sessions said), restarted in place (its shell, its agent and its
// conversation kept), one at a time, and only once nobody has typed in it
// for a while: never under someone's fingers.
func TestSessionsFollowTheDaemonOntoItsBinaryWhenNobodyTypes(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	recs := []session.Active{
		{ID: "UNSAID01", PID: 101},                                                            // from before sessions said: behind, quiet
		{ID: "OLDQUIET", PID: 102, Version: "3.22.59"},                                        // behind, quiet
		{ID: "OLDTYPED", PID: 103, Version: "3.22.59", LastInput: now.Add(-30 * time.Second)}, // behind, typed just now
		{ID: "SAMEVER1", PID: 104, Version: "3.22.61"},                                        // on this one
		{ID: "NEWERVER", PID: 105, Version: "3.22.70"},                                        // on a newer one: never moved back
		{ID: "PORTFWD1", PID: 106, Kind: "port", Port: 8080},                                  // a forward: not a shell
		{ID: "NOPID001", PID: 0, Version: "3.22.59"},                                          // not running
		{ID: "OLDLONG1", PID: 108, Version: "3.22.59", LastInput: now.Add(-10 * time.Minute)},
	}
	var restarted []int
	fail := map[int]bool{}
	oldRestart, oldRead, oldGap := followRestart, followSessions, followGap
	followRestart = func(pid int) error {
		restarted = append(restarted, pid)
		if fail[pid] {
			return errors.New("busy")
		}
		return nil
	}
	followSessions = func() ([]session.Active, error) { return recs, nil }
	// Each read again just before it is asked: as listed.
	oldOne := followRecord
	followRecord = func(id string) (session.Active, bool) {
		for _, r := range recs {
			if r.ID == id {
				return r, true
			}
		}
		return session.Active{}, false
	}
	followGap = 0
	t.Cleanup(func() { followRestart, followSessions, followRecord, followGap = oldRestart, oldRead, oldOne, oldGap })

	f := newFollower("3.22.61")
	f.pass(now, nil)
	if want := []int{101, 102, 108}; !equalInts(restarted, want) {
		t.Fatalf("first pass restarted %v, want %v (behind and nobody typing; never a session typed in, on this or a newer binary, a forward, or one not running)", restarted, want)
	}

	// Restarted, each says the new version; the one typed in is quiet now.
	for i := range recs {
		if recs[i].PID == 101 || recs[i].PID == 102 || recs[i].PID == 108 {
			recs[i].Version = "3.22.61"
		}
	}
	restarted = nil
	f.pass(now.Add(3*time.Minute), nil)
	if want := []int{103}; !equalInts(restarted, want) {
		t.Fatalf("once nobody typed for a while: restarted %v, want %v", restarted, want)
	}

	// One that cannot restart is asked again, a few times, not forever.
	recs = []session.Active{{ID: "STUCK001", PID: 201, Version: "3.22.59"}}
	fail[201] = true
	restarted = nil
	for i := 0; i < 10; i++ {
		f.pass(now.Add(time.Duration(10+i)*time.Minute), nil)
	}
	if n := len(restarted); n == 0 || n > followTries {
		t.Fatalf("a session that cannot restart was asked %d times, want 1 to %d", n, followTries)
	}

	// A build that does not say its version moves nothing.
	restarted = nil
	recs = []session.Active{{ID: "UNSAID02", PID: 301}}
	newFollower("dev").pass(now, nil)
	if len(restarted) != 0 {
		t.Fatalf("a dev daemon restarted %v", restarted)
	}
}

// What the daemon reads to tell: each session's record says the binary it
// runs.
func TestASessionsRecordSaysItsVersion(t *testing.T) {
	a := &Agent{sessionID: "VERSION1", startedAt: time.Now(), version: "3.22.61"}
	if got := a.activeRecord(0).Version; got != "3.22.61" {
		t.Fatalf("a session's record says version %q, want 3.22.61", got)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A pass reads every session's record once, at its start, and asks them one
// at a time, followGap apart: the k-th is asked (k-1) gaps later. One read as
// quiet that someone starts typing in before its turn is not asked: it is
// read again just before (a real machine on 3.2.52: a session restarted about
// 4 s into a person's typing, the 2nd of 7 in its pass).
func TestASessionTypedInAfterThePassReadItIsNotMovedUnderTheTyping(t *testing.T) {
	now := time.Now()
	quiet := now.Add(-10 * time.Minute)
	recs := []session.Active{
		{ID: "FIRST001", PID: 401, Version: "3.22.59", LastInput: quiet},
		{ID: "LATE0001", PID: 402, Version: "3.22.59", LastInput: quiet},
	}
	var asked []int
	oldRestart, oldRead, oldOne, oldGap := followRestart, followSessions, followRecord, followGap
	followRestart = func(pid int) error {
		asked = append(asked, pid)
		if pid == 401 {
			// While the first is being moved, someone starts typing in the second.
			recs[1].LastInput = time.Now()
		}
		return nil
	}
	followSessions = func() ([]session.Active, error) { return append([]session.Active(nil), recs...), nil }
	followRecord = func(id string) (session.Active, bool) {
		for _, r := range recs {
			if r.ID == id {
				return r, true
			}
		}
		return session.Active{}, false
	}
	followGap = 10 * time.Millisecond
	t.Cleanup(func() { followRestart, followSessions, followRecord, followGap = oldRestart, oldRead, oldOne, oldGap })

	newFollower("3.22.61").pass(now, nil)
	if want := []int{401}; !equalInts(asked, want) {
		t.Fatalf("asked %v, want %v: the second was typed in after the pass read it, before its turn", asked, want)
	}
}
