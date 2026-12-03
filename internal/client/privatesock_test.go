// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"net"
	"strings"
	"time"
)

// dialAndRead dials the socket at path and reads what it says: 0 if it said
// "hello", 1 if it closed without, 2 if it could not be dialled. TestMain
// runs it in a process of another user (REMINAL_TEST_DIAL).
func dialAndRead(path string) int {
	c, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return 2
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	b := make([]byte, 5)
	n, _ := c.Read(b)
	if strings.HasPrefix(string(b[:n]), "hello") {
		return 0
	}
	return 1
}
