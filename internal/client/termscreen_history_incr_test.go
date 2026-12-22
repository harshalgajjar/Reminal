// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

// A session whose output scrolls formatted its whole history again at every
// restore save (every 15 s), up to its bound. Only the rows from where a
// line last started are formatted now, the lines before kept; what History
// gives must be what a format of all of it gives, byte for byte, whatever
// the output did in between.

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"reminal/internal/crypto"
)

// incrWords are words of every width a seam could cut through.
var incrWords = []string{"alpha", "beta", "gamma", "日本語", "表", "é", "x", "—", "🙂", "👩‍💻", "a\tb", "\t"}

// incrOutput is one step's output (what 15 s of a session may print): lines
// short and long (wrapped over many rows), colours and links left on across
// lines, wide characters and emoji, tabs, gaps and background runs, a line
// rewritten with CR, an erased line, an edit above the cursor, and a line
// left unfinished for the next step to go on with.
func incrOutput(r *rand.Rand) string {
	var b strings.Builder
	for i, n := 0, 1+r.Intn(25); i < n; i++ {
		end := "\r\n"
		switch r.Intn(16) {
		case 0:
			b.WriteString("\r\n")
			continue
		case 1:
			fmt.Fprintf(&b, "\x1b[3%dm", r.Intn(8))
		case 2:
			fmt.Fprintf(&b, "\x1b]8;;https://example.com/%d\x1b\\", r.Intn(1000))
		case 3:
			b.WriteString("\x1b]8;;\x1b\\\x1b[0m")
		case 4:
			fmt.Fprintf(&b, "\x1b[4%dm\x1b[%dX\x1b[0m", r.Intn(8), 1+r.Intn(9))
		case 5:
			fmt.Fprintf(&b, "\x1b[%dC", 1+r.Intn(20))
		case 6:
			b.WriteString(strings.Repeat(" ", 1+r.Intn(12)))
		case 7:
			for p := 0; p < 1+r.Intn(5); p++ {
				fmt.Fprintf(&b, "progress %d%%\r", r.Intn(100))
			}
		case 8:
			end = "" // left for the next step to finish
		case 9:
			b.WriteString("\x1b[2K\r")
		case 10:
			b.WriteString("\x1b[1A\x1b[2Kedited above\r\n")
		}
		k := 1 + r.Intn(30)
		if r.Intn(6) == 0 {
			k = 60 + r.Intn(500) // wrapped over many rows
		}
		for j := 0; j < k; j++ {
			if j > 0 {
				b.WriteByte(' ')
			}
			if r.Intn(6) == 0 {
				fmt.Fprintf(&b, "\x1b[1;3%dm%s\x1b[22;39m", r.Intn(8), incrWords[r.Intn(len(incrWords))])
			} else {
				b.WriteString(incrWords[r.Intn(len(incrWords))])
			}
		}
		b.WriteString(end)
	}
	return b.String()
}

// incrEvent is now and then something that changes the history as a whole,
// or what is kept of it: a clear, the screen erased, a reset, a scroll
// region, a scroll up, the alternate screen. alt says the program is on it.
func incrEvent(r *rand.Rand, alt *bool) string {
	if *alt {
		if r.Intn(2) == 0 {
			*alt = false
			return "\x1b[?1049l"
		}
		return "\x1b[Hfull screen " + incrWords[r.Intn(len(incrWords))]
	}
	switch r.Intn(40) {
	case 0:
		return "\x1b[H\x1b[2J\x1b[3J" // clear
	case 1:
		return "\x1b[2J"
	case 2:
		return "\x1bc" // reset
	case 3:
		return "\x1b[5;10r\x1b[10;1Hin a region\r\n\r\n\r\n\x1b[r"
	case 4:
		return fmt.Sprintf("\x1b[%dS", 1+r.Intn(5))
	case 5:
		return "\x1b[H\x1bM\x1bMreverse at the top"
	case 6, 7:
		*alt = true
		return "\x1b[?1049h\x1b[Hon the alternate screen"
	}
	return ""
}

// writeSplit writes p in pieces of any size, sequences cut across writes.
func writeSplit(r *rand.Rand, write func([]byte), p string) {
	for len(p) > 0 {
		n := min(len(p), 1+r.Intn(400))
		write([]byte(p[:n]))
		p = p[n:]
	}
}

// fullHistory is the history formatted whole, as History makes it.
func fullHistory(t *testing.T, s *sessionScreen) []string {
	t.Helper()
	out, err := s.t.History()
	if err != nil {
		t.Fatal(err)
	}
	rows := splitRows(out)
	if len(rows) > s.maxLines {
		rows = rows[len(rows)-s.maxLines:]
	}
	return rows
}

// lineDiff shows where two histories first differ.
func lineDiff(got, want []string) string {
	for i := 0; i < min(len(got), len(want)); i++ {
		if got[i] != want[i] {
			return fmt.Sprintf("line %d of %d/%d:\n  got  %q\n  want %q", i, len(got), len(want), got[i], want[i])
		}
	}
	return fmt.Sprintf("%d lines, want %d", len(got), len(want))
}

// After every step (a restore save's 15 s of output) History is what a
// format of all of it gives, byte for byte: across hundreds of steps of
// output of every kind, with clears, resets, resizes, a new bound, the
// alternate screen, the terminal made again, and its oldest rows let go at
// the bound. Most steps format only the new rows.
func TestHistoryInPartsIsTheWholeAfterEveryStep(t *testing.T) {
	why := map[string]int{}
	incr, steps := 0, 0
	for seed := int64(1); seed <= 6; seed++ {
		r := rand.New(rand.NewSource(seed))
		s, err := newSessionScreen(20+r.Intn(160), 5+r.Intn(30), 120+r.Intn(200))
		if err != nil {
			t.Fatal(err)
		}
		alt := false
		for step := 0; step < 300; step++ {
			out := incrOutput(r)
			if r.Intn(4) == 0 {
				out += incrEvent(r, &alt)
			}
			writeSplit(r, func(p []byte) { _, _ = s.Write(p) }, out)
			switch r.Intn(60) {
			case 0, 1:
				s.Resize(20+r.Intn(160), 5+r.Intn(30))
			case 2:
				s.SetMaxLines(120 + r.Intn(200))
			case 3:
				_ = s.t.Renew()
			}
			if s.IsAltScreen() {
				continue
			}
			s.headRedo = "kept"
			got := s.History()
			want := fullHistory(t, s)
			if !slices.Equal(got, want) {
				t.Fatalf("seed %d step %d (last format of all of it: %q): History is not the whole formatted: %s", seed, step, s.headRedo, lineDiff(got, want))
			}
			steps++
			switch s.headRedo {
			case "":
				incr++
			case "kept":
			default:
				why[s.headRedo]++
			}
		}
		s.Close()
	}
	t.Logf("%d steps compared: %d formatted only their new rows, all of it formatted for %v", steps, incr, why)
	if incr < steps/2 {
		t.Errorf("only %d of %d steps formatted only their new rows", incr, steps)
	}
	for _, w := range []string{"fewer rows", "moved", "resize", "alternate screen", "bound"} {
		if why[w] == 0 {
			t.Errorf("no step formatted all of the history for %q: the fixture does not reach it", w)
		}
	}
}

// A restore from dumps made with the history formatted in parts is the
// restore from dumps made with it formatted whole: each dump's history is
// the same, and so are the screen and scrollback the restore brings back.
func TestARestoreFromAHistoryFormattedInPartsIsTheSame(t *testing.T) {
	key, _ := crypto.NewSessionKey()
	box, _ := crypto.NewBox(key)
	identity := func(b []byte) ([]byte, error) { return b, nil }
	dir := t.TempDir()
	agent := func(full bool) *Agent {
		a := handoverAgent(t, box)
		a.scrollbackLines = 300
		a.screen.SetMaxLines(a.scrollbackLines)
		a.screen.fullHistory = full
		return a
	}
	parts, whole := agent(false), agent(true)
	restore := func(path string) (string, string, []string) {
		b := agent(true)
		b.resumeDump = readScrollbackDump(path, identity)
		if b.resumeDump == nil {
			t.Fatal("the dump did not come back")
		}
		b.restoreResumedScrollback()
		b.screenMu.Lock()
		defer b.screenMu.Unlock()
		return buildSnapshot(b.screen, b.snapshotHistory(), nil, maxSnapshotPlaintext, false), b.screen.Render(), b.screen.History()
	}
	r := rand.New(rand.NewSource(7))
	alt := false
	restored := 0
	for step := 0; step < 200; step++ {
		out := incrOutput(r)
		if r.Intn(4) == 0 {
			out += incrEvent(r, &alt)
		}
		parts.record([]byte(out))
		whole.record([]byte(out))
		pp, wp := filepath.Join(dir, "parts.json"), filepath.Join(dir, "whole.json")
		if err := parts.writeScrollbackDumpTo(pp, identity); err != nil {
			t.Fatal(err)
		}
		if err := whole.writeScrollbackDumpTo(wp, identity); err != nil {
			t.Fatal(err)
		}
		pb, _ := os.ReadFile(pp)
		wb, _ := os.ReadFile(wp)
		if string(pb) != string(wb) {
			d, w := readScrollbackDump(pp, identity), readScrollbackDump(wp, identity)
			t.Fatalf("step %d: the dumps differ: %s", step, lineDiff(d.History, w.History))
		}
		if step%25 != 24 {
			continue
		}
		ps, pr, ph := restore(pp)
		ws, wr, wh := restore(wp)
		if ps != ws || pr != wr || !slices.Equal(ph, wh) {
			t.Fatalf("step %d: restored from the dump made in parts, the session is not the one restored from the whole", step)
		}
		restored++
	}
	if restored == 0 {
		t.Fatal("nothing restored")
	}
}

// A session whose output scrolls steadily (a line a second, some wrapped)
// formats, at each restore save, about the rows that scrolled off since,
// not its whole history.
func TestScrollingOutputFormatsOnlyItsNewRows(t *testing.T) {
	s, err := newSessionScreen(100, 30, 20000)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := rand.New(rand.NewSource(3))
	for i := 0; i < 4000; i++ {
		fmt.Fprintf(s, "\x1b[3%dmline %d\x1b[0m %s\r\n", i%8, i, strings.Repeat("word ", r.Intn(40)))
	}
	s.History()
	const steps = 40
	var formatted, added uint64
	worst := 0.0
	for step := 0; step < steps; step++ {
		before := s.HistoryLen()
		for i := 0; i < 15; i++ { // 15 s of a line a second
			fmt.Fprintf(s, "\x1b[3%dmstep %d line %d\x1b[0m %s\r\n", i%8, step, i, strings.Repeat("word ", r.Intn(40)))
		}
		n := uint64(s.HistoryLen() - before)
		f0 := s.t.RowsFormatted()
		s.History()
		f := s.t.RowsFormatted() - f0
		formatted += f
		added += n
		if limit := 2*n + 64; f > limit {
			worst = max(worst, float64(f))
		}
	}
	t.Logf("history %d rows; %d steps: %d rows scrolled off, %d rows formatted (%.0f a step, %.0f a minute at a save every 15 s)",
		s.HistoryLen(), steps, added, formatted, float64(formatted)/steps, 4*float64(formatted)/steps)
	if worst > 0 {
		t.Errorf("a step formatted %.0f rows for about %d new ones: the whole history, not what scrolled off", worst, added/steps)
	}
}

// At its bound the terminal lets its oldest rows go, a page of them at a
// time: the rows kept move up. Output that repeats (here a cycle of 7 lines,
// which no page holds a whole number of) reads the same at the ends of
// what is kept after a move as before it, so the move itself is what tells:
// the row pinned where the kept lines end is no longer there.
func TestHistoryInPartsFollowsTheOldestRowsLetGo(t *testing.T) {
	s, err := newSessionScreen(40, 10, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	why := map[string]int{}
	line := 0
	for step := 0; step < 200; step++ {
		lines := 15
		if step%10 == 9 {
			lines = 1500 // a burst: more rows than a page let go
		}
		for i := 0; i < lines; i++ {
			fmt.Fprintf(s, "cycle %d %s\r\n", line%7, strings.Repeat("ab", line%7*5))
			line++
		}
		s.headRedo = "kept"
		got := s.History()
		if want := fullHistory(t, s); !slices.Equal(got, want) {
			t.Fatalf("step %d: History is not the whole formatted: %s", step, lineDiff(got, want))
		}
		why[s.headRedo]++
	}
	t.Logf("formatted all of the history for %v", why)
	if why["moved"] == 0 || why["fewer rows"] == 0 {
		t.Fatalf("fixture: the bound let rows go %d times with as many rows after, %d with fewer", why["moved"], why["fewer rows"])
	}
}
