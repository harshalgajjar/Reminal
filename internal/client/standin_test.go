// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"os/exec"
	"testing"
	"time"
)

// standInUp starts c, a stand-in (REMINAL_TEST_STAND_IN: TestMain says "up"
// and sleeps in it), and returns once it has said so: its exec done and its
// own code running. exec.Cmd.Start returns as the exec is still being done,
// when Linux can still read the process's /proc/<pid>/cmdline as empty: on a
// loaded machine, often enough to fail a test that reads it at once (seen as
// "daemon.pid naming a daemon: daemonRunning false" in a release build).
func standInUp(t *testing.T, c *exec.Cmd) {
	t.Helper()
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	said := make(chan string, 1)
	go func() {
		s, _ := bufio.NewReader(out).ReadString('\n')
		said <- s
	}()
	select {
	case s := <-said:
		if s != "up\n" {
			t.Fatalf("the stand-in said %q, not that it is up", s)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the stand-in never said it is up")
	}
}
