// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// peerIsThisUser reports whether the process at the other end of a local
// socket runs as this process's user, or as root (LOCAL_PEERCRED, what
// getpeereid reads). The control and notes sockets take nothing from anyone
// else, whatever their file modes.
func peerIsThisUser(c net.Conn) bool {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return false
	}
	var cred *unix.Xucred
	var serr error
	if err := raw.Control(func(fd uintptr) { cred, serr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED) }); err != nil || serr != nil || cred == nil {
		return false
	}
	return cred.Uid == uint32(os.Geteuid()) || cred.Uid == 0
}

// peerChecked says whether peerIsThisUser asks who the peer is here.
const peerChecked = true
