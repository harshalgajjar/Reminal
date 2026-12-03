// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !linux && !darwin && !windows

package client

import "net"

// peerAllowed: the peer is not read on this platform, so nothing is taken on
// a local socket here.
func peerAllowed(net.Conn, bool) bool { return false }

// peerChecked says whether peerAllowed asks who the peer is here.
const peerChecked = true
