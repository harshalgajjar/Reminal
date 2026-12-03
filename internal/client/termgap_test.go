// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"testing"
	"time"
)

// Two relay sockets feed one count (a new stream linked to the old): the new
// socket's next piece can reach the machine before the old socket's last
// one. It is held, never typed ahead of the gap: the late piece is typed when
// it comes, and then the held one, in order. Typing it ahead dropped the late
// piece as already typed (a key lost).
func TestALaterPieceOnAKnownCountWaitsForTheGap(t *testing.T) {
	const relay = false
	var o termOrder
	for n := uint64(1); n <= 2; n++ {
		if !o.take(1, n, relay) {
			t.Fatalf("piece %d on the first stream was not typed", n)
		}
	}
	if !o.link(2, 1) {
		t.Fatal("the new stream was not linked to the first")
	}
	// The new socket's piece 4 comes before the old socket's piece 3.
	if o.take(2, 4, relay) {
		t.Fatal("piece 4 was typed ahead of piece 3")
	}
	if got := o.place(2, 4, relay); got != termHeld {
		t.Fatalf("piece 4 again: %v, want held (it is held already)", got)
	}
	if !o.take(1, 3, relay) {
		t.Fatal("the late piece 3 was dropped")
	}
	p, ok := o.nextHeld(1)
	if !ok || p.n != 4 {
		t.Fatalf("after piece 3, the held piece next: %+v %v, want piece 4", p, ok)
	}
	if _, ok := o.nextHeld(1); ok {
		t.Fatal("a piece was handed back twice")
	}
	// Counted as typed: its copies again are dropped, the next is typed.
	if o.take(2, 4, relay) || !o.take(2, 5, relay) {
		t.Fatal("after the held piece, the count did not go on from it")
	}
	// A count's first piece may begin anywhere (a count forgotten for room,
	// a stream not linked): typed, never held.
	if !o.take(7, 40, relay) {
		t.Fatal("a new count's first piece was held")
	}
	// The channel's copy past the next is still left for the relay to bring.
	if o.place(7, 42, true) != termDrop {
		t.Fatal("a channel copy past the next was not left for the relay")
	}
}

// What is held past a gap that never fills is typed after a while, in order,
// the gap gone over: a viewer that cannot send the missing piece again must
// not have every key after it held for good.
func TestPiecesHeldPastAGapAreTypedWhenItNeverFills(t *testing.T) {
	const relay = false
	var o termOrder
	o.take(1, 1, relay)
	o.link(2, 1)
	if o.take(2, 3, relay) || o.take(2, 4, relay) {
		t.Fatal("pieces past the gap were typed at once")
	}
	got := o.releaseHeld(1)
	if len(got) != 2 || got[0].n != 3 || got[1].n != 4 {
		t.Fatalf("released: %+v, want pieces 3 and 4 in order", got)
	}
	if o.take(1, 2, relay) || !o.take(2, 5, relay) {
		t.Fatal("after the release, the count did not go on from the last released piece")
	}
}

// Held pieces that cannot be typed when their gap is gone over (the session
// asleep, or the terminal refusing a write) stay held, uncounted, with a
// release armed anew: counted but never typed, the next ack would confirm
// them to the viewer and they would leave its chip unsaid. The same for a
// piece the filled gap would type next.
func TestHeldPiecesThatCannotBeTypedStayHeld(t *testing.T) {
	saved := termHoldMax
	termHoldMax = time.Hour // armed, never fired here
	defer func() { termHoldMax = saved }()
	const relay = false
	a := &Agent{}
	a.sleeping.Store(true)
	a.termIn.mu.Lock()
	defer a.termIn.mu.Unlock()
	o := &a.termIn
	o.take(1, 1, relay)
	o.link(2, 1)
	o.take(2, 3, relay)
	o.take(2, 4, relay)
	a.typeTermPieces(1, o.releaseHeld(1))
	if o.last[1] != 2 || len(o.held[1]) != 2 || o.holdGen[1] != 1 {
		t.Fatalf("after a release that typed nothing: last %d, %d held, release armed %d times; want 2, 2, 1", o.last[1], len(o.held[1]), o.holdGen[1])
	}
	a.typeHeldNext(1)
	if o.last[1] != 2 || len(o.held[1]) != 2 || o.holdGen[1] != 2 {
		t.Fatalf("after a next piece that could not be typed: last %d, %d held, release armed %d times; want 2, 2, 2", o.last[1], len(o.held[1]), o.holdGen[1])
	}
}
