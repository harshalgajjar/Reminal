// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import "os"

// An MCP server swaps onto a new binary with exec (maybeReexec), and exec keeps
// the process, children included. A command the old image had started and not
// yet waited for (a keychain lookup on a background goroutine, say) is still
// our child, but the Wait that would have reaped it went with the old image,
// and the new one never heard of it: once it exits it stays a zombie for as
// long as the server runs, which can be weeks. So a swapped-in image, before
// it starts anything of its own, waits for every child it was handed.
func init() {
	if os.Getenv(reloadedEnv) != "" {
		reapInherited()
	}
}

// reapInherited waits, each in a goroutine of its own, for every child this
// process has now. Only right while it has started none itself: a pid taken
// here is then one no exec.Cmd of this image will ever wait for.
func reapInherited() {
	for _, pid := range childPIDs() {
		go waitPID(pid)
	}
}
