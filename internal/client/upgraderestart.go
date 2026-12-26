// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"reminal/internal/protocol"
	"reminal/internal/session"
)

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// sessionCountTTL caches the count between reads. host_info is polled every
// 1.5s while the Host panel is open and ReadAllActive parses one file per
// session, so an uncached count meant hundreds of file reads a minute on a
// machine with a dozen sessions — for a number that changes when someone
// opens or closes a shell.
const sessionCountTTL = 5 * time.Second

var (
	sessCountMu   sync.Mutex
	sessCountVal  int
	sessCountRead time.Time
)

// countRestartableSessions counts the shells a restart would move. Port
// forwards are skipped — they hold no PTY and `restart --all` skips them too.
func countRestartableSessions() int {
	sessCountMu.Lock()
	defer sessCountMu.Unlock()
	if !sessCountRead.IsZero() && time.Since(sessCountRead) < sessionCountTTL {
		return sessCountVal
	}
	all, err := session.ReadAllActive()
	if err != nil {
		return sessCountVal // keep the last good answer rather than claiming zero
	}
	n := 0
	for i := range all {
		if !all[i].IsPort() && all[i].PID > 0 {
			n++
		}
	}
	sessCountVal, sessCountRead = n, time.Now()
	return n
}

// applyLocalRestart hot-restarts this machine's sessions in answer to a
// directory query that asked for it, recording the outcome on the response.
//
// Served by the machine channel's agent — the daemon — which is not itself a
// session, so restartOtherSessions moves every shell and leaves the channel
// carrying this request intact. That is what lets the host answer at all: a
// restart that took the daemon with it could never report back.
func applyLocalRestart(resp *protocol.DirResponse) {
	if resp == nil {
		return
	}
	n := countRestartableSessions()
	if err := restartOtherSessions(); err != nil {
		resp.RestartError = err.Error()
		return
	}
	resp.RestartOK = true
	resp.RestartCount = n
}

// Restarting every session at once (an upgrade, `reminal restart --all`) had
// each new image start, read its records and look for its agent's files in
// the same instant: with a few dozen sessions the machine was loaded for half
// a minute, and everything else started meanwhile waited on it. So sessions
// restart a few at a time (restartInFlight): the next is asked once one
// before it is back, answering as the new image (restartedSince), or once
// restartReadyCap has passed without that, so one that never comes back
// holds up nothing past it.
//
// restartSessionsList reads the sessions to restart, restartSessionSend asks
// one to restart and restartWaitReady waits until it has (a test's own).
var (
	restartSessionsList = session.ReadAllActive
	restartSessionSend  = func(a *session.Active) error {
		_, err := sendControlTo(a.PID, "restart")
		return err
	}
	restartWaitReady = waitRestarted
	restartReadyCap  = 3 * time.Second
	restartInFlight  = 4
)

// restartPoll is how often a restarting session is asked whether it is back.
const restartPoll = 50 * time.Millisecond

// imageStartedAt is when this process image started: what the control verb
// "image" answers, so a restart's caller can tell the image it asked from the
// one that replaced it (a hot restart keeps the pid).
var imageStartedAt = time.Now()

// RestartStaggered asks each session in list to restart with send, at most
// restartInFlight of them restarting at a time, and returns once each has
// come back or been given restartReadyCap to. done hears each answer to send,
// in list order, from the caller's goroutine. A session that refuses takes no
// slot.
func RestartStaggered(list []*session.Active, send func(*session.Active) error, done func(*session.Active, error)) {
	slots := make(chan struct{}, max(1, restartInFlight))
	var wg sync.WaitGroup
	for _, a := range list {
		slots <- struct{}{}
		since := time.Now()
		err := send(a)
		if done != nil {
			done(a, err)
		}
		if err != nil {
			<-slots
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(context.Background(), restartReadyCap)
			defer cancel()
			restartWaitReady(ctx, a, since)
		}()
	}
	wg.Wait()
}

// waitRestarted returns once session a answers as an image started after
// since, or once ctx is done.
func waitRestarted(ctx context.Context, a *session.Active, since time.Time) {
	t := time.NewTicker(restartPoll)
	defer t.Stop()
	for !restartedSince(a, since) {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// restartedSince says session a is served by a process image started after
// since. The pid is its record's as it is now: a Windows restart hands the
// session to a new process, where a Unix one keeps it.
func restartedSince(a *session.Active, since time.Time) bool {
	pid := a.PID
	if cur, ok := session.PeekActiveByID(a.ID); ok && cur.PID > 0 {
		pid = cur.PID
	}
	reply, err := sendControlToDeadline(pid, "image", 4*restartPoll)
	if err != nil {
		return false
	}
	ns, err := strconv.ParseInt(reply, 10, 64)
	return err == nil && ns > since.UnixNano()
}

// restartOtherSessions hot-restarts every session on this host except the one
// serving this request. Best-effort per session: one agent that refuses (an
// old binary, a wedged socket) must not strand the rest on the old version.
func restartOtherSessions() error {
	all, err := restartSessionsList()
	if err != nil {
		return fmt.Errorf("listing sessions: %w", err)
	}
	self := os.Getpid()
	var failed int
	var shells []*session.Active
	for i := range all {
		a := &all[i]
		if a.PID <= 0 || a.PID == self {
			continue
		}
		if a.IsPort() {
			// Forwards hot-swap in place (same id/PIN/URL) so an upgrade reaches
			// them too. Skip a forward whose record has no version: it predates
			// hot-swap and would read the signal as shutdown. It stays on the old
			// code until the user re-exposes — better than killing its URL.
			if a.Version == "" {
				continue
			}
			if err := RestartPortForward(a.PID); err != nil {
				// Windows cannot hot-swap a forward at all. That is the same
				// outcome as the versionless case above — the forward keeps
				// serving on the old code — not a failure: counting it as one
				// made every upgrade on a Windows box with a live `expose`
				// report "failed" after the binary had already been replaced.
				if errors.Is(err, errPortRestartUnsupported) {
					continue
				}
				failed++
			}
			continue
		}
		shells = append(shells, a)
	}
	RestartStaggered(shells, restartSessionSend, func(_ *session.Active, err error) {
		if err != nil {
			failed++
		}
	})
	if failed > 0 {
		return fmt.Errorf("%d session%s did not restart; they stay on the old binary until restarted by hand", failed, plural(failed))
	}
	return nil
}
