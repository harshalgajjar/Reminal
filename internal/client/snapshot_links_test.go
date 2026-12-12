// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

var snapOSC8 = regexp.MustCompile(`\x1b\]8;[^;\x07\x1b]*;([^\x07\x1b]*)(?:\x07|\x1b\\)`)

// snapLinkLeftOpen says whether s, painted from no link in force, leaves one.
func snapLinkLeftOpen(s string) bool {
	open := false
	for _, m := range snapOSC8.FindAllStringSubmatch(s, -1) {
		open = m[1] != ""
	}
	return open
}

// paintLinksClosed fails t for a paint that leaves a link open at the end of
// any of its lines, or at its end.
func paintLinksClosed(t *testing.T, what, paint string) {
	t.Helper()
	if snapLinkLeftOpen(paint) {
		t.Errorf("%s: the paint leaves the viewer in a link", what)
	}
	for i, ln := range strings.Split(paint, "\r\n") {
		if snapLinkLeftOpen(ln) {
			t.Errorf("%s: line %d of the paint leaves a link open: %q", what, i, ln)
		}
	}
}

// Claude Code 2.1.341 as recorded (two answers with links, its own bytes,
// every link ended), joined, and the join painted into a second copy and
// joined again (a reload): no line of either paint, and neither paint, ends
// inside a link, and the links are still there.
func TestAJoinOfRecordedClaudeCodeEndsItsLinks(t *testing.T) {
	raw, err := os.ReadFile("../vtwasm/testdata/claude-2.1.341-links.raw")
	if err != nil {
		t.Fatal(err)
	}
	s := testScreen(t, 140, 40)
	defer s.Close()
	s.Write(raw)
	join := paintSnapshot(viewOf(s), s.History(), nil, 0, false)
	paintLinksClosed(t, "join", join)
	if n := strings.Count(join, "\x1b]8;id=lb75pw;https://github.com/x/y/pull/12"); n != 2 {
		t.Errorf("the join holds the link %d times, want 2", n)
	}
	r := testScreen(t, 140, 40)
	defer r.Close()
	r.Write([]byte(join))
	paintLinksClosed(t, "reload", paintSnapshot(viewOf(r), r.History(), nil, 0, false))
}

// A join's paint never leaves the viewer inside a hyperlink, whichever of the
// history's lines it drops (the seam with the screen, repaints, repeated
// blocks, the byte budget all drop lines one at a time). Left in one, every
// cell the program writes after is part of the link, and xterm.js underlines
// each (Claude Code 2.1.341 on a tablet: every character dashed-underlined).
// The link written as Claude Code writes it: ended at once, with BEL.
func TestAJoinNeverLeavesTheViewerInALink(t *testing.T) {
	s := testScreen(t, 140, 8)
	defer s.Close()
	s.Write([]byte("\x1b[38;5;231m●\x1b[39m Done.\r\n\r\n  - two \x1b]8;id=lb75pw;https://github.com/x/y/pull/12\x07https://github.com/x/y/pull/12\x1b]8;;\x07\r\n\r\n"))
	for i := 1; i <= 12; i++ {
		s.Write([]byte(fmt.Sprintf("\x1b[38;5;246m✻\x1b[39m Churned for %ds\r\n", i)))
	}
	hist := s.History()
	at := -1
	for i, ln := range hist {
		if strings.Contains(ln, "pull/12") {
			at = i
		}
	}
	if at < 0 {
		t.Fatalf("the link's line did not scroll off: %q", hist)
	}
	for drop := range hist {
		lines := append(append([]string(nil), hist[:drop]...), hist[drop+1:]...)
		paint := paintSnapshot(viewOf(s), lines, nil, 0, false)
		if snapLinkLeftOpen(paint) {
			t.Errorf("with history line %d (%q) dropped, the paint leaves the viewer in a link", drop, stripANSI(hist[drop]))
		}
	}
	if paint := paintSnapshot(viewOf(s), hist, nil, 0, false); !strings.Contains(paint, "\x1b]8;id=lb75pw;https://github.com/x/y/pull/12") {
		t.Errorf("the link itself is gone from the paint")
	}
}
