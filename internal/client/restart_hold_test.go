// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// controlAnswer sends one control line to a and returns its answer.
func controlAnswer(t *testing.T, a *Agent, line string) string {
	t.Helper()
	c1, c2 := net.Pipe()
	defer c1.Close()
	go a.handleControlConn(c2)
	_ = c1.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c1.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	reply, err := bufio.NewReader(c1).ReadString('\n')
	if err != nil {
		t.Fatalf("%s: no answer: %v", line, err)
	}
	return strings.TrimRight(reply, "\r\n")
}

// holdRestarts makes restartHold report n, as set, for the test.
func holdRestarts(t *testing.T, n *atomic.Int64) {
	t.Helper()
	was := restartHold
	restartHold = func() (int, string) { return int(n.Load()), "a test's job" }
	t.Cleanup(func() {
		restartHold = was
		restartHoldMu.Lock()
		restartPending = nil
		restartHoldMu.Unlock()
	})
}

func TestARestartHeldByBackgroundWorkWaitsAndRunsOnceWhenItEnds(t *testing.T) {
	var held atomic.Int64
	held.Store(1)
	holdRestarts(t, &held)
	a := &Agent{}
	ran := restartSeen(a)

	reply := controlAnswer(t, a, "restart")
	if !strings.HasPrefix(reply, "ok ") || !strings.Contains(reply, "restart waits for 1 background job to finish") ||
		!strings.Contains(reply, "a test's job") || !strings.Contains(reply, "it happens by itself after") {
		t.Fatalf("a held restart answered %q; want ok and that it waits", reply)
	}
	// Asked again while still held: still waiting, still one restart.
	if reply := controlAnswer(t, a, "restart"); !strings.Contains(reply, "restart waits") {
		t.Fatalf("asked again while held, answered %q", reply)
	}
	select {
	case <-ran:
		t.Fatal("the session restarted while background work held it")
	case <-time.After(300 * time.Millisecond):
	}

	// Released while work remains: still no restart.
	RestartHoldReleased()
	select {
	case <-ran:
		t.Fatal("the session restarted while background work still held it")
	case <-time.After(200 * time.Millisecond):
	}

	held.Store(0)
	RestartHoldReleased()
	RestartHoldReleased()
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("the hold dropped to none and the waiting restart never ran")
	}
	select {
	case <-ran:
		t.Fatal("the waiting restart ran twice")
	case <-time.After(300 * time.Millisecond):
	}
}

func TestARestartNothingHoldsRunsAtOnce(t *testing.T) {
	var held atomic.Int64
	holdRestarts(t, &held)
	a := &Agent{}
	ran := restartSeen(a)
	if reply := controlAnswer(t, a, "restart"); reply != "ok" {
		t.Fatalf("an unheld restart answered %q, want ok", reply)
	}
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("an unheld restart never ran")
	}
	// Nothing waits: a later release restarts nothing.
	RestartHoldReleased()
	select {
	case <-ran:
		t.Fatal("a release restarted again after an unheld restart")
	case <-time.After(300 * time.Millisecond):
	}
}
