// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"reminal/internal/session"
)

// A daemon that cannot watch processes for their exit (pidfd_open refused:
// a Linux kernel before 5.3, an emulation, a seccomp filter) watched nothing
// and said nothing: a crashed agent session silently never came back. It
// says so in its log, once per daemon start (not once per session), with the
// reason, and what it means.
func TestAutoRestoreSaysOnceWhenItCannotWatchProcesses(t *testing.T) {
	var buf bytes.Buffer
	var mu sync.Mutex
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) })
	said := func() []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for _, l := range strings.Split(buf.String(), "\n") {
			if strings.Contains(l, "function not implemented") {
				out = append(out, l)
			}
		}
		return out
	}

	g := newARRig(t, nil)
	g.waitErr = errors.New("function not implemented")
	for _, id := range []string{"AGENT101", "AGENT102", "AGENT103"} {
		g.start(id, "claude")
	}
	lines := said()
	if len(lines) != 1 {
		t.Fatalf("lines saying it cannot watch: %q, want exactly one for the daemon", lines)
	}
	l := lines[0]
	for _, want := range []string{"function not implemented", "not be brought back automatically"} {
		if !strings.Contains(l, want) {
			t.Errorf("%q does not say %q", l, want)
		}
	}
	// A daemon started again says it again, once.
	g2 := newARRig(t, nil)
	g2.waitErr = errors.New("function not implemented")
	g2.start("AGENT201", "claude")
	g2.start("AGENT202", "claude")
	if n := len(said()); n != 2 {
		t.Errorf("after a second daemon start: %d lines, want 2 (one each)", n)
	}
}

// control: a daemon that can watch says nothing of the kind.
func TestAutoRestoreSaysNothingWhenItCanWatch(t *testing.T) {
	var buf bytes.Buffer
	var mu sync.Mutex
	prevOut := log.Writer()
	log.SetOutput(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	t.Cleanup(func() { log.SetOutput(prevOut) })
	g := newARRig(t, nil)
	g.start("AGENT301", "claude")
	mu.Lock()
	defer mu.Unlock()
	if strings.Contains(buf.String(), "brought back automatically") {
		t.Errorf("said it cannot watch when it can: %q", buf.String())
	}
}

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// How a session whose record was kept ended, from what it said since it was
// watched: brought back only for a crash, an error, a signal, or no word.
func TestAutoRestoreEndTellsUnexpectedFromOnPurpose(t *testing.T) {
	for _, c := range []struct {
		lines []string
		crash bool
		back  bool
	}{
		{nil, false, true}, // killed outright (kill -9, out of memory)
		{[]string{"ended without a word: pid 12 is gone, its record removed by reminal list (pid 9)"}, false, true},
		{nil, true, true}, // its crash file says something
		{[]string{"ended: error: relay: bad frame (pid 12)"}, false, true},
		{[]string{"ended: signal: SIGTERM received (pid 12)"}, false, true},
		{[]string{"ended: its shell ended: signal: killed (pid 12)"}, false, true},
		{[]string{"auto-restore: it stopped unexpectedly (a signal); bringing it back in 5s (try 1 of 3)"}, false, true},
		// On purpose: never brought back.
		{[]string{"ended: its shell ended: exit status 0 (pid 12)"}, false, false},
		{[]string{"ended: its shell ended: exit status 1 (pid 12)"}, false, false},
		{[]string{"ended: quit: asked to stop (pid 12)"}, false, false},
		{[]string{"ended: hung up: its terminal went away (pid 12)"}, false, false},
		{[]string{"ended: asleep (put to sleep) (pid 12)"}, false, false},
		{[]string{"SIGTERM sent to pid 12 by reminal kill (pid 40): reminal kill", "ended: signal: SIGTERM received (pid 12)"}, false, false},
	} {
		if back, why := autoRestoreEnd(c.lines, c.crash); back != c.back {
			t.Errorf("%q crash=%v: brought back %v (%s), want %v", c.lines, c.crash, back, why, c.back)
		}
	}
}

// A test rig: one daemon's automatic restore over stand-in sessions, a clock
// moved by hand, and the restores it asked for.
type arRig struct {
	t        *testing.T
	mu       sync.Mutex
	now      time.Time
	records  map[string]*session.Restore
	running  map[string]bool
	lines    map[string][]string
	state    map[string]session.AutoRestore
	exits    map[int]chan struct{}
	timers   []arTimer
	restores []string // "<id> <note>"
	notices  []string
	logged   []string // "<id> <line>": what it kept in the restore log
	nextPID  int
	waitErr  error // set: no process can be watched (pidfd_open failing, as on Linux before 5.3)
	ar       *autoRestorer
}

type arTimer struct {
	at time.Time
	f  func()
}

func newARRig(t *testing.T, state map[string]session.AutoRestore) *arRig {
	g := &arRig{t: t, now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC), records: map[string]*session.Restore{}, running: map[string]bool{},
		lines: map[string][]string{}, state: state, exits: map[int]chan struct{}{}, nextPID: 1000}
	if g.state == nil {
		g.state = map[string]session.AutoRestore{}
	}
	g.ar = newAutoRestorer(autoRestoreDeps{
		now: func() time.Time { g.mu.Lock(); defer g.mu.Unlock(); return g.now },
		after: func(d time.Duration, f func()) {
			g.mu.Lock()
			g.timers = append(g.timers, arTimer{g.now.Add(d), f})
			g.mu.Unlock()
		},
		waitExit: func(pid int) (<-chan struct{}, error) {
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.waitErr != nil {
				return nil, g.waitErr
			}
			c := make(chan struct{})
			g.exits[pid] = c
			return c, nil
		},
		readRestore: func(id string) (*session.Restore, error) {
			g.mu.Lock()
			defer g.mu.Unlock()
			if r := g.records[id]; r != nil {
				c := *r
				return &c, nil
			}
			return nil, errNoControlSocket
		},
		running: func(id string) string {
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.running[id] {
				return "pid"
			}
			return ""
		},
		asleep:      func(string) bool { return false },
		loggedSince: func(id string, _ time.Time) []string { g.mu.Lock(); defer g.mu.Unlock(); return g.lines[id] },
		crashSays:   func(string) bool { return false },
		readState:   func(id string) session.AutoRestore { g.mu.Lock(); defer g.mu.Unlock(); return g.state[id] },
		writeState:  func(id string, st session.AutoRestore) { g.mu.Lock(); g.state[id] = st; g.mu.Unlock() },
		restore: func(r session.Restore, note string) (*SpawnedSession, error) {
			g.mu.Lock()
			g.restores = append(g.restores, r.ID+" "+note)
			g.nextPID++
			pid := g.nextPID
			g.running[r.ID] = true
			g.lines[r.ID] = nil
			g.mu.Unlock()
			return &SpawnedSession{ID: r.ID, PID: pid}, nil
		},
		log: func(id, format string, args ...any) {
			g.mu.Lock()
			g.logged = append(g.logged, id+" "+fmt.Sprintf(format, args...))
			g.mu.Unlock()
		},
		notify: func(format string, args ...any) {
			g.mu.Lock()
			g.notices = append(g.notices, fmt.Sprintf(format, args...))
			g.mu.Unlock()
		},
	})
	return g
}

// start: a session running with pid, watched, its record kept as it runs.
func (g *arRig) start(id, fg string) int {
	g.mu.Lock()
	g.nextPID++
	pid := g.nextPID
	g.records[id] = &session.Restore{ID: id, Name: "n-" + id, Fg: fg}
	g.running[id] = true
	g.mu.Unlock()
	g.ar.watch(id, pid)
	return pid
}

// die: the process pid of session id exits, having said lines; keep says
// whether its restore record outlives it (an orderly end removes it).
func (g *arRig) die(id string, pid int, keep bool, lines ...string) {
	g.mu.Lock()
	g.running[id] = false
	g.lines[id] = lines
	if !keep {
		delete(g.records, id)
	}
	c := g.exits[pid]
	g.mu.Unlock()
	if c == nil {
		g.t.Fatalf("pid %d of %s was not watched", pid, id)
	}
	close(c)
	g.settle()
}

// settle waits for the watcher of an exit to have decided.
func (g *arRig) settle() {
	for i := 0; i < 200; i++ {
		time.Sleep(time.Millisecond)
	}
}

// advance moves the clock by d, running the timers due.
func (g *arRig) advance(d time.Duration) {
	g.mu.Lock()
	g.now = g.now.Add(d)
	var due []arTimer
	var keep []arTimer
	for _, tm := range g.timers {
		if !tm.at.After(g.now) {
			due = append(due, tm)
		} else {
			keep = append(keep, tm)
		}
	}
	g.timers = keep
	g.mu.Unlock()
	for _, tm := range due {
		tm.f()
	}
	g.settle()
}

func (g *arRig) lastPID(id string) int {
	g.ar.mu.Lock()
	defer g.ar.mu.Unlock()
	return g.ar.watching[strings.ToUpper(id)]
}

func (g *arRig) count() int { g.mu.Lock(); defer g.mu.Unlock(); return len(g.restores) }

// seen is what the rig recorded, read under its lock.
func (g *arRig) seen(id string) (restores, notices []string, st session.AutoRestore) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.restores...), append([]string(nil), g.notices...), g.state[id]
}

// An agent session killed outright comes back, as reminal restore would
// bring it (its record, its conversation), after a short wait, said as such;
// its new process is watched in turn.
func TestAutoRestoreBringsBackAnAgentKilledOutright(t *testing.T) {
	g := newARRig(t, nil)
	pid := g.start("AGENT001", "claude")
	g.die("AGENT001", pid, true)
	if g.count() != 0 {
		t.Fatal("brought back before its wait")
	}
	g.advance(4 * time.Second)
	if g.count() != 0 {
		t.Fatal("brought back before 5 s")
	}
	g.advance(time.Second)
	if rs, _, _ := g.seen("AGENT001"); len(rs) != 1 || rs[0] != "AGENT001 Brought back after it stopped unexpectedly (try 1 of 3)." {
		t.Fatalf("restores %q", rs)
	}
	if np := g.lastPID("AGENT001"); np == 0 || np == pid {
		t.Errorf("its new process is not watched (pid %d)", np)
	}
}

// Never brought back: a plain shell; a session ended on purpose (its record
// gone, or its last word an orderly end); one running again by itself.
// A session stopped unexpectedly whose record names no program in front is
// left for reminal restore, never brought back by itself; and the restore log
// says so, never nothing: an agent session killed before its record named its
// agent read as exactly this, and left no trace of why it stayed down.
func TestAutoRestoreSaysWhyItLeavesOneWithNoProgram(t *testing.T) {
	g := newARRig(t, nil)
	pid := g.start("SHELL009", "")
	g.die("SHELL009", pid, true)
	g.advance(time.Hour)
	if rs, _, _ := g.seen("SHELL009"); len(rs) != 0 {
		t.Fatalf("brought back: %q", rs)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	said := false
	for _, l := range g.logged {
		if strings.HasPrefix(l, "SHELL009 ") && strings.Contains(l, "auto-restore:") && strings.Contains(l, "no program") {
			said = true
		}
	}
	if !said {
		t.Errorf("left without a word: the restore log has %q", g.logged)
	}
}

func TestAutoRestoreLeavesWhatEndedOnPurposeAndPlainShells(t *testing.T) {
	g := newARRig(t, nil)
	sh := g.start("SHELL001", "")
	g.die("SHELL001", sh, true) // a plain shell, killed outright
	gone := g.start("GONE0001", "claude")
	g.die("GONE0001", gone, false) // ended on purpose: record removed
	exit := g.start("EXIT0001", "claude")
	g.die("EXIT0001", exit, true, "ended: its shell ended: exit status 0 (pid 1)")
	hup := g.start("HUP00001", "claude")
	g.die("HUP00001", hup, true, "ended: hung up: its terminal went away (pid 1)")
	kill := g.start("KILL0001", "claude")
	g.die("KILL0001", kill, true, "SIGTERM sent to pid 1 by reminal kill (pid 2): reminal kill", "ended: signal: SIGTERM received (pid 1)")
	g.advance(10 * time.Minute)
	if rs, _, _ := g.seen(""); len(rs) != 0 {
		t.Errorf("brought back: %q", rs)
	}
}

// At most three times in ten minutes, waiting 5 s, 30 s, then 2 min; the
// fourth stop is not brought back: it is left for reminal restore, said
// once, and stays so.
func TestAutoRestoreStopsAfterThreeTriesInTenMinutes(t *testing.T) {
	g := newARRig(t, nil)
	pid := g.start("AGENT002", "codex")
	waits := []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute}
	for i, w := range waits {
		g.die("AGENT002", pid, true, "ended: signal: SIGSEGV received (pid 1)")
		g.advance(w - time.Second)
		if g.count() != i {
			t.Fatalf("try %d came before its %s wait", i+1, w)
		}
		g.advance(time.Second)
		if g.count() != i+1 {
			rs, _, _ := g.seen("")
			t.Fatalf("try %d did not come after %s: %q", i+1, w, rs)
		}
		pid = g.lastPID("AGENT002")
		g.advance(30 * time.Second)
	}
	g.die("AGENT002", pid, true)
	g.advance(time.Hour)
	rs, notices, st := g.seen("AGENT002")
	if len(rs) != 3 {
		t.Fatalf("brought back past its budget: %q", rs)
	}
	if !st.Stopped || st.Why != "Kept stopping after 3 tries in 10 minutes, so it is no longer brought back on its own" {
		t.Errorf("not said why it is left, in the signed words: %+v", st)
	}
	if want := "  reminal: n-AGENT002 (AGENT002) kept stopping after 3 tries, so it is no longer brought back on its own. See: reminal restore\n"; len(notices) != 1 || notices[0] != want {
		t.Errorf("notices %q: want one, %q", notices, want)
	}
	for i, r := range rs {
		if want := fmt.Sprintf("AGENT002 Brought back after it stopped unexpectedly (try %d of 3).", i+1); r != want {
			t.Errorf("restore %d note %q, want %q", i+1, r, want)
		}
	}
}

// Stops spread out (more than ten minutes for any three) are each brought back.
func TestAutoRestoreCountsOnlyTheLastTenMinutes(t *testing.T) {
	g := newARRig(t, nil)
	pid := g.start("AGENT003", "claude")
	for i := 0; i < 5; i++ {
		g.die("AGENT003", pid, true)
		g.advance(6 * time.Minute)
		pid = g.lastPID("AGENT003")
	}
	if g.count() != 5 {
		t.Errorf("restores %d of 5 spread-out stops", g.count())
	}
}

// The count is the session's own, kept on disk: a daemon started again goes
// on with it.
func TestAutoRestoreCountSurvivesTheDaemon(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	state := map[string]session.AutoRestore{"AGENT004": {Tries: []time.Time{t0.Add(-3 * time.Minute), t0.Add(-2 * time.Minute), t0.Add(-time.Minute)}}}
	g := newARRig(t, state) // a new daemon, the count from the last one
	pid := g.start("AGENT004", "claude")
	g.die("AGENT004", pid, true)
	g.advance(time.Hour)
	if rs, _, st := g.seen("AGENT004"); len(rs) != 0 || !st.Stopped {
		t.Errorf("a new daemon did not go on with the count: restores %q, state %+v", rs, st)
	}
}
