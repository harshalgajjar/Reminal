// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

// A "restart" control is answered with a bare "ok" and the restart runs at
// once: nothing in this process makes it wait, so the CLI never has a
// waiting state to show.
func TestARestartControlIsAnsweredOkAndRunsAtOnce(t *testing.T) {
	a := &Agent{}
	ran := restartSeen(a)

	c1, c2 := net.Pipe()
	defer c1.Close()
	go a.handleControlConn(c2)
	_ = c1.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c1.Write([]byte("restart\n")); err != nil {
		t.Fatal(err)
	}
	reply, err := bufio.NewReader(c1).ReadString('\n')
	if err != nil {
		t.Fatalf("restart: no answer: %v", err)
	}
	if reply = strings.TrimRight(reply, "\r\n"); reply != "ok" {
		t.Fatalf("a restart answered %q, want ok", reply)
	}
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("the restart never ran")
	}
	select {
	case <-ran:
		t.Fatal("one restart asked, two ran")
	case <-time.After(300 * time.Millisecond):
	}
}
