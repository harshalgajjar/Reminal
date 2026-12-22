// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"testing"
	"time"
)

// The census is the only thing in the census owner's loop that starts
// processes: an osascript and an ioreg each time. With a display watcher up,
// an idle machine starts none of them tick after tick: one census when the
// owner starts, then one per change, and one per backstop. With no watcher
// (a helper too old to have one) every tick censuses, as it always did.
func TestCensusSpawnsOnlyOnChange(t *testing.T) {
	const tick = 12 * time.Second // vdisplayPoll
	g := newCensusGate()
	now := time.Unix(1_000_000, 0)
	spawns := 0
	// one tick of the loop, with a census that starts its two processes
	step := func(watched bool, stamp string) {
		now = now.Add(tick)
		if g.due(now, watched, stamp) {
			spawns += 2 // osascript + ioreg
			g.ran(now)
		}
	}
	want := func(n int, what string) {
		t.Helper()
		if spawns != n {
			t.Fatalf("%s: %d process starts, want %d", what, spawns, n)
		}
	}

	step(true, "")
	want(2, "the owner's first tick")
	for i := 0; i < 20; i++ { // four idle minutes
		step(true, "")
	}
	want(2, "idle ticks with a watcher")

	g.changed() // the watcher said the displays or the lid changed
	step(true, "")
	want(4, "a change")
	step(true, "")
	want(4, "the tick after a change")

	step(true, "forced") // a test hook's file changed
	want(6, "a test hook's change")
	step(true, "forced")
	want(6, "the hook unchanged")

	// The backstop: one census once censusBackstop has passed since the last.
	n := int(censusBackstop / tick)
	for i := 0; i < n; i++ {
		step(true, "forced")
	}
	want(8, "the backstop")

	// No watcher: every tick, as before.
	for i := 0; i < 3; i++ {
		step(false, "forced")
	}
	want(14, "no watcher")

	// A census that failed is tried again next tick.
	g.changed()
	now = now.Add(tick)
	if !g.due(now, true, "forced") {
		t.Fatal("a change did not make the census due")
	}
	// (failed: ran not called)
	step(true, "forced")
	want(16, "a retry after a failed census")

	// The owner lost the census, or closed-lid mode went off and on: the next
	// tick as owner starts from nothing.
	g.reset()
	step(true, "forced")
	want(18, "the first tick after a reset")
	step(true, "forced")
	want(18, "idle after a reset")
}

// Per day, idle, with a watcher: the census's process starts stay within
// two per backstop, where every 12 s tick started two before.
func TestCensusIdleDayBudget(t *testing.T) {
	const tick = 12 * time.Second
	g := newCensusGate()
	now := time.Unix(1_000_000, 0)
	spawns := 0
	for i := 0; i < int(24*time.Hour/tick); i++ {
		now = now.Add(tick)
		if g.due(now, true, "") {
			spawns += 2
			g.ran(now)
		}
	}
	if budget := 2 * int(24*time.Hour/censusBackstop+1); spawns > budget {
		t.Fatalf("an idle day started %d processes, budget %d", spawns, budget)
	}
	t.Logf("idle day: %d census process starts (was %d)", spawns, 2*int(24*time.Hour/tick))
}
