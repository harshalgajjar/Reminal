// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build darwin

package client

import (
	"net"

	"golang.org/x/sys/unix"
)

// sendQueued is how much of what was written on c the kernel still holds in
// its send buffer (SO_NWRITE).
func sendQueued(c *net.TCPConn) (uint64, bool) {
	rc, err := c.SyscallConn()
	if err != nil {
		return 0, false
	}
	var n int
	var qerr error
	if err := rc.Control(func(fd uintptr) { n, qerr = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_NWRITE) }); err != nil || qerr != nil || n < 0 {
		return 0, false
	}
	return uint64(n), true
}
