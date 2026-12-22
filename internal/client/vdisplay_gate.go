// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import "time"

// censusGate says on which of the census owner's ticks the display census
// runs (vdisplayLoop). The census is an osascript and an ioreg: the only
// processes the loop starts, and every 12 s tick started both, ~14k a day on a
// machine where nothing changed. What it reads changes only when a display
// comes or goes or the lid moves, and the helper's display watcher says when
// that happens; with one running, the census runs on its word, on a change in
// the test hooks' files, and once per censusBackstop in case a word was lost.
// With none (a helper too old to have one, or no helper), every tick, as
// before. Apart from the macOS calls, so it is tested everywhere.
type censusGate struct {
	last    time.Time // the last census; zero: none since the gate was reset
	pending bool      // something changed since the last census
	stamp   string    // the test hooks' files, as last seen
}

func newCensusGate() *censusGate { return &censusGate{} }

// censusBackstop is the longest the owner goes without a census while a
// watcher reports changes.
const censusBackstop = 5 * time.Minute

// due reports whether this tick runs the census. watched: a display watcher
// is up; stamp: what the test hooks' files hold (censusHookStamp).
func (g *censusGate) due(now time.Time, watched bool, stamp string) bool {
	if stamp != g.stamp {
		g.stamp, g.pending = stamp, true
	}
	return !watched || g.pending || g.last.IsZero() || now.Sub(g.last) >= censusBackstop
}

// ran records a census that answered. One that failed is not recorded, so
// it is tried again on the next tick.
func (g *censusGate) ran(now time.Time) { g.last, g.pending = now, false }

// changed records a change the census must look at: the watcher's word, or
// something in the loop (a display of ours or another's gone).
func (g *censusGate) changed() { g.pending = true }

// reset forgets the last census: the owner lost the census, or closed-lid
// mode went off, and what it saw then says nothing about now.
func (g *censusGate) reset() { *g = censusGate{} }
