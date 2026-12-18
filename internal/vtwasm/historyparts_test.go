// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import (
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
)

// mixedOutput is output of every kind a part's seam could cut through: long
// lines wrapped over many rows, colours and links that run on from one line
// to the next, wide characters at the right edge, blank lines, gaps of empty
// cells and runs of background alone.
func mixedOutput(seed int64, lines int) string {
	r := rand.New(rand.NewSource(seed))
	words := []string{"alpha", "beta", "gamma", "日本語", "表", "é", "x", "—", "🙂"}
	var b strings.Builder
	for i := 0; i < lines; i++ {
		switch r.Intn(13) {
		case 0:
			b.WriteString("\r\n") // a blank line
			continue
		case 1:
			fmt.Fprintf(&b, "\x1b[3%dm", r.Intn(8)) // a colour left on across lines
		case 2:
			fmt.Fprintf(&b, "\x1b]8;;https://example.com/%d\x1b\\", i) // a link left open across lines
		case 3:
			b.WriteString("\x1b]8;;\x1b\\\x1b[0m")
		case 4:
			fmt.Fprintf(&b, "\x1b[4%dm\x1b[%dX\x1b[0m", r.Intn(8), 1+r.Intn(9)) // background alone
		case 5:
			fmt.Fprintf(&b, "\x1b[%dC", 1+r.Intn(20)) // a gap
		case 6:
			b.WriteString(strings.Repeat(" ", 1+r.Intn(12))) // indented
		}
		n := 1 + r.Intn(40)
		if r.Intn(10) == 0 {
			n = 60 + r.Intn(140) // wrapped over many rows
		}
		for k := 0; k < n; k++ {
			if k > 0 {
				b.WriteByte(' ')
			}
			if r.Intn(6) == 0 {
				fmt.Fprintf(&b, "\x1b[1;3%dm%s\x1b[22;39m", r.Intn(8), words[r.Intn(len(words))])
			} else {
				b.WriteString(words[r.Intn(len(words))])
			}
		}
		b.WriteString("\r\n")
	}
	return b.String()
}

// The history read in parts is the history read whole, byte for byte, and
// so is every range of its rows, wherever a part's seam falls.
func TestHistoryInPartsIsTheHistoryWhole(t *testing.T) {
	defer func(n int) { rowsAtOnce = n }(rowsAtOnce)
	for seed := int64(1); seed <= 8; seed++ {
		for _, cols := range []int{17, 80, 200} {
			v, err := New(cols, 10, 40000)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := v.Write([]byte(mixedOutput(seed, 150))); err != nil {
				t.Fatal(err)
			}
			n := v.ScrollbackRows()
			total := int(func() uint32 { v.mu.Lock(); defer v.mu.Unlock(); return v.get32(dataTotalRows) }())
			r := rand.New(rand.NewSource(seed))
			ranges := [][2]int{{0, n - 1}, {0, 0}, {n - 1, n - 1}}
			for i := 0; i < 8; i++ {
				y0 := r.Intn(n)
				ranges = append(ranges, [2]int{y0, y0 + r.Intn(n-y0)})
			}
			read := func() (string, []string, []string) {
				h, err := v.History()
				if err != nil {
					t.Fatal(err)
				}
				var hr, all []string
				for _, g := range ranges {
					s, err := v.HistoryRows(g[0], g[1])
					if err != nil {
						t.Fatal(err)
					}
					hr = append(hr, s)
					s, err = v.Rows(g[0], min(g[1]+5, total-1))
					if err != nil {
						t.Fatal(err)
					}
					all = append(all, s)
				}
				return h, hr, all
			}
			rowsAtOnce = math.MaxInt
			whole, wholeRanges, wholeAll := read()
			if n < 100 || !strings.Contains(whole, "\x1b]8;") {
				t.Fatalf("fixture: %d rows of history at %d columns", n, cols)
			}
			for _, part := range []int{1, 3, 64} {
				rowsAtOnce = part
				h, hr, all := read()
				if h != whole {
					t.Errorf("seed %d, %d columns, %d rows a part: the history differs from the whole: %s", seed, cols, part, firstDiff(h, whole))
				}
				for i := range ranges {
					if hr[i] != wholeRanges[i] || all[i] != wholeAll[i] {
						t.Errorf("seed %d, %d columns, %d rows a part: rows %v differ from the whole", seed, cols, part, ranges[i])
					}
				}
			}
			v.Close()
		}
	}
}

// firstDiff shows where a and b first differ.
func firstDiff(a, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	at := max(0, i-60)
	return fmt.Sprintf("at byte %d:\n  %q\nwhole\n  %q", i, a[at:min(len(a), i+60)], b[at:min(len(b), i+60)])
}
