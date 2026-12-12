// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

// osc8 is a hyperlink sequence: its URI ("" ends the link in force).
var osc8 = regexp.MustCompile(`\x1b\]8;[^;\x07\x1b]*;([^\x07\x1b]*)(?:\x07|\x1b\\)`)

// linkLeftOpen says whether s, painted from no link in force, leaves one.
func linkLeftOpen(s string) bool {
	open := false
	for _, m := range osc8.FindAllStringSubmatch(s, -1) {
		open = m[1] != ""
	}
	return open
}

// Claude Code 2.1.341's own bytes (two answers with links, captured from it
// running under script(1) against a stand-in model): it ends every link it
// opens. The screen made of them must too, on every line, since its lines
// are painted, trimmed and dropped one at a time: a line that leaves a link
// open made every later cell in the viewer a link, all of it underlined.
func TestScreenLinesEndTheirLinks(t *testing.T) {
	raw, err := os.ReadFile("testdata/claude-2.1.341-links.raw")
	if err != nil {
		t.Fatal(err)
	}
	if linkLeftOpen(string(raw)) {
		t.Fatal("the fixture itself leaves a link open")
	}
	v := newTerm(t, 140, 40)
	if _, err := v.Write(raw); err != nil {
		t.Fatal(err)
	}
	s, err := v.Screen()
	if err != nil {
		t.Fatal(err)
	}
	links := 0
	for i, ln := range strings.Split(s, "\n") {
		if linkLeftOpen(ln) {
			t.Errorf("screen row %d leaves a link open: %q", i, ln)
		}
		if strings.Contains(ln, "\x1b]8;id=") {
			links++
		}
	}
	if links != 4 {
		t.Errorf("rows holding a link: %d, want 4 (two answers, two links each)\n%q", links, s)
	}
}

// What scrolled off ends its links too, line by line: its lines are kept,
// trimmed and dropped one at a time (the seam with the screen, repaints, the
// snapshot's budget), so the line after a link's cannot be what ends it.
func TestHistoryLinesEndTheirLinks(t *testing.T) {
	v := newTerm(t, 140, 10)
	fmt.Fprint(v, "before\r\n  - two \x1b]8;id=lb75pw;https://github.com/x/y/pull/12\x07https://github.com/x/y/pull/12\x1b]8;;\x07\r\n")
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(v, "\x1b[38;5;246m✻\x1b[39m row %d\r\n", i)
	}
	h, err := v.History()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h, "pull/12") {
		t.Fatalf("the link's line did not scroll off: %q", h)
	}
	for i, ln := range strings.Split(h, "\n") {
		if linkLeftOpen(ln) {
			t.Errorf("history line %d leaves a link open: %q", i, ln)
		}
	}
	// The last line of history holding the link (no row after it scrolled off).
	w := newTerm(t, 140, 2)
	fmt.Fprint(w, "first\r\n\x1b]8;;https://example.com/a\x07https://example.com/a\x1b]8;;\x07\r\nnext\r\nlast")
	if h, _ = w.History(); !strings.Contains(h, "example.com/a") || linkLeftOpen(h) {
		t.Errorf("history ending in a link leaves it open: %q", h)
	}
}

// An address wrapped onto the next row is still the link there: the row
// that ends it opens it again before its text.
func TestWrappedLinkOpensAgainOnTheNextRow(t *testing.T) {
	v := newTerm(t, 20, 5)
	fmt.Fprint(v, "go \x1b]8;;https://example.com/a/very/long/path\x07https://example.com/a/very/long/path\x1b]8;;\x07 ok")
	s, err := v.Screen()
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(s, "\n")
	for i, ln := range rows {
		if linkLeftOpen(ln) {
			t.Errorf("row %d leaves a link open: %q", i, ln)
		}
	}
	if len(rows) < 2 || !strings.HasPrefix(osc8.FindString(rows[1]), "\x1b]8;;https://example.com/a/very/long/path") ||
		strings.Index(rows[1], "\x1b]8;;https") > strings.Index(rows[1], "/long") {
		t.Errorf("the wrapped half is not the link: %q", rows)
	}
	if !strings.Contains(rows[1], "/long/path\x1b]8;;\x1b\\") {
		t.Errorf("the link does not end after its text: %q", rows[1])
	}
}
