// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"reminal/internal/proc"
	"reminal/internal/protocol"
	"reminal/internal/session"
)

// The directory host is a machine's presence responder for `reminal machines`.
// It registers the machine's owner-derived directory channel on the relay and,
// once an owner proves ownership there with the same own_init/own_resp handshake
// used for a PIN-free connect, answers "what sessions are you running?" with an
// end-to-end-encrypted list — so the relay never learns what's running, and only
// an enrolled owner can read the reply.
//
// Every agent runs one host goroutine, but exactly one serves per machine: a
// machine-local flock (see dirhostlock.go) elects the single host, and the
// others stand by and take over promptly when it exits. We do NOT lean on the
// relay's own election, because it differs by relay — the production relay
// supersedes a same-credential agent while the local relay rejects it, so
// without the lock sibling sessions would ping-pong the channel and the machine
// would flap online/offline. Whichever session holds the lock answers from the
// shared local session registry (the same one `reminal list` reads), so it
// doesn't matter which won. A machine with no owners never opens the channel.

const (
	// With single-host locking there's no sibling to fight, so a dropped
	// connection is always a genuine network blip — reclaim fast. Cap the backoff
	// low (not tens of seconds): after a wake-from-sleep or a network flap we want
	// the machine's presence back within seconds, so the phone stops showing it
	// gray. A failed dial is a cheap TCP attempt, so polling every few seconds
	// while the network is still down costs little.
	dirHostRetry    = 2 * time.Second
	dirHostRetryMax = 8 * time.Second
	// How often a standing-by agent re-checks to take over the lock, and how
	// often an unowned machine re-checks for newly-enrolled owners.
	dirHostLockPoll     = 3 * time.Second
	dirHostOwnerRecheck = 60 * time.Second
)

// runDirectoryHost keeps this machine's directory channel served for as long as
// stop is open. Safe to run on every agent; a no-op while unowned. isDaemon is
// true only for the standalone background-host daemon (see RunDaemon); false for
// session-embedded hosts.
func runDirectoryHost(stop <-chan struct{}, isDaemon bool, version string) {
	w := &hostWait{isDaemon: isDaemon}
	// downSince is when a session first found the machine's daemon not
	// answering, on a machine that has one; zero while it answers.
	var downSince time.Time
	for {
		if stopped(stop) {
			return
		}
		nudge := dirHostNudged() // before the checks: a nudge during them is not lost
		if !isDaemon {
			// The daemon answers: it serves the machine, or is about to. A
			// session never takes the channel from under it.
			if daemonAnswers() {
				downSince = time.Time{}
				if w.sleep(stop, nudge, dirHostLockPoll) {
					return
				}
				continue
			}
			// A machine that has a daemon (its service installed, or its pid
			// alive: started by hand, or re-exec'ing) whose daemon does not
			// answer. Windows starts it again from here (no service manager
			// restarts it there). Once it has been quiet for dirHostDownGrace
			// (a daemon starting or restarting is not taken for one that is
			// down), a session serves the machine if it can take the lock:
			// that is, when the daemon is not running. A daemon that is alive
			// but not answering (stopped, or stuck) still holds the lock and
			// its relay connection, so nothing takes over until it runs again
			// or is ended; the CLI and doctor say "isn't running" for it from
			// the same ping.
			if serviceInstalledHere() || daemonAlive() {
				if !daemonAlive() {
					if exe, err := os.Executable(); err == nil {
						respawnDaemonAfterUpgrade(exe)
					}
				}
				if downSince.IsZero() {
					downSince = time.Now()
				}
				if time.Since(downSince) < dirHostDownGrace {
					if w.sleep(stop, nudge, dirHostLockPoll) {
						return
					}
					continue
				}
			}
		}
		if of, err := loadOwners(); noOwners(of, err) {
			// Woken at once by `reminal add owner` (TellDirectoryHosts); the
			// timed recheck is only the fallback.
			if w.sleep(stop, nudge, dirHostOwnerRecheck) {
				return
			}
			continue
		}
		lock, ok := tryLockDirHost()
		if !ok {
			if w.sleep(stop, nudge, dirHostLockPoll) {
				return
			}
			continue
		}
		// The hand-over order, in both directions (session to daemon, daemon
		// to session): a host makes its channel to the relay only once it
		// holds the machine's lock, and lets the lock go only once that
		// channel is closed, so nothing more can be sent on it
		// (serveDirectoryLocked). So two hosts are never on the channel at
		// once, and an owner's query is answered by one of them or, in the
		// gap between, by none: it times out and is asked again.
		dirHostEvent(isDaemon, "locked")
		serveDirectoryLocked(stop, w, version)
		dirHostEvent(isDaemon, "unlocked")
		unlockDirHost(lock)
	}
}

// serveDirectoryLocked runs the machine channel — a machine-mode Agent, see
// machineagent.go — for as long as this process should be the one serving it:
// until stop closes, every owner is revoked, or (for a session-embedded host) a
// daemon appears to take over. The Agent owns its relay reconnects and backoff.
func serveDirectoryLocked(stop <-chan struct{}, w *hostWait, version string) {
	isDaemon := w.isDaemon
	// Snapshot the owner set BEFORE minting the channel's key, and refuse to
	// serve without a baseline. A revoked device can't do a NEW handshake
	// (handleOwnerInit re-checks IsOwner), but one that already handshook keeps
	// a working wrapped key for the life of this agent — and the daemon never
	// exits — so the re-key-on-change check below is what bounds that window.
	// A blank baseline (a transient read error) must not silently disable it,
	// so treat a failed load as "retry" rather than serving unprotected. The
	// outer loop only reaches here after its own successful load, so this is
	// rarely hit.
	of0, err := loadOwners()
	if noOwners(of0, err) {
		_ = sleepOrStop(stop, dirHostRetry)
		return
	}
	startFP := effectiveOwnersFingerprint(of0)
	agent, err := NewAgentWith(version, AgentOptions{Machine: true, DaemonHost: isDaemon})
	if err != nil {
		_ = sleepOrStop(stop, dirHostRetry)
		return
	}
	inner := make(chan struct{})
	done := make(chan struct{})
	dirHostEvent(isDaemon, "open")
	go func() {
		defer close(done)
		_ = agent.RunMachine(inner)
	}()
	// Closed before this returns, so before the caller lets the lock go:
	// RunMachine returns only once its connection to the relay is closed
	// (serveConn sends the close frame and closes it on stop, and a dial in
	// flight is closed the same way when it lands), and nothing is sent on
	// a closed connection after.
	defer func() { close(inner); <-done; dirHostEvent(isDaemon, "closed") }()
	for {
		nudge := dirHostNudged()
		// Woken at once when the daemon starts (it nudges every session) or
		// owners are added; the timed recheck is only the fallback.
		if w.sleep(stop, nudge, dirHostOwnerRecheck) {
			return
		}
		// The daemon answers here now (started, or back after being down):
		// it serves the machine, this session no longer.
		if !isDaemon && daemonAnswers() {
			return
		}
		of, err := loadOwners()
		if noOwners(of, err) {
			return // every owner revoked — stop hosting and release the lock
		}
		if effectiveOwnersFingerprint(of) != startFP {
			return // owner set changed (add/revoke/self-revoke) — rebuild to re-key
		}
	}
}

// noOwners reports whether a loadOwners() result means there is no enrolled
// owner to serve — a read error, a missing store, or an empty list. The
// directory host never opens the channel for such a machine.
func noOwners(of *ownersFile, err error) bool {
	return err != nil || of == nil || len(of.Owners) == 0
}

// ownersFingerprint is a stable digest of the owner set that changes whenever an
// owner is added or revoked (order-independent). serveDirectoryLocked uses it to
// detect a change and re-key the machine channel; see there.
func ownersFingerprint(of *ownersFile) string {
	if of == nil {
		return ""
	}
	pubs := make([]string, 0, len(of.Owners))
	for _, o := range of.Owners {
		pubs = append(pubs, o.Pubkey)
	}
	sort.Strings(pubs)
	return strings.Join(pubs, "\n")
}

// effectiveOwnersFingerprint is ownersFingerprint of the owners that can
// connect PIN-free right now: owners.json less the devices that have
// self-revoked (revoked_owners.json). A self-revoke changes it as a revoke
// does. An unreadable tombstone store counts every enrolled owner as
// revoked — a change, so whatever compares it re-keys rather than trusts.
func effectiveOwnersFingerprint(of *ownersFile) string {
	if of == nil {
		return ""
	}
	rev, err := loadRevoked()
	if err != nil {
		return "unreadable revoked_owners.json"
	}
	kept := &ownersFile{}
	for _, o := range of.Owners {
		if !rev[o.Pubkey] {
			kept.Owners = append(kept.Owners, o)
		}
	}
	return ownersFingerprint(kept)
}

// RekeyResult is what RekeySessions did with each open session of this user.
// Each session is in it as it was before (its old PIN, to tell the new one
// from).
type RekeyResult struct {
	// Restarted: signed out now, restarting in place under a new session
	// key and a new PIN.
	Restarted []session.Active
	// Current: signed out already, by a revoke a moment before this one
	// (its revisions are the current ones).
	Current []session.Active
	// Unreached: did not answer, or did not confirm. Still under its key
	// and PIN; `reminal restart` finishes it.
	Unreached []session.Active
	// UnreachedWhy pairs with Unreached (same order): the last error or
	// reply for each, so the caller can say why. Never a PIN — a control
	// reply and a connect error carry none.
	UnreachedWhy []string
	// Ended: its process was gone and no successor took its place within the
	// budget, its record gone too — it ended during the sign-out, so there is
	// nothing to sign out. Reported in its own words, not as still holding a
	// key and PIN.
	Ended []session.Active
}

// RekeySessions signs every open session of this user out after a revoke
// (`reminal owners revoke`, a self-revoke): each is sent "rekey", and
// restarts in place under a new session key and a new PIN when a revoke
// revision is higher than when it began (revision.go). Run as the person
// whose sessions they are: their home holds the session records and the
// sockets (under sudo, `reminal owners revoke` runs it in a child as that
// person, never as root).
//
// A session from a reminal before the revisions decides by file times and
// may answer "ok unchanged": it is then sent "repin", which restarts it the
// same way, so it is signed out either way. Best-effort, a short cap per
// session.
func RekeySessions() RekeyResult {
	var res RekeyResult
	recs, err := session.ReadAllActive()
	if err != nil {
		return res
	}
	// Every session at once (at most rekeyAtOnce in flight), under one shared
	// budget (deadline), so a machine with many sessions is done well inside
	// the caller's limit. Reported in the records' order.
	kind := make([]int, len(recs)) // 0 skipped, 1 restarted, 2 current, 3 unreached, 4 ended
	why := make([]string, len(recs))
	deadline := time.Now().Add(rekeyConfirmWithin.Load())
	var wg sync.WaitGroup
	slots := make(chan struct{}, rekeyAtOnce)
	for i, r := range recs {
		if r.PID <= 0 {
			continue
		}
		wg.Add(1)
		go func(i int, rec session.Active) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			for {
				reply, err := sendControlToDeadline(rec.PID, "rekey", 2*time.Second)
				if err == nil && reply == "unchanged" {
					reply, err = sendControlToDeadline(rec.PID, "repin", 2*time.Second)
				}
				switch {
				case err == nil && (reply == "" || reply == "restarting"):
					kind[i] = 1 // signed out now, restarting under a new key and PIN
					return
				case err == nil && reply == "current":
					kind[i] = 2 // signed out already (a revoke a moment ago, or it self-rekeyed)
					return
				}
				// Not confirmed: keep why, for the caller to show. A control
				// reply and a connect error carry no PIN.
				if err != nil {
					why[i] = err.Error()
				} else {
					why[i] = "unexpected reply " + reply
				}
				// Its process gone: it may be mid a restart with its successor
				// under a new pid about to be written (a Windows restart is a
				// new process). Peek the record by id — a read that removes
				// nothing, so polling cannot delete a fresh successor record —
				// and follow a live successor. A read that removed a dead
				// record here would drop a live session from `reminal list`.
				if !rec.Alive() {
					if cur, ok := session.PeekActiveByID(rec.ID); ok && cur.PID != rec.PID && cur.Alive() {
						rec = *cur // the successor: try it
						continue
					}
				}
				if time.Now().After(deadline) {
					// Over the budget. Its process gone and its record gone too
					// means it ended during the sign-out — nothing to sign out;
					// otherwise it is still listed but could not be reached.
					if !rec.Alive() {
						if _, ok := session.PeekActiveByID(rec.ID); !ok {
							kind[i] = 4 // ended
							return
						}
					}
					kind[i] = 3 // could not confirm it re-keyed within the budget
					return
				}
				time.Sleep(rekeyRetryEvery.Load())
			}
		}(i, r)
	}
	wg.Wait()
	for i, r := range recs {
		switch kind[i] {
		case 1:
			res.Restarted = append(res.Restarted, r)
		case 2:
			res.Current = append(res.Current, r)
		case 3:
			res.Unreached = append(res.Unreached, r)
			res.UnreachedWhy = append(res.UnreachedWhy, why[i])
		case 4:
			res.Ended = append(res.Ended, r)
		}
	}
	return res
}

// rekeyAtOnce is how many sessions RekeySessions asks at the same time (as
// many as ReadAllActive asks for PINs).
const rekeyAtOnce = session.AskAtOnce

// rekeyConfirmWithin is how long RekeySessions keeps trying a session that did
// not answer or confirm at once — one mid a hot restart, its control socket
// briefly down — before reporting it unreached. Comfortably covers the
// re-exec settle plus the session's own re-key restart, and stays well inside
// the caller's time limit. rekeyRetryEvery is the pause between tries.
// Atomic so a test can shorten them: a sign-out a self-revoke started in the
// background (not waited for) can still be reading them when another test
// sets its own, and a plain variable raced there.
var rekeyConfirmWithin, rekeyRetryEvery atomicDuration

func init() {
	rekeyConfirmWithin.Store(8 * time.Second)
	rekeyRetryEvery.Store(300 * time.Millisecond)
}

// atomicDuration is a time.Duration read and set from any goroutine.
type atomicDuration struct{ n atomic.Int64 }

func (d *atomicDuration) Load() time.Duration   { return time.Duration(d.n.Load()) }
func (d *atomicDuration) Store(v time.Duration) { d.n.Store(int64(v)) }

// tokenBucket is a leaky-bucket limiter: burst up to max, refilling perSec.
type tokenBucket struct {
	mu     sync.Mutex
	tokens float64
	max    float64
	perSec float64
	last   time.Time
	// owed is how many callers have been told a time to come back that has
	// not come yet: each one refused is given the next free time, after
	// those already told one, not all the same one (twenty told "62 ms" all
	// came back at once, one was taken, and the rest were refused again,
	// until even the busy allowance ran out). It falls as the tokens they
	// were promised come in, and is never more than max.
	owed float64
}

func newTokenBucket(max, perSec float64) *tokenBucket {
	return &tokenBucket{tokens: max, max: max, perSec: perSec, last: time.Now()}
}

// allow is take for a caller that is not told when to come back: one it
// refuses is owed nothing.
func (tb *tokenBucket) allow(now time.Time) bool {
	ok, _ := tb.take1(now, false)
	return ok
}

// take is allow, and when it refuses, how long until a token is back for
// this caller: what a caller over the allowance is told to wait (retry_ms),
// so it comes back when it will be answered rather than timing out on a
// silence. Callers refused together are told times one token apart, in
// the order they asked.
func (tb *tokenBucket) take(now time.Time) (bool, time.Duration) {
	return tb.take1(now, true)
}

func (tb *tokenBucket) take1(now time.Time, owe bool) (bool, time.Duration) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	came := now.Sub(tb.last).Seconds() * tb.perSec
	tb.tokens += came
	if tb.tokens > tb.max {
		tb.tokens = tb.max
	}
	tb.owed = max(0, tb.owed-came)
	tb.last = now
	if tb.tokens < 1 {
		if tb.perSec <= 0 {
			return false, dirBusyMaxWait // never refills: asked the longest wait
		}
		wait := min(time.Duration(math.Ceil((1-tb.tokens+tb.owed)/tb.perSec*1000))*time.Millisecond, dirBusyMaxWait)
		// No more owed than the bucket holds: a caller that asks again
		// without waiting is refused each time, and each refusal would push
		// everyone else's time further out (up to dirBusyMaxWait). Past
		// max owed, a refused caller is told the last time given.
		if owe && wait < dirBusyMaxWait && tb.owed < tb.max {
			tb.owed++
		}
		return false, wait
	}
	tb.tokens--
	return true, 0
}

// refund puts a token back, for work that turned out to be an owner's own —
// see refundOwnerHandshake.
func (tb *tokenBucket) refund() {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if tb.tokens < tb.max {
		tb.tokens++
	}
}

// applyLocalOpen answers a query that named one exposed port: its public link
// and the PIN its gate asks for. Ports only — a shell session's PIN stays out of
// the directory channel, which is the promise protocol.DirSession makes.
//
// A --public tunnel has no gate: its link alone. Its PIN opens nothing, and
// on the link (the viewer puts it in the fragment for the gate) it would
// stay in the forwarded app's own address, for its page to read.
func applyLocalOpen(resp *protocol.DirResponse, sessionID string) {
	if resp == nil {
		return
	}
	id := strings.ToUpper(strings.TrimSpace(sessionID))
	all, err := session.ReadAllActive()
	if err != nil {
		resp.OpenError = "cannot read the session registry"
		return
	}
	for _, a := range all {
		if a.ID != id {
			continue
		}
		if !a.IsPort() {
			resp.OpenError = "session " + id + " is not an exposed port"
			return
		}
		if a.OpenURL == "" {
			resp.OpenError = "session " + id + " has no public link"
			return
		}
		resp.OpenURL = a.OpenURL
		if !a.Public {
			resp.OpenPIN = a.PIN
		}
		return
	}
	resp.OpenError = "no session " + id + " on this machine"
}

func killLocalSession(id string) error {
	id = strings.ToUpper(strings.TrimSpace(id))
	all, err := session.ReadAllActive()
	if err != nil {
		return err
	}
	for _, a := range all {
		if a.ID != id {
			continue
		}
		pid := a.PID
		session.LogSent(a.ID, pid, "terminate", "asked to end it from one of its owner's devices")
		if err := proc.Terminate(pid); err != nil {
			if errors.Is(err, proc.ErrGone) {
				_ = session.ClearActive(a.ID) // already gone
				return nil
			}
			return fmt.Errorf("terminate %d: %w", pid, err)
		}
		// Drop the registry entry immediately so `reminal list` and the Machines
		// panel stop showing it the moment the kill is acknowledged — not after
		// the process finishes dying (which left a killed session lingering in
		// the list until the next refresh). The goroutine below still escalates
		// to SIGKILL if the shell ignores SIGTERM.
		_ = session.ClearActive(a.ID)
		_ = session.ClearRestore(a.ID) // killed on purpose: never to be restored
		forgetting.Add(1)
		kill := func(p int) error {
			session.LogSent(a.ID, p, "kill", "still running 3 s after it was told to end")
			return proc.Kill(p)
		}
		go func() { defer forgetting.Done(); forgetWhenGone(a.ID, pid, proc.Alive, kill, 3*time.Second) }()
		return nil
	}
	// Asleep: nothing is running to stop; ending it is forgetting it.
	if session.IsAsleep(id) {
		return ForgetSleeper(id)
	}
	return fmt.Errorf("session not found")
}

// forgetting counts the forgetWhenGone calls still running: they outlive the
// kill that started them (up to a few seconds), and a test waits for them
// before its home is removed, as they still write there (the record's lock).
var forgetting sync.WaitGroup

// forgetWhenGone waits for a session's agent, sent SIGTERM, to be gone, kills
// it if it is still there after grace, and then forgets its restore record
// again. The agent goes on saving it until it is gone (a save tick in the
// moments it takes to die), and a record written back then brought a session
// killed on purpose back at the next login.
func forgetWhenGone(id string, pid int, alive func(int) bool, kill func(int) error, grace time.Duration) {
	defer func() { _ = session.ClearRestore(id) }()
	deadline := time.Now().Add(grace)
	for alive(pid) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if !alive(pid) {
		return
	}
	_ = kill(pid)
	for i := 0; i < 20 && alive(pid); i++ {
		time.Sleep(100 * time.Millisecond)
	}
}

// renameLocalSession finds a live shell session by id and asks its agent to
// rename itself via the control socket.
func renameLocalSession(id, name string) error {
	id = strings.ToUpper(strings.TrimSpace(id))
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("name is empty")
	}
	all, err := session.ReadAllActive()
	if err != nil {
		return err
	}
	for _, a := range all {
		if a.ID == id {
			if a.IsPort() {
				return fmt.Errorf("can't rename a port forward")
			}
			_, err := sendControlTo(a.PID, "rename "+name)
			return err
		}
	}
	return fmt.Errorf("session not found")
}

// localSessions projects the local session registry to the wire DTO, dropping
// the PIN (owners reach sessions without it) and anything sensitive.
// LocalDirectory returns THIS machine's directory response — hostname + live
// sessions — read straight from the local registry, with no relay round-trip
// and no ownership handshake. `reminal machines` uses it for the machine it's
// running on: you always own the machine you're sitting at, so it should show up
// instantly and never depend on being enrolled as an owner of yourself.
func LocalDirectory() protocol.DirResponse {
	resp := protocol.DirResponse{Sessions: localDirSessions()}
	if host, err := os.Hostname(); err == nil {
		resp.Hostname = host
	}
	fillBattery(&resp)
	// The machine's vitals, from the same sampler the Host panel reads, so a
	// card on the homepage and the panel never disagree about a machine.
	// Version and update are the caller's to add: this path does not know
	// which binary is answering.
	stats := gatherHostInfo().MachineStats
	resp.Stats = &stats
	return resp
}

// fillBattery attaches this machine's power state to a directory reply, and
// leaves every field zero on a machine that has no battery. Shared by the
// local path above and the remote one an owner queries, so the two can't drift.
func fillBattery(resp *protocol.DirResponse) {
	b := CurrentBattery()
	if b == nil || b.Pct == nil {
		return
	}
	pct := *b.Pct
	resp.BatteryPct = &pct
	resp.BatteryState = b.State
	resp.BatteryMins = b.Mins
}

// localDirSessions is the shared projection used by both the directory host (for
// remote owners) and LocalDirectory (for the local CLI).
func localDirSessions() []protocol.DirSession {
	all, err := session.ReadAllActive()
	if err != nil {
		return nil
	}
	now := time.Now()
	out := make([]protocol.DirSession, 0, len(all))
	for _, a := range all {
		ds := protocol.DirSession{
			ID:       a.ID,
			Name:     a.Name,
			Cwd:      a.Cwd,
			Title:    a.Title,
			Kind:     a.Kind,
			Port:     a.Port,
			Headless: a.Headless,
			Viewers:  a.Viewers,
			Attn:     a.Attn,
			Fg:       a.Fg,
			Shells:   a.Shells,
			Agents:   a.Agents,
			Other:    a.Other,
		}
		if s := session.CleanScheduled(a.Scheduled); s != nil {
			ds.Scheduled = s.Count
			if !s.At.IsZero() {
				ds.ScheduledAt = s.At.Unix()
			}
			if !s.Next.IsZero() {
				ds.ScheduledNext = s.Next.Unix()
			}
		}
		if !a.FgSince.IsZero() {
			ds.FgSince = a.FgSince.Unix()
		}
		if a.Attn == "limited" && !a.ResetsAt.IsZero() {
			ds.ResetsAt = a.ResetsAt.Unix()
		}
		if la := a.LastActive(); !la.IsZero() {
			if secs := int64(now.Sub(la).Seconds()); secs > 0 {
				ds.IdleSecs = secs
			}
		}
		out = append(out, ds)
	}
	// The sessions asleep, after the running ones: still this machine's, woken
	// from here (sleep.go).
	out = append(out, sleeperDirSessions()...)
	return out
}

func stopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

// sleepOrStop waits for d or until stop fires; returns true if stop fired.
func sleepOrStop(stop <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-stop:
		return true
	case <-t.C:
		return false
	}
}

// Tuning for a session serving the directory while the machine's daemon is
// not answering, and for the word that wakes a host.
const (
	// dirHostAliveTimeout bounds one "are you there?" to the daemon (a ping
	// on its notes socket). The daemon answers that from a goroutine of its
	// own, so a second is plenty for one that is working.
	dirHostAliveTimeout = time.Second
	// dirHostDownGrace is how long the daemon must have failed to answer,
	// on a machine that has one (its service installed, or its pid alive),
	// before a session tries to serve the machine (it can once the daemon
	// is not running and so does not hold the lock): a daemon starting,
	// restarting or re-exec'ing for an upgrade is quiet for a moment, and a
	// session must not take the channel during that.
	dirHostDownGrace = 8 * time.Second
	// dirHostNudgeGap is the least time between two checks a nudge
	// causes: a flood of nudges costs at most one owners read each gap.
	dirHostNudgeGap = time.Second
	// dirHostServiceStartWait is how long `reminal add owner` gives the
	// daemon it has just installed or started to answer, before saying the
	// service isn't running.
	dirHostServiceStartWait = 3 * time.Second
	// dirHostAliveCache is how long one answer to "does the daemon answer?"
	// is kept (daemonAnswers).
	dirHostAliveCache = 1500 * time.Millisecond
)

// daemonAnswers reports whether this machine's daemon is running in the one
// sense the directory host trusts: it answered a ping on its notes socket
// within dirHostAliveTimeout. A pid file proves nothing here: a pid since
// taken by another program has one too, and the CLI and doctor would call a
// stuck daemon running. (A session still cannot serve over a daemon that is
// alive but stuck: that one keeps the lock; see runDirectoryHost.) Every
// daemon build answers "ping", so a session never takes the channel from an
// older daemon either.
//
// The answer is kept for dirHostAliveCache, in this one place: every answer
// a session's directory gives (ServiceNotRunning) and each standing-by
// session's poll ask it, and a hung daemon makes each ask take the whole
// timeout. Callers at the same moment wait for the one ask under way. A nudge
// forgets it, so a host woken to look again asks afresh.
func daemonAnswers() bool {
	if f := daemonAnswersFor.Load(); f != nil {
		return (*f)()
	}
	daemonAnswerMu.Lock()
	defer daemonAnswerMu.Unlock()
	if !daemonAnswerAt.IsZero() && time.Since(daemonAnswerAt) < dirHostAliveCache {
		return daemonAnswerWas
	}
	daemonAnswerWas = pingDaemon()
	daemonAnswerAt = time.Now()
	return daemonAnswerWas
}

// pingDaemon asks the daemon once: a ping on its notes socket, answered
// within dirHostAliveTimeout.
func pingDaemon() bool {
	if f := daemonPingFor.Load(); f != nil {
		return (*f)()
	}
	r, err := notesRoundTripWithin(notesReq{Cmd: "ping"}, dirHostAliveTimeout)
	return err == nil && r.OK
}

// forgetDaemonAnswer drops the kept answer: the next daemonAnswers asks.
func forgetDaemonAnswer() {
	daemonAnswerMu.Lock()
	daemonAnswerAt = time.Time{}
	daemonAnswerMu.Unlock()
}

var (
	daemonAnswerMu  sync.Mutex
	daemonAnswerAt  time.Time
	daemonAnswerWas bool
)

// serviceInstalledHere is DaemonServiceInstalled.
func serviceInstalledHere() bool {
	if f := serviceInstalledFor.Load(); f != nil {
		return (*f)()
	}
	return DaemonServiceInstalled()
}

// What a test says about this machine in place of asking it: atomic, as a
// host a test stopped may still be answering a query.
var (
	daemonAnswersFor    atomic.Pointer[func() bool]
	daemonPingFor       atomic.Pointer[func() bool]
	serviceInstalledFor atomic.Pointer[func() bool]
	dirHostEventFor     atomic.Pointer[func(host, event string)]
)

// dirHostEvent tells a test what a host did: "locked", "open" (its channel to
// the relay about to be made), "closed" (that channel and every handler on it
// done), "unlocked", "recheck" (a check a wake caused).
func dirHostEvent(isDaemon bool, event string) {
	if f := dirHostEventFor.Load(); f != nil {
		host := "session"
		if isDaemon {
			host = "daemon"
		}
		(*f)(host, event)
	}
}

// The nudge: a word, with no data, that this process's directory host should
// look again now (owners were added; the daemon has started). Each wait takes
// the current channel before it starts; a nudge closes it and puts a new one
// in its place, so every host waiting in this process wakes, and a nudge that
// comes while a host is busy is seen by its next wait. What it can cause is
// only what the timed recheck does anyway, a re-read of owners.json and of
// whether the daemon answers, and no more than once each dirHostNudgeGap.
var (
	dirHostNudgeMu sync.Mutex
	dirHostNudgeCh = make(chan struct{})
)

// NudgeDirectoryHost wakes this process's directory host (control verb
// "dirhost" in a session, {"cmd":"dirhost"} on the daemon's notes socket).
func NudgeDirectoryHost() {
	forgetDaemonAnswer() // looked at afresh, not from a kept answer
	dirHostNudgeMu.Lock()
	close(dirHostNudgeCh)
	dirHostNudgeCh = make(chan struct{})
	dirHostNudgeMu.Unlock()
}

func dirHostNudged() <-chan struct{} {
	dirHostNudgeMu.Lock()
	defer dirHostNudgeMu.Unlock()
	return dirHostNudgeCh
}

// hostWait is one host's waiting: woken by stop, its timer, or a nudge, and
// by nudges no more than once each dirHostNudgeGap.
type hostWait struct {
	isDaemon  bool
	lastNudge time.Time
}

// sleep waits d, or until a nudge (taken before the host's checks: see
// dirHostNudged); true when stop closed.
func (w *hostWait) sleep(stop <-chan struct{}, nudge <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-stop:
		return true
	case <-t.C:
		return false
	case <-nudge:
	}
	// Coalesce: a nudge within the gap of the last one waits out the gap
	// (every nudge in it is covered by the one check after).
	if gap := dirHostNudgeGap - time.Since(w.lastNudge); gap > 0 {
		g := time.NewTimer(gap)
		defer g.Stop()
		select {
		case <-stop:
			return true
		case <-t.C:
		case <-g.C:
		}
	}
	w.lastNudge = time.Now()
	dirHostEvent(w.isDaemon, "recheck")
	return false
}

// TellDirectoryHosts tells this machine's directory hosts to look again now,
// every running session of the person's and the daemon, and reports whether
// the reminal service is installed but not answering once it has had
// dirHostServiceStartWait to start. Run by `reminal add owner` once the owner
// is written, so a machine's first owner sees it listed, named and online at
// once rather than at the next minute's recheck. As root (sudo), the asking
// is done by a child running as the person (SUDO_USER), never by root in
// their home; with no such person, nobody is told (each host's own recheck
// still finds the owner). Best-effort and short.
//
// waiting is called if it has to wait for the service (ServiceStillDown). As
// root it is the child that waits, and says so itself on this terminal.
func TellDirectoryHosts(waiting func()) (serviceDown bool) {
	if os.Geteuid() == 0 {
		return tellDirectoryHostsAsUser()
	}
	return TellDirectoryHostsHere(waiting)
}

// TellDirectoryHostsHere is TellDirectoryHosts in this process, as this user
// (`reminal daemon --nudge`, which the sudo case runs as the person).
func TellDirectoryHostsHere(waiting func()) (serviceDown bool) {
	tellSessionsDirHost()
	_, _ = notesRoundTripWithin(notesReq{Cmd: "dirhost"}, dirHostAliveTimeout)
	return ServiceStillDown(dirHostServiceStartWait, waiting)
}

// tellSessionsDirHost nudges every running session's directory host, with
// the bare control verb "dirhost".
func tellSessionsDirHost() {
	recs, err := session.ReadAllActive()
	if err != nil {
		return
	}
	for _, r := range recs {
		if r.PID > 0 {
			_, _ = sendControlToDeadline(r.PID, "dirhost", time.Second)
		}
	}
}

// tellSessionsWhenAnswering is the daemon's word to the sessions as it
// starts, sent once its notes socket answers (so a session that wakes to it
// finds the daemon answering, and hands the directory over).
func tellSessionsWhenAnswering(stop <-chan struct{}) {
	deadline := time.Now().Add(30 * time.Second)
	for !daemonAnswers() {
		if time.Now().After(deadline) || sleepOrStop(stop, 200*time.Millisecond) {
			return
		}
	}
	tellSessionsDirHost()
}

// ServiceDownNote is what this machine says, on the command line, when its
// reminal service is installed but not running.
const ServiceDownNote = "this machine's reminal service isn't running, so its owners see it offline whenever no reminal session is open here"

// ServiceNotRunning reports whether this machine's reminal service is
// installed but its daemon is not answering. As root it says false: root's
// home is not where the person's daemon answers (`reminal daemon --nudge`
// asks as the person).
func ServiceNotRunning() bool {
	if os.Geteuid() == 0 {
		return false
	}
	return serviceInstalledHere() && !daemonAnswers()
}

// ServiceStillDown is ServiceNotRunning once the daemon has had up to d to
// answer. waiting, if set, is called once if it has to wait, so the person is
// told why the command pauses.
func ServiceStillDown(d time.Duration, waiting func()) bool {
	deadline := time.Now().Add(d)
	told := false
	for {
		forgetDaemonAnswer() // each look asks the daemon, not a kept answer
		if !ServiceNotRunning() {
			return false
		}
		if !time.Now().Before(deadline) {
			return true
		}
		if !told && waiting != nil {
			told = true
			waiting()
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// ServiceWaitNote is what `reminal add owner` says while it waits for the
// reminal service it has just installed or started.
const ServiceWaitNote = "Waiting up to 3 seconds for this machine's reminal service to start…"
