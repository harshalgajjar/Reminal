// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// peerAllowed reports whether the process at the other end of a local socket
// runs as this process's user, or as root where allowRoot (SO_PEERCRED).
// Every local socket (listenPrivate) takes nothing from anyone else,
// whatever its file mode.
func peerAllowed(c net.Conn, allowRoot bool) bool {
	uid, ok := peerUID(c)
	return ok && (uid == uint32(os.Geteuid()) || (allowRoot && uid == 0))
}

// peerUID is the uid of the process at the other end of a local socket
// (SO_PEERCRED); false when the system cannot say.
func peerUID(c net.Conn) (uint32, bool) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, false
	}
	var cred *unix.Ucred
	var serr error
	if err := raw.Control(func(fd uintptr) { cred, serr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil || serr != nil || cred == nil {
		return 0, false
	}
	return cred.Uid, true
}

// peerChecked says whether peerAllowed asks who the peer is here.
const peerChecked = true
