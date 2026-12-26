// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"net"
	"os"
	"testing"
	"time"
)

// Root may send a session one control verb, "rekey"; every other verb from
// root is refused. This user may send any, and so may a peer the system
// cannot name.
func TestRootMaySendTheControlSocketRekeyOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a session run by root is root's own: it takes every verb")
	}
	for _, c := range []struct {
		line string
		want bool
	}{
		{"rekey", true},
		{"dirhost", false}, // its sender runs as the person since #683
		{"transcript", false},
		{"atrest-key", false},
		{"keys abc", false},
		{"pin", false},
		{"restart", false},
		{"image", false}, // a staggered restart's caller runs as the person
		{"quit", false},
	} {
		if got := controlVerbAllowed(0, true, c.line); got != c.want {
			t.Errorf("root sending %q: allowed %v, want %v", c.line, got, c.want)
		}
	}
	for _, line := range []string{"rekey", "transcript", "atrest-key", "keys abc", "dirhost", "image"} {
		if !controlVerbAllowed(uint32(os.Geteuid()), true, line) {
			t.Errorf("this user sending %q was refused", line)
		}
		// Where the system cannot say who the peer is, the listener alone
		// decided who connects.
		if !controlVerbAllowed(0, false, line) {
			t.Errorf("a peer not named sending %q was refused", line)
		}
	}
}

// A verb root may not send is closed unanswered, as a peer that is not let
// in: here the at-rest key, which a session would otherwise hand over.
func TestRootIsClosedUnansweredForOtherVerbs(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a session run by root is root's own: it takes every verb")
	}
	// Every connection to this Agent seems to come from root.
	a := &Agent{controlPeerUID: func(net.Conn) (uint32, bool) { return 0, true }}
	c1, c2 := net.Pipe()
	defer c1.Close()
	go a.handleControlConn(c2)
	_ = c1.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c1.Write([]byte("atrest-key\n")); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(c1).ReadString('\n'); err == nil {
		t.Fatalf("root was answered %q for the at-rest key", line)
	}
}
