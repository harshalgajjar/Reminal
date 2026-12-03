// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// A connection from this user's own process is taken; where the peer is
// checked, one the system cannot name a peer for (not a unix socket) is not.
func TestThePeerCheckTakesOnlyThisUser(t *testing.T) {
	// Not t.TempDir(): macOS caps a unix socket path at 104 bytes.
	dir, err := os.MkdirTemp("", "rp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "p.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("no unix sockets here: %v", err)
	}
	defer ln.Close()
	got := make(chan bool, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			got <- false
			return
		}
		defer c.Close()
		got <- peerAllowed(c, false)
	}()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !<-got {
		t.Error("this user's own connection was refused")
	}
	if !peerChecked {
		return
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if peerAllowed(a, true) {
		t.Error("a connection with no peer to name was taken")
	}
}
