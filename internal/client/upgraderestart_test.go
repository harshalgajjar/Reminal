// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"reminal/internal/session"
)

// An upgrade restarted every session on the machine in the same instant: 37
// at once on one computer, each new image starting, reading its records and
// asking the login shell for its variables together. The machine stalled for
// half a minute, and what the person's shells ran meanwhile raced. Sessions
// now restart a few at a time: the next one is asked once a previous one has
// come back, or once a short wait for it has run out, so one that never comes
// back holds up nothing past that wait.
func TestRestartOtherSessionsStaggersTheRestarts(t *testing.T) {
	const n = 37
	const stuck, refuses = "S05", "S07"
	var list []session.Active
	for i := 0; i < n; i++ {
		list = append(list, session.Active{ID: fmt.Sprintf("S%02d", i), PID: 100000 + i})
	}
	// The process serving the upgrade: restarted after the rest, by its caller.
	list = append(list, session.Active{ID: "SELF", PID: os.Getpid()})

	var (
		mu          sync.Mutex
		inFlight    int
		maxInFlight int
		restarts    = map[string]int{}
		askedAt     = map[string]time.Time{}
	)
	keepList, keepSend, keepWait := restartSessionsList, restartSessionSend, restartWaitReady
	keepCap, keepN := restartReadyCap, restartInFlight
	t.Cleanup(func() {
		restartSessionsList, restartSessionSend, restartWaitReady = keepList, keepSend, keepWait
		restartReadyCap, restartInFlight = keepCap, keepN
	})
	restartReadyCap, restartInFlight = 500*time.Millisecond, 4
	restartSessionsList = func() ([]session.Active, error) {
		return append([]session.Active(nil), list...), nil
	}
	restartSessionSend = func(a *session.Active) error {
		mu.Lock()
		defer mu.Unlock()
		restarts[a.ID]++
		askedAt[a.ID] = time.Now()
		if a.ID == refuses {
			return errors.New("no answer")
		}
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		return nil
	}
	restartWaitReady = func(ctx context.Context, a *session.Active, since time.Time) {
		if a.ID == stuck {
			<-ctx.Done() // never comes back
		} else {
			select {
			case <-time.After(5 * time.Millisecond):
			case <-ctx.Done():
			}
		}
		mu.Lock()
		inFlight--
		mu.Unlock()
	}

	start := time.Now()
	err := restartOtherSessions()
	took := time.Since(start)

	mu.Lock()
	defer mu.Unlock()
	if maxInFlight > restartInFlight {
		t.Errorf("%d sessions were restarting at once, want at most %d", maxInFlight, restartInFlight)
	}
	if maxInFlight < 2 {
		t.Errorf("at most %d session restarting at a time: one by one is too slow", maxInFlight)
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("S%02d", i)
		if restarts[id] != 1 {
			t.Errorf("%s was asked to restart %d times, want once", id, restarts[id])
		}
	}
	if restarts["SELF"] != 0 {
		t.Errorf("the serving session was restarted %d times here; its caller restarts it last", restarts["SELF"])
	}
	if err == nil || !strings.Contains(err.Error(), "1 session ") {
		t.Errorf("err = %v, want the one session that did not restart counted", err)
	}
	// The one that never came back held its own slot for the wait and no more:
	// every session after it was asked before that wait ran out.
	for id, at := range askedAt {
		if at.Sub(askedAt[stuck]) >= restartReadyCap {
			t.Errorf("%s was asked %v after %s, which never came back: it waited past the cap", id, at.Sub(askedAt[stuck]), stuck)
		}
	}
	if took > restartReadyCap+time.Second {
		t.Errorf("restarting %d sessions took %v", n, took)
	}
}

// A remote restart gives the host 45 s in all, its dial and handshake
// included. A host with many sessions that never come back waited the full
// cap for each, a few at a time (100 of them: 75 s), and its caller gave up
// before the answer. The waits now share a budget that leaves room for the
// rest: every session is still asked once, a few at a time, and the whole
// restart is over well inside the 45 s.
func TestAStaggeredRestartOfManyStuckSessionsFitsTheRemoteBudget(t *testing.T) {
	const n, inFlightMax = 100, 4
	const within = 40 * time.Second // the remote 45 s less its dial and handshake
	var list []*session.Active
	for i := 0; i < n; i++ {
		list = append(list, &session.Active{ID: fmt.Sprintf("M%03d", i), PID: 200000 + i})
	}
	var (
		mu          sync.Mutex
		inFlight    int
		maxInFlight int
		restarts    = map[string]int{}
	)
	keepWait, keepCap, keepN := restartWaitReady, restartReadyCap, restartInFlight
	t.Cleanup(func() { restartWaitReady, restartReadyCap, restartInFlight = keepWait, keepCap, keepN })
	restartReadyCap, restartInFlight = 3*time.Second, inFlightMax
	restartWaitReady = func(ctx context.Context, a *session.Active, since time.Time) {
		<-ctx.Done() // never comes back
		mu.Lock()
		inFlight--
		mu.Unlock()
	}
	send := func(a *session.Active) error {
		mu.Lock()
		defer mu.Unlock()
		restarts[a.ID]++
		inFlight++
		maxInFlight = max(maxInFlight, inFlight)
		return nil
	}
	start := time.Now()
	done := make(chan struct{})
	go func() { RestartStaggered(list, send, nil); close(done) }()
	select {
	case <-done:
	case <-time.After(within):
		t.Fatalf("restarting %d sessions that never come back still going after %v", n, within)
	}
	took := time.Since(start)
	mu.Lock()
	defer mu.Unlock()
	for _, a := range list {
		if restarts[a.ID] != 1 {
			t.Errorf("%s was asked to restart %d times, want once", a.ID, restarts[a.ID])
		}
	}
	if maxInFlight > inFlightMax {
		t.Errorf("%d sessions were restarting at once, want at most %d", maxInFlight, inFlightMax)
	}
	t.Logf("%d stuck sessions restarted in %v", n, took)
}
