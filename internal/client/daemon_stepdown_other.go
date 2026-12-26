// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

// stepDownElevatedDaemon is Windows' (an elevated daemon in a person's
// session): never elsewhere.
func stepDownElevatedDaemon() bool { return false }
