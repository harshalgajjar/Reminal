// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"testing"
	"time"

	"reminal/internal/protocol"
)

// joinWithSize is a paced viewer's resume from nothing that says its size
// (cols by rows; 0 by 0 for a page that says none), as the TypeResume case
// takes it.
func (r *pacedRig) joinWithSize(viewer string, cols, rows uint16) {
	r.a.noteSnapshotJoiner(viewer, snapCapParts, true, 0)
	r.a.noteJoinerSize(viewer, cols, rows)
	r.cursorCh <- 0
}

// atSize sizes the PTY to cols by rows through a viewer that then leaves,
// long after its resize settled: the PTY keeps the size, no viewer is left.
func atSize(t *testing.T, r *pacedRig, cols, rows uint16) {
	t.Helper()
	r.a.takeResize(0, protocol.Message{Viewer: "v-gone", Cols: cols, Rows: rows})
	if c, rr, err := r.a.term.Getsize(); err != nil || c != cols || rr != rows {
		t.Fatalf("pty %dx%d (%v), want %dx%d", c, rr, err, cols, rows)
	}
	time.Sleep(settleCap + 50*time.Millisecond)
	leave(r)
}

// A page opening a session says its size on the resume it sends behind the
// handshake. When that is the size the PTY already has, there is nothing to
// resize and no redraw coming: its snapshot goes at once, without waiting
// joinSizeWait for the size it can say sealed only once it has the key.
func TestAJoinerWhoseResumeSaysThePTYsSizeIsNotHeldForItsResize(t *testing.T) {
	r := settleRig(t)
	atSize(t, r, 120, 40)
	start := time.Now()
	r.joinWithSize("v-test", 120, 40)
	h, _ := r.part(t, firstPart(t, r))
	took := time.Since(start)
	if !h.Screen {
		t.Fatalf("first: %+v, want the screen", h)
	}
	if took > joinSizeWait/3 {
		t.Fatalf("the snapshot took %s, waiting for a size the resume already said (joinSizeWait %s)", took, joinSizeWait)
	}
	// Its sealed size, when it comes, finds the PTY at that size already.
	before := r.a.ptyResizedAt.Load()
	r.a.takeResize(0, protocol.Message{Viewer: "v-test", Cols: 120, Rows: 40})
	if r.a.ptyResizedAt.Load() != before {
		t.Fatal("the sealed size that matches the PTY resized it")
	}
}

// The resume is not sealed: anyone who reaches the relay can send one. Its
// size never resizes the PTY, and a size other than the PTY's leaves the
// snapshot waiting for the sealed size, as before.
func TestAResumesSizeNeverResizesThePTY(t *testing.T) {
	r := settleRig(t)
	atSize(t, r, 120, 40)
	before := r.a.ptyResizedAt.Load()
	start := time.Now()
	r.joinWithSize("v-test", 80, 24)
	h, _ := r.part(t, firstPart(t, r))
	took := time.Since(start)
	if !h.Screen {
		t.Fatalf("first: %+v, want the screen", h)
	}
	if r.a.ptyResizedAt.Load() != before {
		t.Fatal("an unsealed resume resized the PTY")
	}
	if c, rows, err := r.a.term.Getsize(); err != nil || c != 120 || rows != 40 {
		t.Fatalf("pty %dx%d (%v), want 120x40 untouched", c, rows, err)
	}
	if took < joinSizeWait*2/3 {
		t.Fatalf("the snapshot took %s: a size the PTY does not have skipped the wait", took)
	}
}

// Sizes past the bounds a sealed report is taken at are clamped as it is: a
// resume saying 65535 by 65535 is 1000 by 500, which the PTY is not, and
// one under the minimums is no size at all.
func TestAResumesSizeIsBoundedAsASealedOneIs(t *testing.T) {
	r := settleRig(t)
	atSize(t, r, maxTermCols, maxTermRows)
	start := time.Now()
	r.joinWithSize("v-test", 65535, 65535)
	if h, _ := r.part(t, firstPart(t, r)); !h.Screen {
		t.Fatalf("first: %+v, want the screen", h)
	}
	if took := time.Since(start); took > joinSizeWait/3 {
		t.Fatalf("a size clamped to the PTY's took %s", took)
	}
	r.a.noteSnapshotJoiner("v-small", snapCapParts, true, 0)
	r.a.noteJoinerSize("v-small", 5, 2)
	if r.a.joinerSizesIn([]string{"v-small"}) {
		t.Fatal("a size under the minimums was taken")
	}
}

// Control: a page from before this says no size on its resume, and its
// snapshot waits for its size as it always did.
func TestAJoinerWhoseResumeSaysNoSizeIsHeldAsBefore(t *testing.T) {
	r := settleRig(t)
	atSize(t, r, 120, 40)
	start := time.Now()
	r.joinWithSize("v-test", 0, 0)
	if h, _ := r.part(t, firstPart(t, r)); !h.Screen {
		t.Fatalf("first: %+v, want the screen", h)
	}
	if took := time.Since(start); took < joinSizeWait*2/3 {
		t.Fatalf("the snapshot took %s, not waiting for a size never said", took)
	}
}
