// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"strings"
	"testing"
	"time"

	"reminal/internal/atrest"
	"reminal/internal/session"
)

// TestTwoExposesOfOnePortAreSerialized covers two `reminal expose <same port>`
// racing: without a lock both pass the check-then-write and go live, each with
// its own URL and PIN, and a stray `reminal stop <port>` ends only one. The
// per-port lock makes the claim atomic: while it is held, a second expose waits
// rather than proceeding, then sees the first's record and is turned away, so
// exactly one record for the port exists.
func TestTwoExposesOfOnePortAreSerialized(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	atrest.ResetCacheForTest()
	const port = 8080

	// Hold the port lock, standing in for the winning expose's held critical
	// section (its check through its record write).
	unlock, err := lockPort(port)
	if err != nil {
		t.Fatalf("lockPort: %v", err)
	}

	loser := &Tunnel{sessionID: "LOSERBBB", port: port, startedAt: time.Now()}
	done := make(chan error, 1)
	go func() { done <- loser.claimPortAndRecord() }()

	// While the lock is held the second expose must not proceed: if it does, it
	// has written a second record for the port behind the first's back.
	select {
	case e := <-done:
		t.Fatalf("second expose ran while the port lock was held (err=%v): the claim is not serialized", e)
	case <-time.After(300 * time.Millisecond):
	}

	// The winner records itself, then releases the lock.
	winner := &Tunnel{sessionID: "WINNERAA", port: port, startedAt: time.Now()}
	if _, err := session.WriteActiveReport(winner.activeRecord()); err != nil {
		t.Fatal(err)
	}
	unlock()

	// Now the loser proceeds, sees the winner's record, and is turned away.
	select {
	case e := <-done:
		if e == nil || !strings.Contains(e.Error(), "already exposed") {
			t.Fatalf("loser err = %v, want an 'already exposed' error", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second expose never returned after the lock was released")
	}

	// Exactly one record for the port.
	all, _ := session.ReadAllActive()
	n := 0
	for _, a := range all {
		if a.IsPort() && a.Port == port {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("want exactly one port-%d record, got %d", port, n)
	}
}
