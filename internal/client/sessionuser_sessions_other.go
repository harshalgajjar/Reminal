// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !linux

package client

import (
	"net"
	"time"
)

// sessionUserDial: a machine names no session user's sessions to drive
// except on Linux (sessionuser_sessions_linux.go).
func sessionUserDial(int, time.Duration) (net.Conn, bool, error) { return nil, false, nil }
