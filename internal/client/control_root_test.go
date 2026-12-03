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

// seemPeer makes every control connection seem to come from uid.
func seemPeer(t *testing.T, uid uint32) {
	t.Helper()
	was := controlPeerUID
	controlPeerUID = func(net.Conn) (uint32, bool) { return uid, true }
	t.Cleanup(func() { controlPeerUID = was })
}

// Root may send a session one control verb, "rekey"; every other verb from
// root is refused. This user may send any.
func TestRootMaySendTheControlSocketRekeyOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a session run by root is root's own: it takes every verb")
	}
	seemPeer(t, 0)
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
		{"quit", false},
	} {
		if got := controlVerbFromRootAllowed(nil, c.line); got != c.want {
			t.Errorf("root sending %q: allowed %v, want %v", c.line, got, c.want)
		}
	}
	seemPeer(t, uint32(os.Geteuid()))
	for _, line := range []string{"rekey", "transcript", "atrest-key", "keys abc", "dirhost"} {
		if !controlVerbFromRootAllowed(nil, line) {
			t.Errorf("this user sending %q was refused", line)
		}
	}
}

// A verb root may not send is closed unanswered, as a peer that is not let
// in: here the at-rest key, which a session would otherwise hand over.
func TestRootIsClosedUnansweredForOtherVerbs(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a session run by root is root's own: it takes every verb")
	}
	seemPeer(t, 0)
	a := &Agent{}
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
