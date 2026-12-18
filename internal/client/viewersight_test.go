// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"testing"
	"time"

	"reminal/internal/protocol"
)

// A viewer seen again on the relay ends its direct channel's grace, and the
// count must come down with it. When a viewer leaves (or a tab's own socket
// is made again) every peer enters its grace and counts as a viewer; the tab's
// report ends its own peer's grace (peerViewerSeen), but the count was only
// worked out again when a grace ran out, which one ended this way never does.
// It stayed one too many for good: a covered tab, its socket made again, read
// as viewers 2, away 1 (counted as one looking at it), until the tab was
// reloaded.
func TestAViewerSeenAgainLeavesTheCount(t *testing.T) {
	a := &Agent{}
	a.paused.Store(true) // no active record written here
	a.viewerSizeMu.Lock()
	a.viewerCount = 1 // the relay's: the one tab, its socket made again
	a.viewerSizeMu.Unlock()
	a.rtcPeers = map[string]*rtcPeer{"p1": {viewer: "tab-a", graceUntil: time.Now().Add(time.Hour)}} // its channel, in its grace
	a.updateActiveViewers(1 + a.peersInGrace())
	if got := a.curViewers.Load(); got != 2 {
		t.Fatalf("set-up: %d viewers, want 2 (the tab and its channel in its grace)", got)
	}
	// The tab, covered, answers the agent's ask (a report with its sight).
	a.takeResize(5, protocol.Message{Viewer: "tab-a", Away: true})
	if got := a.peersInGrace(); got != 0 {
		t.Fatalf("its channel is still in its grace: %d", got)
	}
	v := int(a.curViewers.Load())
	if v != 1 || v-a.sight.awayOf(v) != 0 {
		t.Fatalf("viewers %d, away %d: someone counted as looking at a covered tab's session", v, a.sight.awayOf(v))
	}
}

// A tab whose terminal is covered by a view that takes its place has no size
// to report (nothing to measure). It still says it is away, on a report with
// no size: the agent counts it away, also after a leave forgot every report
// (the agent asks again, and this is the answer) and on a new stream of its
// own (a re-attach). Taken as looking instead, it held a moved tab's old copy
// "viewing" for good. Such a report never sizes the terminal.
func TestASizelessReportStillSaysItsSight(t *testing.T) {
	a := &Agent{}
	a.paused.Store(true) // no active record written here
	a.takeResize(7, protocol.Message{Viewer: "tab-a", Away: true})
	if got := a.sight.awayOf(1); got != 1 {
		t.Fatalf("a covered tab with no size to report: away %d, want 1 (taken as looking)", got)
	}
	a.sight.clear() // another viewer left: every report forgotten, every viewer asked again
	a.takeResize(7, protocol.Message{Viewer: "tab-a", Away: true})
	if got := a.sight.awayOf(1); got != 1 {
		t.Fatalf("after a leave, its answer: away %d, want 1", got)
	}
	a.sight.clear() // its own socket made again (a re-attach): a new stream
	a.takeResize(9, protocol.Message{Viewer: "tab-a", Away: true})
	if got := a.sight.awayOf(1); got != 1 {
		t.Fatalf("after its re-attach: away %d, want 1", got)
	}
	a.takeResize(9, protocol.Message{Viewer: "tab-a", Away: false})
	if got := a.sight.awayOf(1); got != 0 {
		t.Fatalf("uncovered (still nothing to measure): away %d, want 0", got)
	}
	a.sizeBook.mu.Lock()
	n := len(a.sizeBook.wraps)
	a.sizeBook.mu.Unlock()
	if n != 0 {
		t.Errorf("a report with no size sized the terminal: %d wraps", n)
	}
}

// Viewers say their terminal is out of sight per tab; the record carries how
// many of the attached are away, never more than are attached, and forgets it
// with the sizes when anyone leaves.
func TestViewerSight(t *testing.T) {
	var s viewerSight
	if s.awayOf(2) != 0 {
		t.Fatal("away before anyone said so")
	}
	if !s.note("tab-a", true) || s.awayOf(2) != 1 {
		t.Fatal("a tab going away was not counted")
	}
	if s.note("tab-a", true) {
		t.Error("the same report twice counted as a change")
	}
	s.note("tab-b", true)
	if s.awayOf(1) != 1 {
		t.Errorf("more away (%d) than attached (1)", s.awayOf(1))
	}
	if !s.note("tab-a", false) || s.awayOf(2) != 1 {
		t.Error("a tab coming back was not counted")
	}
	s.clear()
	if s.awayOf(2) != 0 {
		t.Error("clear kept reports")
	}

	a := &Agent{sessionID: "SIGHT001"}
	a.sight.note("tab-a", true)
	if r := a.activeRecord(2); r.Viewers != 2 || r.Away != 1 {
		t.Errorf("record: viewers %d away %d, want 2 and 1", r.Viewers, r.Away)
	}
}
