// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import (
	"fmt"
	"strings"
	"testing"
)

// colouredHistory fills v's scrollback to its budget with coloured rows as
// wide as it is, six colours a row.
func colouredHistory(t *testing.T, v *Terminal, lines int) {
	t.Helper()
	cols, _ := v.Size()
	var b strings.Builder
	for i := 0; i < lines; i++ {
		s := fmt.Sprintf("%08d", i)
		seg := (cols - 1 - len(s)) / 6
		b.WriteString(s)
		for k := 0; k < 6; k++ {
			fmt.Fprintf(&b, "\x1b[3%d;4%dm%s", (i+k)%7+1, k%7, strings.Repeat("y", seg))
		}
		b.WriteString("\x1b[0m\r\n")
		if b.Len() > 1<<20 {
			if _, err := v.Write([]byte(b.String())); err != nil {
				t.Fatal(err)
			}
			b.Reset()
		}
	}
	if _, err := v.Write([]byte(b.String())); err != nil {
		t.Fatal(err)
	}
}

// Reading the whole history costs the instance no more memory than a part
// of it: a wasm instance never gives memory back, so what one read took is
// the session's for good. Formatted whole, a full coloured scrollback at 200
// columns (6 MB of text) took the instance from 35 MiB to 65.
func TestReadingTheHistoryDoesNotGrowTheInstance(t *testing.T) {
	v, err := New(200, 50, 40000)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	colouredHistory(t, v, 60000)
	before := v.mod.Memory().Size()
	h, err := v.History()
	if err != nil {
		t.Fatal(err)
	}
	after := v.mod.Memory().Size()
	t.Logf("%d rows, %d KB of history: memory %.1f MiB before the read, %.1f after", v.ScrollbackRows(), len(h)>>10, float64(before)/(1<<20), float64(after)/(1<<20))
	if len(h) < 4<<20 {
		t.Fatalf("fixture: %d bytes of history", len(h))
	}
	if after > before+4<<20 {
		t.Errorf("reading the history grew the instance by %.1f MiB, want at most 4", float64(after-before)/(1<<20))
	}
}
