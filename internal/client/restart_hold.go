// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"sync"
)

// A restart in place (the "restart" control verb: `reminal restart`, an
// upgrade's restart of every session) replaces this process's image, and
// with it everything the process was doing on its own: work running in the
// background here, not in the shell, would end unfinished and unsaid. Such
// work holds the restart instead: it is answered that it waits, and it
// happens by itself once the last of that work is over.

// restartHold, when set, is how much work holds a restart now and what it
// is, in a few words; n 0 is none. Set once, by the work's owner, before
// any restart can be asked.
var restartHold func() (n int, what string)

var (
	restartHoldMu sync.Mutex
	// restartPending is the restart asked while held, run when the hold
	// drops to none: one slot, so it runs once however often it was asked.
	restartPending func()
)

// restartHeld is why a restart asked now waits, or "" when nothing holds
// it. Held, run is kept to be run once the hold is released
// (RestartHoldReleased). Not held, any restart still waiting is dropped:
// the one about to run now is it.
func restartHeld(run func()) string {
	restartHoldMu.Lock()
	defer restartHoldMu.Unlock()
	n, what := 0, ""
	if restartHold != nil {
		n, what = restartHold()
	}
	if n <= 0 {
		restartPending = nil
		return ""
	}
	restartPending = run
	wait := fmt.Sprintf("restart waits for %d background job%s to finish", n, plural(n))
	if what != "" {
		wait += " (" + what + ")"
	}
	return wait + "; it happens by itself after"
}

// RestartHoldReleased is called by the hold's owner when its work drops:
// a restart waiting runs now if nothing holds it any more, and only once.
func RestartHoldReleased() {
	restartHoldMu.Lock()
	run := restartPending
	if run == nil {
		restartHoldMu.Unlock()
		return
	}
	if restartHold != nil {
		if n, _ := restartHold(); n > 0 {
			restartHoldMu.Unlock()
			return
		}
	}
	restartPending = nil
	restartHoldMu.Unlock()
	go run()
}
