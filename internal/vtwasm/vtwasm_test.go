// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The module kept in the tree is the one scripts/ghostty-vt/build.sh builds
// and records.
func TestModuleIsTheRecordedBuild(t *testing.T) {
	rec, err := os.ReadFile("ghostty-vt.wasm.sha256")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(module)
	if got, want := hex.EncodeToString(sum[:]), strings.Fields(string(rec))[0]; got != want {
		t.Fatalf("embedded module %s, recorded %s: run scripts/ghostty-vt/build.sh", got, want)
	}
}

func newTerm(t *testing.T, cols, rows int) *Terminal {
	t.Helper()
	v, err := New(cols, rows, 20000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	return v
}

// longLines writes n lines wider than a phone, each with a marker at both
// ends.
func longLines(v *Terminal, n int) {
	for i := 1; i <= n; i++ {
		fmt.Fprintf(v, "L%02d alpha bravo charlie delta echo foxtrot golf hotel india juliet kilo lima mike november oscar papa END%02d\r\n", i, i)
	}
}

// lost counts the lines of longLines whose start or end is not in s.
func lost(s string, n int) int {
	k := 0
	for i := 1; i <= n; i++ {
		if !strings.Contains(s, fmt.Sprintf("L%02d alpha", i)) || !strings.Contains(s, fmt.Sprintf("papa END%02d", i)) {
			k++
		}
	}
	return k
}

var sgr = regexp.MustCompile(`\x1b\[[0-9;:]*[A-Za-z]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)`)

// A narrower screen re-wraps what scrolled off, as a terminal's own resize
// does: no line loses a word, and a wider one takes it back.
func TestResizeLosesNothing(t *testing.T) {
	v := newTerm(t, 120, 10)
	longLines(v, 30)
	for _, size := range [][2]int{{50, 10}, {120, 10}, {40, 30}, {180, 8}} {
		if err := v.Resize(size[0], size[1]); err != nil {
			t.Fatal(err)
		}
		if c, r := v.Size(); c != size[0] || r != size[1] {
			t.Fatalf("size %dx%d, want %dx%d", c, r, size[0], size[1])
		}
		text, err := v.Text()
		if err != nil {
			t.Fatal(err)
		}
		if n := lost(text, 30); n != 0 {
			t.Errorf("at %dx%d: %d of 30 lines lost", size[0], size[1], n)
		}
	}
}

// History is what scrolled off, a line each as written (its wrapped rows
// joined), with its styles; Screen is the rest, a row each. Together they
// are all of it, nothing twice.
func TestHistoryAndScreenSplitWhatItHolds(t *testing.T) {
	v := newTerm(t, 50, 10)
	fmt.Fprint(v, "\x1b[31mred\x1b[0m start\r\n")
	longLines(v, 30)
	hist, err := v.History()
	if err != nil {
		t.Fatal(err)
	}
	screen, err := v.Screen()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hist, "\x1b[") || !strings.Contains(sgr.ReplaceAllString(hist, ""), "red start") {
		t.Errorf("history lacks its colour or first line: %q", hist[:min(80, len(hist))])
	}
	plainHist := sgr.ReplaceAllString(hist, "")
	for _, ln := range strings.Split(strings.TrimRight(plainHist, "\r\n"), "\n") {
		ln = strings.TrimRight(ln, "\r")
		if strings.HasPrefix(ln, "L") && !strings.Contains(ln, "END") {
			t.Errorf("a history line is not whole: %q", ln)
		}
	}
	rows := strings.Split(strings.TrimRight(sgr.ReplaceAllString(screen, ""), "\r\n"), "\n")
	if len(rows) > 10 {
		t.Errorf("screen has %d rows, want at most 10", len(rows))
	}
	// Every line's start and end is in one or the other (a line the
	// screen's top cut in two has its start above and its end below).
	all := plainHist + "\n" + strings.Join(rows, "\n")
	for i := 1; i <= 30; i++ {
		if !strings.Contains(all, fmt.Sprintf("L%02d alpha", i)) || !strings.Contains(all, fmt.Sprintf("END%02d", i)) {
			t.Errorf("L%02d in neither history nor screen", i)
		}
	}
	for i := 1; i <= 30; i++ {
		m := fmt.Sprintf("L%02d alpha", i)
		if strings.Contains(plainHist, m) && strings.Contains(sgr.ReplaceAllString(screen, ""), m) {
			t.Errorf("%s in both history and screen", m)
		}
	}
}

// The cursor, the alternate screen, and a reset.
func TestCursorAltScreenAndReset(t *testing.T) {
	v := newTerm(t, 80, 24)
	fmt.Fprint(v, "\x1b[5;10H")
	if x, y := v.Cursor(); x != 9 || y != 4 {
		t.Errorf("cursor %d,%d, want 9,4", x, y)
	}
	if v.AltScreen() {
		t.Error("alternate screen before one was asked for")
	}
	fmt.Fprint(v, "\x1b[?1049h")
	if !v.AltScreen() {
		t.Error("no alternate screen after ?1049h")
	}
	longLines(v, 40)
	v.Reset()
	if v.AltScreen() || v.ScrollbackRows() != 0 {
		t.Errorf("after a reset: alt %v, scrollback %d", v.AltScreen(), v.ScrollbackRows())
	}
}

// Claude Code's title carries its spinner ("✳ Claude Code"); ✳ is E2 9C B3
// in UTF-8, and 9C is a C1 string terminator to a terminal that reads it so.
// It is a title, never text on the screen.
func TestATitleWithByte9CStaysATitle(t *testing.T) {
	v := newTerm(t, 80, 5)
	fmt.Fprint(v, "\x1b]0;✳ Claude Code\x07Done with turn 2.")
	text, err := v.Text()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Done with turn 2.") || strings.Contains(text, "Claude") {
		t.Errorf("screen: %q", strings.TrimSpace(text))
	}
}

// Contents is all of it as written, painted anew at any width: a narrower
// terminal fed it holds every line whole.
func TestContentsPaintAtAnyWidth(t *testing.T) {
	v := newTerm(t, 120, 10)
	longLines(v, 30)
	all, err := v.Contents()
	if err != nil {
		t.Fatal(err)
	}
	phone := newTerm(t, 40, 20)
	fmt.Fprint(phone, strings.ReplaceAll(all, "\n", "\r\n"))
	text, err := phone.Text()
	if err != nil {
		t.Fatal(err)
	}
	if n := lost(text, 30); n != 0 {
		t.Errorf("painted at 40 wide: %d of 30 lines lost", n)
	}
}

// Used after Close, it does nothing and says so: never a panic in the
// process it runs in.
func TestUsedAfterCloseIsHarmless(t *testing.T) {
	v, err := New(80, 24, 100)
	if err != nil {
		t.Fatal(err)
	}
	v.Close()
	if _, err := v.Write([]byte("hi")); err == nil {
		t.Error("a write after Close said nothing")
	}
	if err := v.Resize(10, 10); err == nil {
		t.Error("a resize after Close said nothing")
	}
	if c, r := v.Size(); c != 0 || r != 0 || v.AltScreen() || v.ScrollbackRows() != 0 {
		t.Error("read something after Close")
	}
	if _, err := v.History(); err == nil {
		t.Error("history after Close said nothing")
	}
	v.Close()
}

// Text drawn with the cursor stepped over its gaps (as Claude Code draws)
// comes back with spaces, its words apart and wrapping in any terminal; a
// background run comes back as spaces in it, and the pen is kept around a
// gap.
func TestGapsComeBackAsSpaces(t *testing.T) {
	v := newTerm(t, 40, 3)
	fmt.Fprint(v, "I\x1b[1Cgot\x1b[1Ctired \x1b[1;31mred\x1b[3Cstill\x1b[0m \x1b[44m\x1b[4X\x1b[0m end")
	s, err := v.Screen()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s, "C") && regexp.MustCompile(`\x1b\[\d*C`).MatchString(s) {
		t.Errorf("a cursor step is left: %q", s)
	}
	if plain := sgr.ReplaceAllString(s, ""); !strings.Contains(plain, "I got tired red   still") {
		t.Errorf("words not apart: %q", plain)
	}
	for _, c := range []struct{ in, want string }{
		{"a\x1b[3Cb", "a   b"},
		{"\x1b[31ma\x1b[2Cb", "\x1b[31ma\x1b[0m  \x1b[31mb"},
		{"\x1b[44m\x1b[4X\x1b[4C", "\x1b[44m    "},
		{"x\x1b[Cy", "x y"},
		{"\x1b[0m\x1b[1m\x1b[38;5;2mok\x1b[0m\x1b[1Cz", "\x1b[0m\x1b[1m\x1b[38;5;2mok\x1b[0m z"},
		// The pen is the style in force, written back once: bold then red
		// then green is bold green; a colour set again replaces the last.
		{"\x1b[1m\x1b[31m\x1b[32ma\x1b[1Cb", "\x1b[1m\x1b[31m\x1b[32ma\x1b[0m \x1b[1;32mb"},
		{"\x1b[38;2;1;2;3;4ma\x1b[1Cb", "\x1b[38;2;1;2;3;4ma\x1b[0m \x1b[4;38;2;1;2;3mb"},
		{"\x1b[1;3m\x1b[22ma\x1b[1Cb", "\x1b[1;3m\x1b[22ma\x1b[0m \x1b[3mb"},
	} {
		if got := stepsToSpaces(c.in); got != c.want {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
		}
	}
}

// cpuAs makes the process's CPU time, as calls' limits read it, f's for
// the rest of the test.
func cpuAs(t *testing.T, f func() time.Duration) {
	saved := processCPU
	processCPU = f
	t.Cleanup(func() { processCPU = saved })
}

// busy is a process doing nothing but its call: it spends CPU time as fast
// as the clock runs, as a module that spins does.
func busy(t *testing.T) {
	start := time.Now()
	cpuAs(t, func() time.Duration { return time.Since(start) })
}

// long is output that takes far longer than a millisecond to write.
var long = []byte(strings.Repeat(strings.Repeat("alpha beta ", 17)+"\r\n", 20000))

// A call that spends more than its limit of CPU time closes the instance and
// is an error, never a caller held for good: the terminal is then unusable
// (Err), every call after it returns at once, and nothing panics.
func TestACallPastItsTimeLimitIsAnError(t *testing.T) {
	v, err := New(80, 24, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	busy(t)
	saved := callLimit
	callLimit = time.Millisecond
	defer func() { callLimit = saved }()
	_, werr := v.Write(long)
	if werr == nil || v.Err() == nil {
		t.Fatalf("a write past its limit: %v, Err %v; want errors", werr, v.Err())
	}
	callLimit = saved
	if _, err := v.Write([]byte("more")); err == nil {
		t.Error("a write to a terminal that failed was taken")
	}
	if h, err := v.History(); h != "" || err == nil {
		t.Errorf("history of a terminal that failed: %q, %v", h, err)
	}
}

// A resize rewraps every row of the scrollback in one call, which cannot be
// cut into pieces as a write can: it is bounded as a format is (formatLimit),
// not as one call of a few rows (callLimit). With a full scrollback of long
// lines a resize took about 0.2 s here, 0.6 s under -race, and on a loaded
// runner it passed callLimit (2 s): the instance was closed and the session's
// terminal stopped for good. Still bounded: past formatLimit it fails.
//
// Both halves need a resize that outlasts the time a limit takes to stop a
// call. A limit stops a call from other goroutines (its timer, then wazero's
// watch on the call's context) while the call runs in the module's code, and
// with one P (GOMAXPROCS=1) those wait for the scheduler to preempt the call,
// which it does only once the call has run about 10 ms. A scrollback of 1000
// lines re-wrapped in about 10 ms, so at -cpu 1 a resize under a 1 ms limit
// often finished before the limit could reach it: the bound held, the test
// failed (about 2 runs in 5). A full scrollback of 20000 long lines takes
// about 0.15 s, 0.5 s under -race: many times that, and load only makes it
// longer on the clock the limit is counted on here.
func TestAResizeIsBoundedAsAFormatIsNotAsOneCall(t *testing.T) {
	v, err := New(200, 50, 20000)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if _, err := v.Write(long); err != nil {
		t.Fatal(err)
	}
	savedCall, savedFormat := callLimit, formatLimit
	defer func() { callLimit, formatLimit = savedCall, savedFormat }()
	callLimit = time.Nanosecond // no call of a few rows could finish under it
	if err := v.Resize(180, 50); err != nil || v.Err() != nil {
		t.Fatalf("a resize under its own limit failed on the limit of one call: %v (Err %v)", err, v.Err())
	}
	callLimit = savedCall
	if _, err := v.Write([]byte("after\r\n")); err != nil {
		t.Fatalf("the terminal after the resize: %v", err)
	}
	// The limit it is under still holds.
	busy(t)
	formatLimit = time.Millisecond
	if err := v.Resize(160, 50); !errors.Is(err, context.DeadlineExceeded) && !errors.Is(v.Err(), context.DeadlineExceeded) {
		t.Fatalf("a resize past formatLimit: %v (Err %v); want the deadline", err, v.Err())
	}
}

// A busy machine slows a call; it never closes the instance. A call's limit
// is CPU time its process spent, and a process kept waiting for a CPU spends
// little while the clock runs on: counted on the clock, a re-wrap of a full
// scrollback for a narrow viewer, about a second's work, passed its 10 s at
// a tenth of a CPU, and the session's copy of its screen was gone for good
// (two sessions on one loaded machine, 2026-12-05). Here a process given no
// CPU at all: a write and a resize far longer than their limits on the clock
// both finish, and the terminal goes on.
func TestABusyMachineSlowsACallButNeverClosesTheTerminal(t *testing.T) {
	v, err := New(200, 50, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	cpuAs(t, func() time.Duration { return 0 }) // starved: no CPU spent, whatever the clock says
	savedCall, savedFormat := callLimit, formatLimit
	defer func() { callLimit, formatLimit = savedCall, savedFormat }()
	callLimit, formatLimit = time.Millisecond, time.Millisecond
	t0 := time.Now()
	if _, err := v.Write(long); err != nil || v.Err() != nil {
		t.Fatalf("a write on a busy machine: %v (Err %v)", err, v.Err())
	}
	if d := time.Since(t0); d < 10*time.Millisecond {
		t.Fatalf("set-up: the write took %v, not far past its limit on the clock", d)
	}
	if err := v.Resize(60, 50); err != nil || v.Err() != nil {
		t.Fatalf("a re-wrap for a narrow viewer on a busy machine: %v (Err %v)", err, v.Err())
	}
	if _, err := v.Write([]byte("after\r\n")); err != nil {
		t.Fatalf("the terminal after: %v", err)
	}
}

// The limit counts the whole process's CPU time, so the rest of the process
// working while a call runs counts toward the call. That never stops a call
// sooner than the clock's limit did: the limit is first looked at once it
// has passed on the clock. Here a process whose other work spends an hour of
// CPU time at once: the call is stopped, but not before its limit's time on
// the clock.
func TestTheRestOfTheProcessNeverStopsACallBeforeItsLimitOnTheClock(t *testing.T) {
	var reads atomic.Int32
	cpuAs(t, func() time.Duration {
		if reads.Add(1) == 1 {
			return 0 // when the call starts
		}
		return time.Hour
	})
	const limit = 50 * time.Millisecond
	t0 := time.Now()
	stopped := make(chan time.Duration, 1)
	stop := cpuLimit(limit, func() { stopped <- time.Since(t0) })
	defer stop()
	select {
	case d := <-stopped:
		if d < limit {
			t.Fatalf("stopped after %v, before its limit (%v) on the clock", d, limit)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a call past its limit of CPU time was never stopped")
	}
}

// Thousands of style changes before a gap write back one sequence, not all
// of them: kept as every sequence since a reset, synthetic output made each
// step over empty cells write them all again (quadratic).
func TestManyStyleChangesWriteBackOnePen(t *testing.T) {
	var in strings.Builder
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&in, "\x1b[3%dm", i%8)
	}
	in.WriteString("a\x1b[1Cb")
	out := stepsToSpaces(in.String())
	if tail := out[strings.LastIndex(out, "\x1b[0m"):]; len(tail) > 32 {
		t.Errorf("the pen after the gap is %d bytes: %q…", len(tail), tail[:32])
	}
}

// The time limit bounds each call, so a long history goes into a terminal
// as many writes, not one (the agent's restoreHistory writes it in pieces of
// 256 KiB): under a limit the pieces each stay within, the same bytes in one
// write run past it, on the deadline itself, and fail the terminal. The
// limit is taken from the pieces' own time on this machine (the CPU time the
// limit itself counts, so load cannot widen it), half their total
// (one write takes about as long as all of them), so the test holds on a
// slow machine as on a fast one; skipped when the pieces' times are too
// uneven for a limit between them. A piece can still be stalled past the
// limit by load that starts after the limit was set, so the pieces get three
// tries, each into a fresh terminal: a pass of theirs cannot be false, since
// with no limit on each call the one write would not have failed.
func TestAWriteInPiecesStaysWithinTheLimitOneWriteDoesNot(t *testing.T) {
	const piece = 256 << 10
	const pieces = 64
	var b strings.Builder
	for i := 0; b.Len() < piece*pieces; i++ {
		fmt.Fprintf(&b, "line %06d %s\r\n", i, strings.Repeat("x", 80))
	}
	data := []byte(b.String())
	cut := func() [][]byte {
		var out [][]byte
		for i := 0; i < len(data); i += piece {
			out = append(out, data[i:min(i+piece, len(data))])
		}
		return out
	}
	// write is the chunks into a fresh terminal: the time they took in all,
	// the longest of them, and the first error. Their time is the process's
	// CPU time (processCPU), as the limit counts it, never the clock's: on a
	// loaded machine a piece waits for a CPU most of the time, so the clock
	// made the pieces' total, and the limit set from it, several times what
	// the one write then spent, and it finished within it (a release run:
	// "one write of 16777308 bytes under 351ms: <nil>; want the deadline").
	write := func(chunks [][]byte) (total, longest time.Duration, err error) {
		v, err := New(120, 40, 1000)
		if err != nil {
			t.Fatal(err)
		}
		defer v.Close()
		for _, c := range chunks {
			start := processCPU()
			_, err = v.Write(c)
			d := processCPU() - start
			total += d
			longest = max(longest, d)
			if err != nil {
				return total, longest, err
			}
		}
		return total, longest, v.Err()
	}
	saved := callLimit
	defer func() { callLimit = saved }()
	total, longest, err := write(cut())
	if err != nil {
		t.Fatalf("the pieces under the usual limit: %v", err)
	}
	callLimit = total / 2
	t.Logf("%d pieces of %d bytes: %v in all, the longest %v; limit %v", pieces, piece, total, longest, callLimit)
	if callLimit < 4*longest {
		t.Skipf("the pieces' times are too uneven for a limit between them: total %v, longest %v", total, longest)
	}
	if _, _, err := write([][]byte{data}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("one write of %d bytes under %v: %v; want the deadline", len(data), callLimit, err)
	}
	for try := 1; ; try++ {
		_, longest, err := write(cut())
		if err == nil {
			return
		}
		t.Logf("try %d: the pieces under %v: %v (the longest %v)", try, callLimit, err, longest)
		if try == 3 {
			t.Errorf("the same bytes in %d pieces under %v failed %d times: %v", pieces, callLimit, try, err)
			return
		}
	}
}

// What is read of the terminal (its size, cursor, scrollback, the alternate
// screen) is read from the instance once while it has not changed, and every
// change shows in the next read: a write, a resize, a reset.
func TestEveryChangeShowsInTheNextRead(t *testing.T) {
	v := newTerm(t, 80, 24)
	fmt.Fprint(v, "\x1b[3;4H")
	if x, y := v.Cursor(); x != 3 || y != 2 {
		t.Errorf("cursor %d,%d, want 3,2", x, y)
	}
	fmt.Fprint(v, "abc")
	if x, _ := v.Cursor(); x != 6 {
		t.Errorf("cursor after a write at column %d, want 6", x)
	}
	if err := v.Resize(60, 20); err != nil {
		t.Fatal(err)
	}
	if c, r := v.Size(); c != 60 || r != 20 {
		t.Errorf("size after a resize %dx%d, want 60x20", c, r)
	}
	longLines(v, 100)
	n := v.ScrollbackRows()
	if n == 0 {
		t.Fatal("no scrollback after 100 lines")
	}
	if again := v.ScrollbackRows(); again != n {
		t.Errorf("scrollback read twice: %d, then %d", n, again)
	}
	fmt.Fprint(v, "\x1b[?1049h")
	if !v.AltScreen() {
		t.Error("no alternate screen after ?1049h")
	}
	v.Reset()
	if v.AltScreen() || v.ScrollbackRows() != 0 {
		t.Errorf("after a reset: alt %v, scrollback %d", v.AltScreen(), v.ScrollbackRows())
	}
}

// Writes of every size go in whole, the memory kept for them grown as they
// do, and one past what is kept goes in from memory of its own.
func TestWritesOfEverySizeGoInWhole(t *testing.T) {
	v := newTerm(t, 200, 10)
	line := func(i, w int) string { return fmt.Sprintf("W%04d %s E%04d\r\n", i, strings.Repeat("x", w), i) }
	sizes := []int{10, 5000, 100, inKeep + 1000, 50, 30000, 20}
	for i, w := range sizes {
		var b strings.Builder
		for b.Len() < w {
			b.WriteString(line(i, 100))
		}
		if _, err := v.Write([]byte(b.String())); err != nil {
			t.Fatalf("write %d of %d bytes: %v", i, b.Len(), err)
		}
	}
	text, err := v.Text()
	if err != nil {
		t.Fatal(err)
	}
	for i := range sizes {
		if !strings.Contains(text, fmt.Sprintf("W%04d", i)) || !strings.Contains(text, fmt.Sprintf("E%04d", i)) {
			t.Errorf("write %d is not in what it holds", i)
		}
	}
}
