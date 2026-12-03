// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !linux && !darwin && !windows

package client

import "net"

// peerAllowed: on systems where reminal does not read who is at the other
// end of a local socket (no builds are published for them; a source build
// must still work), it falls back to what guarded these sockets before the
// peer check: the private folder and the 0600 socket (listenPrivate), with
// no check of the peer. Every connection is taken.
func peerAllowed(net.Conn, bool) bool { return true }

// peerUID: not read on this system.
func peerUID(net.Conn) (uint32, bool) { return 0, false }

// peerChecked says whether peerAllowed asks who the peer is here.
const peerChecked = false
