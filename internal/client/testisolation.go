// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"

	"reminal/internal/session"
)

// realControlDir is the runtime folder real sessions listen in
// (controlsock.go), set only by IsolateForTests; "" in every real run.
var realControlDir string

// IsolateForTests is session.IsolateForTests for a test binary that can
// reach sessions through this package: its home a scratch folder, and its
// control sockets looked for (and listened on) in a scratch runtime folder,
// never the machine's /tmp/reminal-<uid> that real sessions listen in. From
// then on finding or dialling a socket there, or in the real ~/.reminal,
// panics (refuseRealSocket). done removes both folders.
func IsolateForTests() (home string, done func()) {
	realControlDir = controlRuntimeDir()
	home, homeDone := session.IsolateForTests()
	// Short, so a socket's path in it fits.
	rt, err := os.MkdirTemp("", "rt")
	if err != nil {
		panic(err)
	}
	controlRuntimeBase = rt
	if s := ControlSockets(); len(s) != 0 {
		panic(fmt.Sprintf("test isolation: this test binary still sees session sockets: %v", s))
	}
	return home, func() {
		homeDone()
		os.RemoveAll(rt)
	}
}

// refuseRealSocket panics when sock is a real session's control socket while
// this is a test binary isolated by IsolateForTests.
func refuseRealSocket(sock string) {
	if realControlDir != "" && session.PathWithin(sock, realControlDir) {
		panic(fmt.Sprintf("test isolation: a test reached a real session's socket (%s)", sock))
	}
	session.RefuseRealSessions(sock)
}
