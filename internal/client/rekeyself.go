// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"time"

	"reminal/internal/session"
)

// A session signs itself out of a revoke: it does not wait to be told. It
// looks at the revoke revisions (revision.go) on a short timer and before it
// hands its session key to anyone, and when one differs from when it began
// it restarts in place under a new session key and a new PIN, as the rekey
// verb does. So a revoke the command could not deliver (a session busy or
// not reached, a crash after the list was saved, a self-revoke, another
// user's sessions on this machine) is still acted on, and the key from
// before the revoke is never handed out again.

// rekeyCheckEvery is how often a session looks at the revoke revisions.
const rekeyCheckEvery = 5 * time.Second

// rekeyRetryAfter is how long a session waits to try again when its re-key's
// restart failed. It hands its key to no one meanwhile.
const rekeyRetryAfter = time.Minute

// rekeyNow re-keys this session if a revoke is due: a new PIN for the next
// process, and a restart in place. state is "current" when nothing is due,
// "restarting" when a re-key is already under way (or waiting to be tried
// again), and "" when this call started one.
func (a *Agent) rekeyNow() (state string, err error) {
	if !a.rekeyDue() {
		return "current", nil
	}
	if time.Now().UnixNano() < a.rekeyRetryAt.Load() {
		return "restarting", nil
	}
	if !a.rekeying.CompareAndSwap(false, true) {
		return "restarting", nil
	}
	pin, err := session.NewPIN(session.PINLength)
	if err != nil {
		a.rekeying.Store(false)
		return "", err
	}
	hash, err := session.HashPIN(pin)
	if err != nil {
		a.rekeying.Store(false)
		return "", err
	}
	a.nextPIN, a.nextPinHash = pin, hash
	// The counters as of this decision: the successor begins from here, so a
	// revoke landing during the restart is seen (restart_revoked.go).
	a.nextRevoked = revisionsNow()
	go a.restartForRekey()
	return "", nil
}

// restartForRekey restarts this session in place for a re-key. If the
// restart fails this process is still here, under the old key and PIN: its
// control socket is opened again (the tear-down closed it), it keeps
// handing its key to no one, and the re-key is tried again after
// rekeyRetryAfter.
func (a *Agent) restartForRekey() {
	// A moment for a control reply ("ok") to reach its sender first.
	time.Sleep(50 * time.Millisecond)
	restart := a.restartFn
	if restart == nil {
		restart = a.executeRestart
	}
	if err := restart(); err != nil {
		a.nextPIN, a.nextPinHash = "", ""
		a.nextRevoked = nil
		a.rekeyRetryAt.Store(time.Now().Add(rekeyRetryAfter).UnixNano())
		a.stopControlFn = a.listenControl()
		a.rekeying.Store(false)
		a.broadcastNotice("a device was removed from this machine, and signing this session out of it failed (" +
			err.Error() + "); no one can connect until it is tried again in a minute")
	}
}

// keyWithheld reports whether this session's key must not be handed out
// now: a revoke is due (sessions only: the machine channel re-keys on its
// own owner check, and a revoked device fails IsOwner there). It starts the
// re-key; the viewer's handshake is not
// answered, and the viewer's next try reaches the restarted session and its
// new key.
func (a *Agent) keyWithheld() bool {
	if a.machine || !a.rekeyDue() {
		return false
	}
	_, _ = a.rekeyNow()
	return true
}

// watchRevokes re-keys this session when a revoke is due, looked at every
// interval until stop is closed. Sessions only: the machine channel re-keys
// on its own owner check.
func (a *Agent) watchRevokes(stop <-chan struct{}, interval time.Duration) {
	if a.machine {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if a.rekeyDue() {
				_, _ = a.rekeyNow()
			}
		}
	}
}
