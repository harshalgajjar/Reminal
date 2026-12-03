// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"net"
	"os"
	"sync"
)

// Every local (AF_UNIX) socket this program serves is made by listenPrivate
// (privatesock_unix.go, privatesock_windows.go), or, for the snap browser's
// socket, by the same steps through an opened folder (snapBrowserListen):
//
//   - its folder is this user's alone first (0700, made or tightened);
//   - it is bound at a short random name in that folder, set to 0600, and
//     only then renamed to its own name, so its name never stands for a
//     socket of any other mode, not even for a moment;
//   - a socket whose mode could not be set is not served (errNotPrivate);
//   - every connection it accepts is checked: only this user, or root where
//     the socket has a root client (peerListener).
//
// On Windows a socket's mode means nothing and its folder's access control
// (the user's profile) governs who reaches it: there the socket is made as
// before, and the peer check is the Windows one (peer_owner_windows.go).

// errNotPrivate: the socket, or its folder, could not be made this user's
// alone, so it is not served.
var errNotPrivate = errors.New("could not be made private")

// peerListener is a listener whose Accept takes only connections peerAllowed
// takes (this user; root too where allowRoot), closing the rest unanswered.
// Close also removes the socket's name, if it is still this socket's.
type peerListener struct {
	net.Listener
	allowRoot bool
	path      string      // the socket's name ("" when not removed here)
	info      os.FileInfo // the socket as named, to tell it from a newer one
	closeOnce sync.Once
}

func (l *peerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if peerAllowed(c, l.allowRoot) {
			return c, nil
		}
		_ = c.Close()
	}
}

func (l *peerListener) Close() error {
	err := l.Listener.Close()
	l.closeOnce.Do(func() {
		if l.path == "" || l.info == nil {
			return
		}
		// Only this socket's own name: a newer one bound at the same path
		// since (a session's listener made again) is left alone.
		if now, serr := os.Lstat(l.path); serr == nil && os.SameFile(now, l.info) {
			_ = os.Remove(l.path)
		}
	})
	return err
}
