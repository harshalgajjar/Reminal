// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !linux && !darwin

package client

import "net"

// sendQueued is not known here (Windows): only a write that had to wait for
// the send buffer says the link is moving (relayLink.wrote).
func sendQueued(*net.TCPConn) (uint64, bool) { return 0, false }
