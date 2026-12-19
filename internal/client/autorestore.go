// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"reminal/internal/proc"
	"reminal/internal/session"
)

// The daemon brings back an agent session that stopped unexpectedly while it
// runs (a crash, a kill from outside), as `reminal restore <id>` would: its
// conversation resumed. Never one ended on purpose, never a plain shell.
//
// How it learns: no sweep. The daemon waits on each live session's process
// for its exit (proc.WaitExit: a pidfd, kqueue, or a process handle), armed
// for every live session when it starts and for each session as it starts
// (it says so on the daemon's notes socket, "watch") or is brought back.
//
// What it does on an exit, in order:
//   - the restore record is gone: the session ended on purpose (its shell
//     exited, reminal end/kill/stop, its page's close) — nothing;
//   - it is running again (a successor), or asleep — nothing;
//   - no agent in front (Fg): a plain shell — nothing;
//   - its last word since it was watched says how it went (autoRestoreEnd):
//     an orderly end — nothing; a crash, an error, a signal, or none at all —
//     brought back, at most autoRestoreMax times in autoRestoreWindow, after
//     autoRestoreBackoff; past that it is left for `reminal restore`, said.

const (
	autoRestoreMax    = 3
	autoRestoreWindow = 10 * time.Minute
)

// autoRestoreBackoff is the wait before the nth automatic restore (from 0)
// within the window.
var autoRestoreBackoff = []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute}

// The words (owner-visible): the restore banner's note on each automatic restore; why
// reminal restore lists it once it gave up (that list adds "To bring it
// back: reminal restore <ID>"); the daemon's notice then, for "<name> (<ID>)".
const (
	autoRestoreBannerFmt = "Brought back after it stopped unexpectedly (try %d of %d)."
	autoRestoreStopWhy   = "Kept stopping after %d tries in %d minutes, so it is no longer brought back on its own"
	autoRestoreNoticeFmt = "  reminal: %s kept stopping after %d tries, so it is no longer brought back on its own. See: reminal restore\n"
)

// autoRestoreEnd says whether a session whose record was kept ended in a way
// that is brought back. lines are what was kept for it since it was watched,
// oldest first (none: a process killed outright says nothing); crash is
// whether its crash file says something.
func autoRestoreEnd(lines []string, crash bool) (bool, string) {
	line := ""
	for _, l := range lines {
		// reminal itself signalled it (reminal kill, end, the daemon): ended
		// on purpose, whatever the session said after.
		if strings.Contains(l, " sent to pid ") && strings.Contains(l, " by reminal") {
			return false, "ended by reminal itself"
		}
		// The daemon's own lines about it are not its word.
		if !strings.HasPrefix(l, "auto-restore: ") {
			line = l
		}
	}
	if crash {
		return true, "a crash"
	}
	switch {
	case line == "":
		return true, "no word (killed outright)"
	case strings.HasPrefix(line, "ended without a word"):
		return true, "no word (killed outright)"
	case !strings.HasPrefix(line, "ended: "):
		// Anything else it said since (a restore note, a save) is not how it
		// ended: it went without a word.
		return true, "no word (killed outright)"
	}
	why := strings.TrimPrefix(line, "ended: ")
	switch {
	case strings.HasPrefix(why, "error: "):
		return true, "an error"
	case strings.HasPrefix(why, "signal: "):
		return true, "a signal"
	case strings.HasPrefix(why, "its shell ended: signal"):
		return true, "its shell killed by a signal"
	}
	// Its shell exited (whatever its status), asked to quit, hung up (its
	// terminal closed), put to sleep: ended on purpose.
	return false, "ended on purpose"
}

// autoRestoreDeps is what the automatic restore works with: the real ones in
// the daemon, stand-ins in its tests.
type autoRestoreDeps struct {
	now         func() time.Time
	after       func(d time.Duration, f func())
	waitExit    func(pid int) (<-chan struct{}, error)
	readRestore func(id string) (*session.Restore, error)
	running     func(id string) string
	asleep      func(id string) bool
	loggedSince func(id string, since time.Time) []string
	crashSays   func(id string) bool
	readState   func(id string) session.AutoRestore
	writeState  func(id string, ar session.AutoRestore)
	restore     func(r session.Restore, note string) (*SpawnedSession, error)
	log         func(id, format string, args ...any)
	notify      func(format string, args ...any)
}

type autoRestorer struct {
	d        autoRestoreDeps
	mu       sync.Mutex
	watching map[string]int // session id -> the pid waited on
	// cannotWatch says once, in the daemon's log, that no process can be
	// watched for its exit here (the first refusal's reason): said per daemon
	// start, not per session.
	cannotWatch sync.Once
}

func newAutoRestorer(d autoRestoreDeps) *autoRestorer {
	return &autoRestorer{d: d, watching: map[string]int{}}
}

// watch waits for session id's process pid to exit, once per (id, pid).
func (ar *autoRestorer) watch(id string, pid int) {
	id = strings.ToUpper(strings.TrimSpace(id))
	if id == "" || pid <= 0 {
		return
	}
	ar.mu.Lock()
	if ar.watching[id] == pid {
		ar.mu.Unlock()
		return
	}
	ar.watching[id] = pid
	ar.mu.Unlock()
	armed := ar.d.now()
	done, err := ar.d.waitExit(pid)
	if err != nil {
		ar.mu.Lock()
		if ar.watching[id] == pid {
			delete(ar.watching, id)
		}
		ar.mu.Unlock()
		// Without the kernel's word on a process's exit (pidfd_open refused:
		// Linux before 5.3, an emulation, a seccomp filter), nothing is
		// watched: said, once, rather than nothing at all.
		ar.cannotWatch.Do(func() {
			log.Printf("auto-restore: cannot watch session processes for their exit on this machine (%v); an agent session that stops unexpectedly will not be brought back automatically here (reminal restore still brings it back)", err)
		})
		return
	}
	go func() {
		<-done
		ar.mu.Lock()
		if ar.watching[id] != pid {
			ar.mu.Unlock()
			return // a newer process of this session is watched instead
		}
		delete(ar.watching, id)
		ar.mu.Unlock()
		ar.exited(id, armed)
	}()
}

// exited decides, as session id's watched process is gone, whether it comes
// back by itself.
func (ar *autoRestorer) exited(id string, armed time.Time) {
	r, err := ar.d.readRestore(id)
	if err != nil || r == nil {
		return // ended on purpose: its record went with it
	}
	if ar.d.running(id) != "" || ar.d.asleep(id) {
		return
	}
	if r.Fg == "" {
		// A plain shell: left for reminal restore, as before; said, never
		// nothing (an agent killed before its record named it read as this).
		ar.d.log(id, "auto-restore: not brought back: its record names no program in front of it; reminal restore lists it")
		return
	}
	back, why := autoRestoreEnd(ar.d.loggedSince(id, armed), ar.d.crashSays(id))
	if !back {
		return
	}
	now := ar.d.now()
	st := ar.d.readState(id)
	if st.Stopped {
		return
	}
	var recent []time.Time
	for _, t := range st.Tries {
		if now.Sub(t) < autoRestoreWindow {
			recent = append(recent, t)
		}
	}
	if len(recent) >= autoRestoreMax {
		st.Tries, st.Stopped = recent, true
		// The tries it was brought back (autoRestoreMax), as signed: "after 3 tries".
		st.Why = fmt.Sprintf(autoRestoreStopWhy, autoRestoreMax, int(autoRestoreWindow/time.Minute))
		ar.d.writeState(id, st)
		ar.d.log(id, "auto-restore: stopped after %d stops in the window: %s (last: %s)", len(recent)+1, st.Why, why)
		label := id
		if r.Name != "" {
			label = r.Name + " (" + id + ")"
		}
		ar.d.notify(autoRestoreNoticeFmt, label, autoRestoreMax)
		return
	}
	n := len(recent)
	st.Tries = append(recent, now)
	ar.d.writeState(id, st)
	wait := autoRestoreBackoff[n]
	ar.d.log(id, "auto-restore: it stopped unexpectedly (%s); bringing it back in %s (try %d of %d)", why, wait, n+1, autoRestoreMax)
	ar.d.after(wait, func() {
		// Still gone, still kept, still not running: something else (a
		// restore by hand) may have brought it back meanwhile.
		r, err := ar.d.readRestore(id)
		if err != nil || r == nil || ar.d.running(id) != "" || ar.d.asleep(id) {
			return
		}
		sp, err := ar.d.restore(*r, fmt.Sprintf(autoRestoreBannerFmt, n+1, autoRestoreMax))
		if err != nil {
			ar.d.log(id, "auto-restore: could not bring it back: %v", err)
			return
		}
		if sp != nil && sp.PID > 0 {
			ar.watch(id, sp.PID)
		}
	})
}

// daemonAutoRestore is the daemon's automatic restore, set by
// startAutoRestore; nil elsewhere.
var (
	daemonAutoRestoreMu sync.Mutex
	daemonAutoRestore   *autoRestorer
)

// startAutoRestore arms the automatic restore in the daemon: every live
// session is watched now; one that starts later says so ("watch").
// REMINAL_NO_RESTORE=1 turns it off, as it turns off the restore at start.
func startAutoRestore() {
	if os.Getenv("REMINAL_NO_RESTORE") == "1" {
		return
	}
	ar := newAutoRestorer(autoRestoreDeps{
		now:         time.Now,
		after:       func(d time.Duration, f func()) { time.AfterFunc(d, f) },
		waitExit:    proc.WaitExit,
		readRestore: session.ReadRestore,
		running:     runningElsewhere,
		asleep:      session.IsAsleep,
		loggedSince: session.LoggedSince,
		crashSays:   session.CrashLogSaysSomething,
		readState:   session.ReadAutoRestore,
		writeState:  func(id string, st session.AutoRestore) { _ = session.WriteAutoRestore(id, st) },
		restore:     RestoreSessionWith,
		log:         session.LogRestore,
		notify:      func(format string, args ...any) { agentNotify(format, args...) },
	})
	daemonAutoRestoreMu.Lock()
	daemonAutoRestore = ar
	daemonAutoRestoreMu.Unlock()
	if all, err := session.ReadAllActive(); err == nil {
		for _, a := range all {
			if a.Kind != session.KindPort && a.Alive() {
				ar.watch(a.ID, a.PID)
			}
		}
	}
}

// autoRestoreWatch has the daemon watch session id's process pid (the
// "watch" a session sends as it starts; a restore's new process).
func autoRestoreWatch(id string, pid int) {
	daemonAutoRestoreMu.Lock()
	ar := daemonAutoRestore
	daemonAutoRestoreMu.Unlock()
	if ar != nil {
		ar.watch(id, pid)
	}
}

// askDaemonToWatch tells the daemon this session's process is pid, so it
// learns at once if the session stops unexpectedly. Best effort: no daemon,
// nothing watched (the session is then left for reminal restore, as before).
func askDaemonToWatch(id string, pid int) {
	_, _ = notesRoundTripWithin(notesReq{Cmd: "watch", ID: id, PID: pid}, 2*time.Second)
}
