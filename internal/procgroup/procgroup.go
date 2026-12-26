// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

// Package procgroup bounds a child process and everything it starts. A shell
// run for its PATH, or an agent's own `mcp add`, may leave children behind
// that hold the pipes open; without this, a timeout kills the child and then
// waits on the grandchildren forever.
package procgroup

import "os/exec"

// Bound makes cmd's timeout real: the child runs in its own process group,
// cancelling the context ends the whole group (asked first, then made to:
// see setGroup), and Wait gives up on the pipes a moment after the child is
// gone.
func Bound(cmd *exec.Cmd) {
	setGroup(cmd)
	cmd.WaitDelay = waitDelay
}

// BoundSession is Bound with the child in a session of its own (setsid), led
// by it: no controlling terminal it could stop on reading, and its session's
// process group for a timeout to end whole. Not with Bound as well: a
// session's leader cannot be put in a group.
func BoundSession(cmd *exec.Cmd) {
	setSession(cmd)
	cmd.WaitDelay = waitDelay
}
