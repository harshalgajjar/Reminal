// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"reminal/internal/protocol"
	"reminal/internal/pty"
)

// settleCap is resizeSettleCap, said again so these tests build without it.
const settleCap = 300 * time.Millisecond

// firstPart is the first message the relay gets, within a minute.
func firstPart(t *testing.T, r *pacedRig) protocol.Message {
	t.Helper()
	select {
	case m := <-r.msgs:
		return m
	case <-time.After(time.Minute):
		t.Fatal("no message in a minute")
	}
	return protocol.Message{}
}

// settleRig is colouredSession with a real PTY under it (its program does
// nothing; what it "draws" is recorded by the test) and runSender running
// for one viewer.
func settleRig(t *testing.T) *pacedRig {
	t.Helper()
	a := colouredSession(t, 5, 0)
	script := filepath.Join(t.TempDir(), "idle")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 600\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := pty.Start(script)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p := s.Pid(); p > 0 {
			_ = syscall.Kill(p, syscall.SIGKILL)
		}
		_ = s.Close()
		_ = s.Wait()
	})
	go func() {
		b := make([]byte, 4096)
		for {
			if _, err := s.Read(b); err != nil {
				return
			}
		}
	}()
	a.term = s
	return startPacedRig(t, a)
}

// A viewer's size comes before its resume, and resizes the PTY: its snapshot
// is the screen once the program's redraw for that size is in (here 20 ms
// later, an update ended by ESC[?2026l), not the screen at the old size with
// the redraw drawn over it after.
func TestAJoinersSnapshotWaitsForTheRedrawItsResizeAsked(t *testing.T) {
	r := settleRig(t)
	r.a.takeResize(0, protocol.Message{Viewer: "v-test", Cols: 120, Rows: 30})
	go func() {
		time.Sleep(20 * time.Millisecond)
		r.a.record([]byte("\x1b[?2026h\x1b[2J\x1b[HREDRAWN-AT-120x30\x1b[?2026l"))
	}()
	start := time.Now()
	r.join("v-test")
	h, screen := r.part(t, firstPart(t, r))
	took := time.Since(start)
	if !h.Screen {
		t.Fatalf("first: %+v, want the screen", h)
	}
	if !strings.Contains(string(screen), "REDRAWN-AT-120x30") {
		t.Fatalf("the snapshot (after %s) is the screen before the redraw", took)
	}
	if took > settleCap+200*time.Millisecond {
		t.Fatalf("the snapshot took %s, past the cap %s", took, settleCap)
	}
}

// A program that does not redraw on a resize: its joiner's snapshot waits
// only for the quiet, never past the cap.
func TestAJoinersSnapshotAfterAResizeWithNoRedrawIsNotHeldPastTheCap(t *testing.T) {
	r := settleRig(t)
	r.a.takeResize(0, protocol.Message{Viewer: "v-test", Cols: 120, Rows: 30})
	start := time.Now()
	r.join("v-test")
	h, _ := r.part(t, firstPart(t, r))
	took := time.Since(start)
	if !h.Screen {
		t.Fatalf("first: %+v, want the screen", h)
	}
	if took > settleCap+200*time.Millisecond {
		t.Fatalf("the snapshot took %s, past the cap %s", took, settleCap)
	}
}

// A program that keeps drawing after a resize (a spinner, a stream): the
// snapshot goes at the cap. What is typed meanwhile reaches the PTY at once:
// only the sender waits.
func TestAJoinersSnapshotAfterAResizeGoesAtTheCapAndTypingIsNotHeld(t *testing.T) {
	r := settleRig(t)
	r.a.takeResize(0, protocol.Message{Viewer: "v-test", Cols: 120, Rows: 30})
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
				r.a.record([]byte("tick\r\n"))
			}
		}
	}()
	start := time.Now()
	r.join("v-test")
	// Typed while the snapshot waits.
	time.Sleep(30 * time.Millisecond)
	t0 := time.Now()
	if _, err := r.a.typeIn([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > 50*time.Millisecond {
		t.Fatalf("typing took %s while the snapshot waited", d)
	}
	h, _ := r.part(t, firstPart(t, r))
	took := time.Since(start)
	if !h.Screen {
		t.Fatalf("first: %+v, want the screen", h)
	}
	if took < settleCap/2 || took > settleCap+200*time.Millisecond {
		t.Fatalf("the snapshot took %s, want it at the cap (%s)", took, settleCap)
	}
}

// A page opening a session asks for its screen before it can say its size
// (that needs the key): its snapshot waits for the size, then for the redraw
// the resize asks for, and is the final screen, not the old size's.
func TestAJoinersSnapshotWaitsForItsSizeThenTheRedraw(t *testing.T) {
	r := settleRig(t)
	go func() {
		time.Sleep(100 * time.Millisecond)
		r.a.takeResize(0, protocol.Message{Viewer: "v-test", Cols: 120, Rows: 30})
		r.a.record([]byte("\x1b[?2026h\x1b[2J\x1b[HREDRAWN-AT-120x30\x1b[?2026l"))
	}()
	r.join("v-test")
	h, screen := r.part(t, firstPart(t, r))
	if !h.Screen {
		t.Fatalf("first: %+v, want the screen", h)
	}
	if !strings.Contains(string(screen), "REDRAWN-AT-120x30") {
		t.Fatal("the snapshot is the screen at the size before the viewer's")
	}
}

// A program that redraws with no ?2026 around it, and only after a while
// (one that renders a long history first): its redraw is in the snapshot.
func TestAJoinersSnapshotWaitsForASlowRedrawWithNoSyncMarkers(t *testing.T) {
	r := settleRig(t)
	r.a.takeResize(0, protocol.Message{Viewer: "v-test", Cols: 120, Rows: 30})
	go func() {
		time.Sleep(110 * time.Millisecond)
		r.a.record([]byte("\x1b[2J\x1b[HREDRAWN-SLOWLY"))
	}()
	r.join("v-test")
	h, screen := r.part(t, firstPart(t, r))
	if !h.Screen {
		t.Fatalf("first: %+v, want the screen", h)
	}
	if !strings.Contains(string(screen), "REDRAWN-SLOWLY") {
		t.Fatal("the snapshot went before the program began its redraw")
	}
}

// leave is the last viewer leaving (resetViewerSize) and the next one
// connecting, so the sender streams to it again.
func leave(r *pacedRig) {
	r.a.resetViewerSize()
	r.a.viewerSizeMu.Lock()
	r.a.viewerCount = 1
	r.a.viewerSizeMu.Unlock()
}

// A viewer that comes back, after the last one left, at the size the PTY
// already has: nothing is resized, so there is no redraw to wait for and its
// snapshot goes at once. A viewer at another size still resizes and waits.
func TestAJoinerBackAtTheSizeThePTYHasIsNotResizedNorHeld(t *testing.T) {
	r := settleRig(t)
	r.a.takeResize(0, protocol.Message{Viewer: "v-gone", Cols: 120, Rows: 40})
	if c, rows, err := r.a.term.Getsize(); err != nil || c != 120 || rows != 40 {
		t.Fatalf("pty %dx%d (%v), want 120x40", c, rows, err)
	}
	// The last viewer leaves, long after its resize settled.
	time.Sleep(settleCap + 50*time.Millisecond)
	leave(r)
	before := r.a.ptyResizedAt.Load()

	r.a.takeResize(0, protocol.Message{Viewer: "v-test", Cols: 120, Rows: 40})
	if r.a.ptyResizedAt.Load() != before {
		t.Fatal("a join at the size the PTY has resized it")
	}
	start := time.Now()
	r.join("v-test")
	h, _ := r.part(t, firstPart(t, r))
	took := time.Since(start)
	if !h.Screen {
		t.Fatalf("first: %+v, want the screen", h)
	}
	if took > 100*time.Millisecond {
		t.Fatalf("the snapshot took %s, waiting for a redraw no resize asked for", took)
	}

	// Gone again; back at another size: resized, and its snapshot waits.
	leave(r)
	r.a.takeResize(0, protocol.Message{Viewer: "v-other", Cols: 100, Rows: 30})
	if r.a.ptyResizedAt.Load() == before {
		t.Fatal("a join at another size did not resize the PTY")
	}
	if c, rows, err := r.a.term.Getsize(); err != nil || c != 100 || rows != 30 {
		t.Fatalf("pty %dx%d (%v), want 100x30", c, rows, err)
	}
	start = time.Now()
	r.join("v-other")
	h, _ = r.part(t, firstPart(t, r))
	took = time.Since(start)
	if !h.Screen {
		t.Fatalf("first: %+v, want the screen", h)
	}
	if took < settleCap/2 {
		t.Fatalf("the snapshot took %s, not waiting for the resize's redraw", took)
	}
}
