// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// state is everything a terminal shows of itself: its scrollback and screen
// (styled, and unwrapped), its cursor, size and screen in use.
func state(t *testing.T, v *Terminal) string {
	t.Helper()
	h, err := v.History()
	if err != nil {
		t.Fatal(err)
	}
	s, err := v.Screen()
	if err != nil {
		t.Fatal(err)
	}
	c, err := v.Contents()
	if err != nil {
		t.Fatal(err)
	}
	x, y := v.Cursor()
	cols, rows := v.Size()
	return fmt.Sprintf("size %dx%d cursor %d,%d alt %v scrollback %d\nhistory %q\nscreen %q\ncontents %q",
		cols, rows, x, y, v.AltScreen(), v.ScrollbackRows(), h, s, c)
}

// A terminal made again holds what it held, and goes on as it would have:
// the same output after it lands the same as in a terminal never made
// again, whatever modes, margins, pen, link, tab stops or charset the
// program left set.
func TestARenewedTerminalIsTheSameTerminal(t *testing.T) {
	// refused: written again into a new instance, what it holds comes out
	// otherwise (the formatter sets modes before the text it writes, and the
	// text written with autowrap off or in insert mode lands elsewhere), so
	// Renew leaves it, as it leaves anything it does not make again the same.
	setups := []struct {
		name, before, after string
		refused             bool
	}{
		{"plain lines", "", "more\r\n", false},
		{"a pen left on", "\x1b[1;31;44m", "still red\r\nand on\r\n", false},
		{"a link left open", "\x1b]8;;https://example.com/x\x1b\\", "linked\r\n\x1b]8;;\x1b\\", false},
		{"a scrolling region", "\x1b[3;8r\x1b[8;1H", "in the region\r\n1\r\n2\r\n3\r\n4\r\n5\r\n6\r\n", false},
		{"origin mode", "\x1b[3;8r\x1b[?6h", "\x1b[1;1Htop of the region\x1b[20;1Hbottom", false},
		{"autowrap off", "\x1b[?7l", strings.Repeat("w", 150) + "\r\n", true},
		{"insert mode", "\x1b[4h\x1b[5;1Habc\x1b[5;1H", "XY", true},
		{"tab stops", "\x1b[3g\x1b[1;5H\x1bH\x1b[1;30H\x1bH\x1b[12;1H", "\ta\tb\tc\r\n", false},
		{"line drawing", "\x1b(0", "lqqk\r\nx  x\r\nmqqj\r\n\x1b(B", false},
		{"a cursor moved", "\x1b[7;33H", "here", false},
		{"the cursor in the last column", "\x1b[9;80H", "Z\r\nnext", false},
		{"a long line wrapped", strings.Repeat("long ", 70), " end\r\n", false},
		{"wide characters", "日本語の文字 🙂 表", "\r\n日本", false},
		{"keypad and cursor keys", "\x1b[?1h\x1b=\x1b[?25l", "shown\r\n", false},
	}
	for _, s := range setups {
		t.Run(s.name, func(t *testing.T) {
			ctl, err := New(80, 24, 40000)
			if err != nil {
				t.Fatal(err)
			}
			defer ctl.Close()
			v, err := New(80, 24, 40000)
			if err != nil {
				t.Fatal(err)
			}
			defer v.Close()
			out := mixedOutput(3, 300) + "\x1b[0m\x1b]8;;\x1b\\" + s.before
			for _, w := range []*Terminal{ctl, v} {
				if _, err := w.Write([]byte(out)); err != nil {
					t.Fatal(err)
				}
			}
			if err := v.Renew(); s.refused {
				if !errors.Is(err, ErrNotRenewed) {
					t.Fatalf("Renew gave %v, want ErrNotRenewed", err)
				}
			} else if err != nil {
				t.Fatalf("not made again: %v", err)
			}
			if got, want := state(t, v), state(t, ctl); got != want {
				t.Fatalf("made again, it holds something else:\n%s", firstDiff(got, want))
			}
			for _, w := range []*Terminal{ctl, v} {
				if _, err := w.Write([]byte(s.after)); err != nil {
					t.Fatal(err)
				}
			}
			if got, want := state(t, v), state(t, ctl); got != want {
				t.Fatalf("the same output after it lands otherwise:\n%s", firstDiff(got, want))
			}
			// And it goes on through a resize, which re-wraps the history.
			for _, w := range []*Terminal{ctl, v} {
				if err := w.Resize(50, 30); err != nil {
					t.Fatal(err)
				}
			}
			if got, want := state(t, v), state(t, ctl); got != want {
				t.Fatalf("after a resize it holds something else:\n%s", firstDiff(got, want))
			}
		})
	}
}

// What it cannot be sure to make again the same it leaves, as it is, without
// formatting it: a program on the alternate screen, the next character to
// wrap, a sequence cut off, autowrap off, insert mode.
func TestRenewLeavesWhatItCannotMakeAgain(t *testing.T) {
	for _, s := range []string{
		"\x1b[?1049hfull screen",
		strings.Repeat("x", 80), // the next character wraps
		"text\x1b[3",            // a sequence cut off
		"\x1b[?7ltext",          // autowrap off
		"\x1b[4htext",           // insert mode
	} {
		v, err := New(80, 24, 1000)
		if err != nil {
			t.Fatal(err)
		}
		v.Write([]byte(s))
		before, mem := state(t, v), v.MemorySize()
		if err := v.Renew(); !errors.Is(err, ErrNotRenewed) {
			t.Errorf("%q: Renew gave %v, want ErrNotRenewed", s, err)
		}
		if v.MemorySize() != mem {
			t.Errorf("%q: left, its memory grew for it", s)
		}
		if state(t, v) != before {
			t.Errorf("%q: left, yet changed", s)
		}
		v.Close()
	}
}

// Made again after a long coloured output and a read of it, its memory is
// what the history takes, no longer what it grew to.
func TestRenewGivesTheMemoryBack(t *testing.T) {
	defer func(n int) { rowsAtOnce = n }(rowsAtOnce)
	v, err := New(200, 50, 40000)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	colouredHistory(t, v, 60000)
	rowsAtOnce = 1 << 30 // read whole, as before it was read in parts
	if _, err := v.History(); err != nil {
		t.Fatal(err)
	}
	rowsAtOnce = 1000
	grown := v.MemorySize()
	before := state(t, v)
	start := time.Now()
	if err := v.Renew(); err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	after := v.MemorySize()
	t.Logf("memory %.1f MiB, made again %.1f MiB in %v, %d rows", float64(grown)/(1<<20), float64(after)/(1<<20), took, v.ScrollbackRows())
	if after > grown-16<<20 {
		t.Errorf("made again it holds %.1f MiB, grown it held %.1f", float64(after)/(1<<20), float64(grown)/(1<<20))
	}
	if state(t, v) != before {
		t.Error("made again, it holds something else")
	}
}

// indentedHistory writes lines of coloured text at cols columns, each
// indented, as a program's indented output (a diff, a log, code) is: no row
// of it has text in its first cell.
func indentedHistory(t *testing.T, v *Terminal, lines int) {
	t.Helper()
	cols, _ := v.Size()
	var b strings.Builder
	for i := 0; i < lines; i++ {
		indent := 2 + i%12
		s := fmt.Sprintf("%08d", i)
		seg := (cols - 1 - indent - len(s)) / 6
		b.WriteString(strings.Repeat(" ", indent) + s)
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

// lockWait is the longest a call into v waited, called again and again while
// work runs: how long output or input to the session would have stalled.
func lockWait(v *Terminal, work func()) time.Duration {
	done := make(chan struct{})
	waited := make(chan time.Duration)
	go func() {
		var most time.Duration
		for {
			select {
			case <-done:
				waited <- most
				return
			default:
			}
			start := time.Now()
			v.Cursor()
			most = max(most, time.Since(start))
			time.Sleep(time.Millisecond)
		}
	}()
	work()
	close(done)
	return <-waited
}

// renewLockBound is the longest the session's output may wait on a renew:
// the copy of its memory, some 5 ms, with room for a loaded machine and the
// race detector. Held for all of the renew it waited seconds.
const renewLockBound = 100 * time.Millisecond

// Made again, a full scrollback of indented output at 200 columns, the
// terminal is never held from its output for long: what it holds is made
// again apart from it, and taken only once nothing was written meanwhile.
func TestRenewHoldsTheTerminalOnlyBriefly(t *testing.T) {
	v, err := New(200, 50, 40000)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	indentedHistory(t, v, 60000)
	if _, err := v.History(); err != nil { // grown, as a read of it grows it
		t.Fatal(err)
	}
	before, grown := state(t, v), v.MemorySize()
	var rerr error
	start := time.Now()
	wait := lockWait(v, func() { rerr = v.Renew() })
	took := time.Since(start)
	if rerr != nil {
		t.Fatalf("not made again: %v", rerr)
	}
	t.Logf("%d rows: memory %.1f MiB, made again %.1f MiB in %v, a call waited at most %v",
		v.ScrollbackRows(), float64(grown)/(1<<20), float64(v.MemorySize())/(1<<20), took, wait)
	if wait > renewLockBound {
		t.Errorf("a call waited %v on the renew, want at most %v", wait, renewLockBound)
	}
	if state(t, v) != before {
		t.Error("made again, it holds something else")
	}
}

// What changes the terminal while it is made again (output, a resize, a
// mark) keeps the terminal it changed: the one made of it before is let go,
// and nothing written meanwhile is lost. Closed meanwhile, it stays closed.
func TestRenewGivesUpOnATerminalChangedMeanwhile(t *testing.T) {
	defer func(f func()) { renewMeanwhile = f }(renewMeanwhile)
	for _, c := range []struct {
		name   string
		change func(*Terminal) error
	}{
		{"output", func(v *Terminal) error { _, err := v.Write([]byte("written meanwhile\r\n")); return err }},
		{"a resize", func(v *Terminal) error { return v.Resize(70, 20) }},
		{"a mark", func(v *Terminal) error { return v.Mark() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctl, err := New(80, 24, 40000)
			if err != nil {
				t.Fatal(err)
			}
			defer ctl.Close()
			v, err := New(80, 24, 40000)
			if err != nil {
				t.Fatal(err)
			}
			defer v.Close()
			out := mixedOutput(5, 300) + "\x1b[0m\x1b]8;;\x1b\\"
			for _, w := range []*Terminal{ctl, v} {
				if _, err := w.Write([]byte(out)); err != nil {
					t.Fatal(err)
				}
			}
			mod := v.mod
			renewMeanwhile = func() {
				if err := c.change(v); err != nil {
					t.Error(err)
				}
			}
			if err := v.Renew(); !errors.Is(err, ErrChanged) || !errors.Is(err, ErrNotRenewed) {
				t.Fatalf("Renew gave %v, want ErrChanged", err)
			}
			if err := c.change(ctl); err != nil {
				t.Fatal(err)
			}
			if got, want := state(t, v), state(t, ctl); got != want {
				t.Fatalf("changed while made again, it holds something else:\n%s", firstDiff(got, want))
			}
			if v.mod != mod {
				t.Error("given up, yet its instance was swapped")
			}
		})
	}
	t.Run("closed", func(t *testing.T) {
		v, err := New(80, 24, 1000)
		if err != nil {
			t.Fatal(err)
		}
		v.Write([]byte(mixedOutput(6, 100)))
		renewMeanwhile = v.Close
		if err := v.Renew(); !errors.Is(err, errClosed) {
			t.Fatalf("closed meanwhile, Renew gave %v", err)
		}
		if v.Err() != errClosed {
			t.Errorf("closed meanwhile, it is %v after the renew", v.Err())
		}
	})
}

// Read in parts, the check that a terminal made again holds the same sees
// a line wrapped where it was not, and a row's indent, at any row, wherever
// the parts' seams fall.
func TestSameAsSeesEveryRowsWrapAndIndent(t *testing.T) {
	defer func(n int) { rowsAtOnce = n }(rowsAtOnce)
	long := strings.Repeat("w", 30)
	lines := func(k int, change func(string) string) string {
		var b strings.Builder
		for i := 0; i < 12; i++ {
			line := fmt.Sprintf("line %d %s", i, long) // wraps at 20 columns
			if i == k {
				line = change(line)
			}
			b.WriteString(line + "\r\n")
		}
		return b.String()
	}
	same := func(a, b string) bool {
		t.Helper()
		v, err := New(20, 5, 1000)
		if err != nil {
			t.Fatal(err)
		}
		defer v.Close()
		o, err := New(20, 5, 1000)
		if err != nil {
			t.Fatal(err)
		}
		defer o.Close()
		v.Write([]byte(a))
		o.Write([]byte(b))
		v.mu.Lock()
		defer v.mu.Unlock()
		o.mu.Lock()
		defer o.mu.Unlock()
		ok, err := v.sameAs(o)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	unchanged := func(s string) string { return s }
	// Broken where it wrapped: the same cells in the same rows, one line two.
	broken := func(s string) string { return s[:20] + "\r\n" + s[20:] }
	// Indented more: a part starting on the row leaves its leading empty
	// cells off, the same text after them.
	indent2 := func(string) string { return "  x" }
	indent4 := func(string) string { return "    x" }
	for _, part := range []int{1, 2, 3, 1000} {
		rowsAtOnce = part
		for k := 0; k < 12; k++ {
			if !same(lines(k, unchanged), lines(k, unchanged)) {
				t.Fatalf("%d rows a part: the same output read otherwise", part)
			}
			if same(lines(k, unchanged), lines(k, broken)) {
				t.Errorf("%d rows a part: line %d broken where it wrapped, read the same", part, k)
			}
			if same(lines(k, indent2), lines(k, indent4)) {
				t.Errorf("%d rows a part: line %d indented, read the same", part, k)
			}
		}
	}
}
