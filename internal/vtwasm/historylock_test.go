// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import (
	"math"
	"strings"
	"testing"
	"time"
)

// Reading a full scrollback of indented output at 200 columns (a restore
// record, a viewer joining) held the terminal some 2 s, its output waiting:
// every row starts with empty cells, so no row after a part's first
// thousand could start the next part, and each was asked of in turn, two
// formats a row, to the end. The read is one part, all of it: the instance
// grew for good as it did before the reads went in parts.

// historyLockBound is the most a call may wait on a read of the history.
const historyLockBound = 100 * time.Millisecond

func TestReadingIndentedHistoryHoldsTheTerminalOnlyBriefly(t *testing.T) {
	v, err := New(200, 50, 40000)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	indentedHistory(t, v, 60000)
	var h string
	var herr error
	start := time.Now()
	wait := lockWait(v, func() { h, herr = v.History() })
	took := time.Since(start)
	if herr != nil {
		t.Fatal(herr)
	}
	t.Logf("%d rows, %d KB of history in %v; a call waited at most %v", v.ScrollbackRows(), len(h)>>10, took, wait)
	if wait > historyLockBound {
		t.Errorf("a call waited %v on reading the history, want at most %v", wait, historyLockBound)
	}
}

func TestReadingIndentedHistoryDoesNotGrowTheInstance(t *testing.T) {
	v, err := New(200, 50, 40000)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	indentedHistory(t, v, 60000)
	before := v.mod.Memory().Size()
	h, err := v.History()
	if err != nil {
		t.Fatal(err)
	}
	after := v.mod.Memory().Size()
	t.Logf("%d KB of history: memory %.1f MiB before the read, %.1f after", len(h)>>10, float64(before)/(1<<20), float64(after)/(1<<20))
	if after > before+4<<20 {
		t.Errorf("reading the history grew the instance by %.1f MiB, want at most 4", float64(after-before)/(1<<20))
	}
}

// indentedMixed is mixedOutput with every line indented (some by a tab,
// some coloured spaces, some a background alone), so few rows start with
// something written: the parts must start on rows that begin empty, and
// still read as the whole.
func indentedMixed(seed int64, lines int) string {
	var b strings.Builder
	for i, l := range strings.Split(mixedOutput(seed, lines), "\r\n") {
		switch i % 5 {
		case 0:
			b.WriteString("    ")
		case 1:
			b.WriteString("\t")
		case 2:
			b.WriteString("\x1b[44m   \x1b[0m")
		case 3:
			b.WriteString("\x1b[3C")
		}
		b.WriteString(l)
		b.WriteString("\r\n")
	}
	return b.String()
}

func TestIndentedHistoryInPartsIsTheHistoryWhole(t *testing.T) {
	defer func(n int) { rowsAtOnce = n }(rowsAtOnce)
	for seed := int64(1); seed <= 6; seed++ {
		for _, cols := range []int{17, 80, 200} {
			v, err := New(cols, 10, 40000)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := v.Write([]byte(indentedMixed(seed, 150))); err != nil {
				t.Fatal(err)
			}
			n := v.ScrollbackRows()
			ranges := [][2]int{{0, n - 1}, {1, n - 1}, {n / 3, 2 * n / 3}, {n - 1, n - 1}}
			read := func() []string {
				var out []string
				for _, g := range ranges {
					s, err := v.HistoryRows(g[0], g[1])
					if err != nil {
						t.Fatal(err)
					}
					out = append(out, s)
				}
				return out
			}
			rowsAtOnce = math.MaxInt
			whole := read()
			if n < 100 {
				t.Fatalf("fixture: %d rows of history at %d columns", n, cols)
			}
			for _, part := range []int{1, 2, 7, 64} {
				rowsAtOnce = part
				for i, s := range read() {
					if s != whole[i] {
						t.Errorf("seed %d, %d columns, %d rows a part: rows %v differ from the whole: %s", seed, cols, part, ranges[i], firstDiff(s, whole[i]))
					}
				}
			}
			v.Close()
		}
	}
}
