// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !linux && !darwin && !windows

package client

import "net"

// peerIsThisUser: the peer is not read on this platform, so nothing is
// taken on the control and notes sockets here.
func peerIsThisUser(net.Conn) bool { return false }

// peerChecked says whether peerIsThisUser asks who the peer is here.
const peerChecked = true
