// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import "net"

// fakeRelayListen listens as usual: how much the kernel holds is not read on
// Windows (sendQueued), so a small window would say nothing more there.
func fakeRelayListen(addr string) (net.Listener, error) { return net.Listen("tcp", addr) }
