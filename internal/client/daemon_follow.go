// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"time"

	"reminal/internal/session"
	"reminal/internal/updater"
)

// Sessions follow the daemon onto a new binary. Every upgrade, whichever way
// it came (`reminal upgrade` here, a machine's upgrade from the page, an
// installer), starts the daemon anew on the new binary (watchBinaryAndExit,
// execDaemonInPlace). A session restarts only when asked, and only the
// upgrade from the page asked (restartOtherSessions): after `reminal
// upgrade` here every session stayed on the old binary, fixes and all,
// until a `reminal restart --all` by hand.
//
// So the daemon moves them: each shell session whose record says an older
// version, or none (a session from before records said), is asked to
// restart in place (executeRestart: its shell, the agent in it and its
// conversation, its id and PIN kept; viewers reconnect within a second).
// One at a time, followGap apart, and only one nobody has typed in for
// followQuiet: never under someone's fingers. Not a port forward (restarted
// by the upgrade that replaced it, or by hand), and never onto an older
// binary than the one it runs.

// followQuiet is how long nobody may have typed in a session before it is
// moved; followEvery how often the daemon looks; followGap the time between
// two sessions moved; followTries how often one that does not restart is
// asked.
const (
	followQuiet = 2 * time.Minute
	followEvery = time.Minute
	followTries = 3
)

var followGap = 5 * time.Second

// followRestart asks the session at pid to restart in place; followSessions
// reads the sessions' records (a test's own).
var (
	followRestart = func(pid int) error {
		_, err := sendControlTo(pid, "restart")
		return err
	}
	followSessions = session.ReadAllActive
	// followRecord reads one session's record as it is now (a test's own).
	followRecord = func(id string) (session.Active, bool) {
		a, err := session.ReadActiveByID(id)
		if err != nil || a == nil {
			return session.Active{}, false
		}
		return *a, true
	}
)

// follower is the daemon's record of the sessions it asked to move.
type follower struct {
	ver   string
	asked map[followKey]int // times asked, by session process
}

// followKey names one session process: a pid reused by another is another.
type followKey struct {
	pid     int
	started time.Time
}

func newFollower(ver string) *follower {
	return &follower{ver: ver, asked: map[followKey]int{}}
}

// behind says session a runs an older binary than the daemon's, or does not
// say which.
func (f *follower) behind(a *session.Active) bool {
	return a.Version == "" || updater.Newer(a.Version, f.ver)
}

// pass asks each session behind and quiet at now to restart, one at a time;
// it returns early once stop is closed.
func (f *follower) pass(now time.Time, stop <-chan struct{}) {
	// A build that does not say its version (dev, a test's) cannot tell
	// older from newer.
	if !updater.Newer("0.0.0", f.ver) {
		return
	}
	all, err := followSessions()
	if err != nil {
		return
	}
	start := time.Now()
	for i := range all {
		a := &all[i]
		if a.IsPort() || a.PID <= 0 || !f.behind(a) || now.Sub(a.LastInput) < followQuiet {
			continue
		}
		k := followKey{a.PID, a.PidStartedAt}
		if f.asked[k] >= followTries {
			continue
		}
		// Read again just before it is asked: the list was read at the
		// pass's start, and the k-th is asked (k-1) followGaps later. Typed
		// in since (or gone, or another process now), it is left for a later
		// pass: a session was restarted some 4 s into a person's typing.
		if cur, ok := followRecord(a.ID); !ok || cur.PID != a.PID || now.Add(time.Since(start)).Sub(cur.LastInput) < followQuiet {
			continue
		}
		f.asked[k]++
		if err := followRestart(a.PID); err != nil {
			session.LogRestore(a.ID, "did not follow the daemon onto v%s: %v", f.ver, err)
		}
		select {
		case <-stop:
			return
		case <-time.After(followGap):
		}
	}
}

// followUpgrade moves the sessions behind onto this daemon's binary, now
// and as they become quiet, until stop.
func followUpgrade(stop <-chan struct{}, ver string) {
	f := newFollower(ver)
	t := time.NewTicker(followEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			f.pass(time.Now(), stop)
		}
	}
}
