// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import "net"

// peerAllowed: not checked on Windows yet. There the sockets are guarded
// by the access control of the folder they are in (the user's profile).
func peerAllowed(net.Conn, bool) bool { return true }

// peerChecked says whether peerAllowed asks who the peer is here.
const peerChecked = false
