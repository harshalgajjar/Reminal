// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"reminal/internal/session"
)

// isolateShortHome is isolateHome with a short path, for a test that makes a
// session's control socket in it: macOS caps a unix socket path at 104
// bytes, and t.TempDir() embeds the test's name.
func isolateShortHome(t *testing.T) string {
	t.Helper()
	isolateHome(t)
	home, err := os.MkdirTemp("", "rd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv("REMINAL_OWNERS_DIR", filepath.Join(home, "etc"))
	return home
}

// startDirHost runs a directory host and returns what stops it; stopping
// waits for it to have returned. It is stopped when the test ends too, before
// the cleanups that put package state back.
func startDirHost(t *testing.T, isDaemon bool) (stop func()) {
	t.Helper()
	ch := make(chan struct{})
	done := make(chan struct{})
	go func() { defer close(done); runDirectoryHost(ch, isDaemon, "test") }()
	var once sync.Once
	stop = func() { once.Do(func() { close(ch); <-done }) }
	t.Cleanup(stop)
	return stop
}

// seem says what this machine looks like to the directory host for the
// test: whether its service is installed, and whether its daemon answers.
// The returned funcs change that while the test runs.
func seem(t *testing.T, installed, answers bool) (setInstalled, setAnswers func(bool)) {
	t.Helper()
	var mu sync.Mutex
	inst, ans := installed, answers
	fi := func() bool { mu.Lock(); defer mu.Unlock(); return inst }
	fa := func() bool { mu.Lock(); defer mu.Unlock(); return ans }
	wasI := serviceInstalledFor.Swap(&fi)
	wasA := daemonAnswersFor.Swap(&fa)
	t.Cleanup(func() { serviceInstalledFor.Store(wasI); daemonAnswersFor.Store(wasA) })
	return func(v bool) { mu.Lock(); inst = v; mu.Unlock() },
		func(v bool) { mu.Lock(); ans = v; mu.Unlock() }
}

// events records what the directory hosts in this process did, in order.
type events struct {
	mu  sync.Mutex
	evs []string // "session:open", "daemon:locked", …
}

func recordEvents(t *testing.T) *events {
	t.Helper()
	e := &events{}
	f := func(host, ev string) { e.mu.Lock(); e.evs = append(e.evs, host+":"+ev); e.mu.Unlock() }
	was := dirHostEventFor.Swap(&f)
	t.Cleanup(func() { dirHostEventFor.Store(was) })
	return e
}

func (e *events) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.evs...)
}

func (e *events) count(ev string) int {
	n := 0
	for _, x := range e.list() {
		if x == ev {
			n++
		}
	}
	return n
}

// waitFor waits up to d for ev to have been recorded.
func (e *events) waitFor(t *testing.T, ev string, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for e.count(ev) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("no %s within %s; events: %v", ev, d, e.list())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// checkHandOver holds the hand-over order to account: each host makes its
// channel only while it holds the lock (locked, open, closed, unlocked, in
// that order); at most one host's channel is open at any moment, the next one
// opening only after the last one closed; and every answer comes from the
// host whose channel is the open one.
func (e *events) checkHandOver(t *testing.T) {
	t.Helper()
	evs := e.list()
	state := map[string]string{} // host → its last lock/channel event
	openHost := ""
	next := map[string]string{"locked": "unlocked", "open": "locked", "closed": "open", "unlocked": "closed"}
	for i, x := range evs {
		host, ev, _ := strings.Cut(x, ":")
		switch ev {
		case "locked", "open", "closed", "unlocked":
			// A host may also let the lock go without having opened (no
			// owners after all, or no agent made).
			if want := next[ev]; state[host] != want && !(ev == "locked" && state[host] == "") && !(ev == "unlocked" && state[host] == "locked") {
				t.Fatalf("event %d %s after %q, not after %q: %v", i, x, state[host], want, evs)
			}
			state[host] = ev
		}
		switch ev {
		case "locked":
			for h, s := range state {
				if h != host && (s == "locked" || s == "open" || s == "closed") {
					t.Fatalf("event %d: %s took the lock while %s held it (%s): %v", i, host, h, s, evs)
				}
			}
		case "open":
			if openHost != "" {
				t.Fatalf("event %d: %s opened its channel while %s's was open: %v", i, host, openHost, evs)
			}
			openHost = host
		case "closed":
			openHost = ""
		case "answered":
			// In the gap (no channel open) a handler that read its query
			// before its channel closed may still get here; what it sends
			// goes nowhere, the connection being closed. While another
			// host's channel is open, no answer from this one.
			if openHost != "" && openHost != host {
				t.Fatalf("event %d: %s answered while the open channel was %q's: %v", i, host, openHost, evs)
			}
		}
	}
}

// enrolSelf makes this test's device an owner of this test's machine.
func enrolSelf(t *testing.T) {
	t.Helper()
	id, err := MyOwnerID()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddOwner(id, "self"); err != nil {
		t.Fatal(err)
	}
}

// querier asks the directory over and over until stopped, as an owner's
// viewer does, and keeps what each ask got.
type querier struct {
	mu   sync.Mutex
	got  []string // "ok" or "err: …"
	stop chan struct{}
	done chan struct{}
}

func startQuerier(t *testing.T) *querier {
	t.Helper()
	machinePub, err := MachinePub()
	if err != nil {
		t.Fatal(err)
	}
	q := &querier{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(q.done)
		for {
			select {
			case <-q.stop:
				return
			default:
			}
			_, err := QueryDirectory(machinePub, 2*time.Second)
			q.mu.Lock()
			if err == nil {
				q.got = append(q.got, "ok")
			} else {
				q.got = append(q.got, "err: "+err.Error())
			}
			q.mu.Unlock()
			time.Sleep(50 * time.Millisecond)
		}
	}()
	t.Cleanup(q.end)
	return q
}

func (q *querier) end() {
	select {
	case <-q.stop:
	default:
		close(q.stop)
	}
	<-q.done
}

func (q *querier) oks() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, g := range q.got {
		if g == "ok" {
			n++
		}
	}
	return n
}

// A machine's first owner is answered at once, not at the next owner
// recheck (a minute): `reminal add owner` wakes the waiting host, here
// through what the daemon's notes socket does with {"cmd":"dirhost"}.
// Fails without the change: the host sleeps out its minute.
func TestAFirstOwnerIsServedAtOnce(t *testing.T) {
	isolateHome(t)
	startTestRelay(t)
	machinePub, err := MachinePub()
	if err != nil {
		t.Fatal(err)
	}
	startDirHost(t, true)
	time.Sleep(300 * time.Millisecond) // the host has found no owners, and waits

	enrolSelf(t)
	if r := (&notesDaemon{}).dispatch(notesReq{Cmd: "dirhost"}); !r.OK {
		t.Fatalf("dirhost on the notes socket: %+v", r)
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		if _, qerr := QueryDirectory(machinePub, DirectoryTimeout); qerr == nil {
			return
		} else if time.Now().After(deadline) {
			t.Fatalf("the first owner was not answered within 8s of being added: %v", qerr)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// A session serves its machine while the machine's reminal service is
// installed but its daemon does not answer, once it has not answered for
// dirHostDownGrace (not before: a daemon restarting is quiet for a moment);
// and its answer says the service is down. Fails without the change: a
// session never served while the service was installed.
func TestASessionServesWhileTheServiceIsDown(t *testing.T) {
	isolateHome(t)
	startTestRelay(t)
	seem(t, true, false)
	enrolSelf(t)
	machinePub, err := MachinePub()
	if err != nil {
		t.Fatal(err)
	}
	ev := recordEvents(t)
	began := time.Now()
	startDirHost(t, false)

	ev.waitFor(t, "session:open", dirHostDownGrace+10*time.Second)
	if waited := time.Since(began); waited < dirHostDownGrace {
		t.Fatalf("the session served %s after the daemon went quiet, inside the %s grace", waited, dirHostDownGrace)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		r, qerr := QueryDirectory(machinePub, DirectoryTimeout)
		if qerr == nil {
			// As root the answer never says so (ServiceNotRunning is not
			// asked as root: the person's daemon does not answer in root's
			// home), so a run as root, a container's default, is not a fail.
			if !r.ServiceDown && os.Geteuid() != 0 {
				t.Fatal("served with the service down, and the answer does not say so")
			}
			if r.ServiceDown && os.Geteuid() == 0 {
				t.Fatal("served as root, and the answer says the service is down")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the session's channel never answered: %v", qerr)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// A daemon that answers is never served over, even with a pid file that
// says nothing and a service that is not installed: liveness is the daemon
// answering.
func TestASessionStandsByWhileTheDaemonAnswers(t *testing.T) {
	isolateHome(t)
	startTestRelay(t)
	seem(t, false, true)
	enrolSelf(t)
	ev := recordEvents(t)
	startDirHost(t, false)
	time.Sleep(2 * dirHostLockPoll)
	if n := ev.count("session:locked"); n != 0 {
		t.Fatalf("a session took the directory while the daemon answered: %v", ev.list())
	}
}

// Session to daemon: a session serving while no daemon answers; the daemon
// starts, answers, and tells the sessions through their real control sockets
// (tellSessionsDirHost). The session closes its channel before it lets the
// lock go; the daemon opens its own only once it holds the lock; an owner
// asking all along gets one host's answer or, in the gap, a timeout it asks
// again after, never two. Fails without the change: the session held the
// channel until its next minute's recheck (and there was no word to send).
func TestTheDirectoryIsHandedFromASessionToADaemon(t *testing.T) {
	isolateShortHome(t)
	startTestRelay(t)
	_, setAnswers := seem(t, false, false)
	enrolSelf(t)
	ev := recordEvents(t)

	// The session's control socket, as a session has, and its record.
	a := &Agent{}
	t.Cleanup(a.listenControl())
	if err := session.WriteActive(session.Active{ID: "ABCD2345", Name: "x", PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}

	startDirHost(t, false)
	ev.waitFor(t, "session:open", 10*time.Second)
	q := startQuerier(t)
	waitOKs(t, q, 1)

	startDirHost(t, true) // the daemon: stands by on the lock
	setAnswers(true)
	handed := time.Now()
	tellSessionsDirHost()
	ev.waitFor(t, "session:closed", 3*time.Second)
	ev.waitFor(t, "daemon:open", dirHostLockPoll+5*time.Second)
	if d := time.Since(handed); d > dirHostLockPoll+5*time.Second {
		t.Fatalf("hand-over took %s", d)
	}
	before := q.oks()
	waitOKs(t, q, before+1) // the daemon answers
	q.end()
	ev.checkHandOver(t)
}

// Daemon to session: the daemon stops while a session runs; the daemon closes
// its channel before it lets the lock go, and the session opens its own only
// once it holds the lock, with an owner asking all along.
func TestTheDirectoryIsHandedFromADaemonToASession(t *testing.T) {
	isolateHome(t)
	startTestRelay(t)
	_, setAnswers := seem(t, false, true)
	enrolSelf(t)
	ev := recordEvents(t)

	stopDaemon := startDirHost(t, true)
	ev.waitFor(t, "daemon:open", 10*time.Second)
	startDirHost(t, false) // stands by: the daemon answers
	q := startQuerier(t)
	waitOKs(t, q, 1)

	stopDaemon()
	setAnswers(false)
	ev.waitFor(t, "session:open", dirHostLockPoll+5*time.Second)
	before := q.oks()
	waitOKs(t, q, before+1) // the session answers
	q.end()
	ev.checkHandOver(t)
}

func waitOKs(t *testing.T, q *querier, n int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for q.oks() < n {
		if time.Now().After(deadline) {
			q.mu.Lock()
			got := append([]string(nil), q.got...)
			q.mu.Unlock()
			t.Fatalf("an owner's query was not answered (%d of %d): %v", q.oks(), n, got)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A flood of nudges (anyone who can reach the sockets can send one) makes the
// host look again at most once a dirHostNudgeGap, and never makes it close
// and re-make its channel while the owners stay the same.
func TestAFloodOfNudgesIsCoalesced(t *testing.T) {
	isolateHome(t)
	startTestRelay(t)
	enrolSelf(t)
	ev := recordEvents(t)
	startDirHost(t, true)
	ev.waitFor(t, "daemon:open", 10*time.Second)

	const flood = 2 * time.Second
	began := time.Now()
	for time.Since(began) < flood {
		NudgeDirectoryHost()
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(dirHostNudgeGap + 500*time.Millisecond)
	if n := ev.count("daemon:open"); n != 1 {
		t.Fatalf("the channel was made %d times under a flood of nudges: %v", n, ev.list())
	}
	if n, most := ev.count("daemon:recheck"), int(flood/dirHostNudgeGap)+3; n > most {
		t.Fatalf("%d checks for a %s flood, want at most %d", n, flood, most)
	}
	if ev.count("daemon:recheck") == 0 {
		t.Fatal("the nudges caused no check at all")
	}
}

// The control verb is the bare word: anything after it is not the verb, and
// does nothing.
func TestTheDirhostVerbCarriesNothing(t *testing.T) {
	isolateShortHome(t)
	a := &Agent{}
	t.Cleanup(a.listenControl())
	nudge := dirHostNudged()
	if _, err := sendControlToDeadline(os.Getpid(), "dirhost /etc/reminal/owners.json", time.Second); err == nil {
		t.Fatal("dirhost with data was taken")
	}
	select {
	case <-nudge:
		t.Fatal("dirhost with data nudged the host")
	default:
	}
	if _, err := sendControlToDeadline(os.Getpid(), "dirhost", time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case <-nudge:
	case <-time.After(time.Second):
		t.Fatal("dirhost did not nudge the host")
	}
}

// doctor says when the service is installed but its daemon does not answer.
func TestDoctorSaysTheServiceIsDown(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("doctor does not ask as root")
	}
	isolateHome(t)
	setInstalled, setAnswers := seem(t, true, false)
	if lvl, msg := checkBackgroundService(); lvl != levelWarn {
		t.Errorf("installed, not answering: %v %q, want a warning", lvl, msg)
	}
	setAnswers(true)
	if lvl, msg := checkBackgroundService(); lvl != levelOK || msg != "running" {
		t.Errorf("answering: %v %q, want running", lvl, msg)
	}
	setAnswers(false)
	setInstalled(false)
	if lvl, msg := checkBackgroundService(); lvl != levelOK {
		t.Errorf("not installed: %v %q, want ok", lvl, msg)
	}
}

// What a session's answer says: the service down only from a session, and
// only while the daemon does not answer.
func TestServiceNotRunning(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("not asked as root")
	}
	for _, c := range []struct{ installed, answers, want bool }{
		{true, false, true}, {true, true, false}, {false, false, false}, {false, true, false},
	} {
		t.Run(fmt.Sprint(c.installed, c.answers), func(t *testing.T) {
			seem(t, c.installed, c.answers)
			if got := ServiceNotRunning(); got != c.want {
				t.Errorf("installed %v, answers %v: ServiceNotRunning %v, want %v", c.installed, c.answers, got, c.want)
			}
		})
	}
}

// Many directory answers in a moment ask the daemon once: the answer to
// "does the daemon answer?" is kept for dirHostAliveCache, in one place
// (a hung daemon makes each ask take the whole timeout). A nudge forgets it.
func TestTheDaemonIsAskedOnceForManyAnswers(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("not asked as root")
	}
	var pings atomic.Int32
	ping := func() bool { pings.Add(1); return false }
	installed := func() bool { return true }
	wasP := daemonPingFor.Swap(&ping)
	wasI := serviceInstalledFor.Swap(&installed)
	wasA := daemonAnswersFor.Swap(nil)
	forgetDaemonAnswer()
	t.Cleanup(func() {
		daemonPingFor.Store(wasP)
		serviceInstalledFor.Store(wasI)
		daemonAnswersFor.Store(wasA)
		forgetDaemonAnswer()
	})

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !ServiceNotRunning() {
				t.Error("a daemon that does not answer counted as running")
			}
		}()
	}
	wg.Wait()
	if n := pings.Load(); n != 1 {
		t.Fatalf("50 answers in a moment asked the daemon %d times, want 1", n)
	}
	NudgeDirectoryHost()
	_ = ServiceNotRunning()
	if n := pings.Load(); n != 2 {
		t.Fatalf("after a nudge the daemon was asked %d times in all, want 2", n)
	}
}
