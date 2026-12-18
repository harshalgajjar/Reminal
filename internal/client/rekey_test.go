// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"reminal/internal/crypto"
	"reminal/internal/protocol"
	"reminal/internal/session"
)

// A revoke signs every open session out: a session restarts under a new key
// and a new PIN when a revoke revision is higher than when it began, and
// only then; decided by counters, never by file times.

func rekeyTestHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("REMINAL_OWNERS_DIR", t.TempDir())
}

func newOwner(t *testing.T) ed25519.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddOwner(ownerID(pub), "test"); err != nil {
		t.Fatal(err)
	}
	return pub
}

func TestOwnersFingerprintSeesEveryWayOut(t *testing.T) {
	rekeyTestHome(t)
	a, b := newOwner(t), newOwner(t)
	fp := func() string { of, _ := loadOwners(); return effectiveOwnersFingerprint(of) }
	before := fp()
	if before == "" || fp() != before {
		t.Fatal("no stable fingerprint of the owner set")
	}
	if err := RevokeSelf(a); err != nil {
		t.Fatal(err)
	}
	afterSelf := fp()
	if afterSelf == before {
		t.Fatal("a self-revoke left the owner set's fingerprint as it was: the machine channel would keep the device")
	}
	if _, _, err := RemoveOwner(ownerID(b)); err != nil {
		t.Fatal(err)
	}
	if fp() == afterSelf {
		t.Fatal("a revoke left the owner set's fingerprint as it was")
	}
}

// setTimesBack puts the owner stores' and revisions' times far in the past,
// as a clock behind, or a file system that keeps other times, would show
// them.
func setTimesBack(t *testing.T) {
	t.Helper()
	old := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	paths := []string{machineRevisionPath()}
	if p, err := ownersPath(); err == nil {
		paths = append(paths, p)
	}
	if p, err := userRevisionPath(); err == nil {
		paths = append(paths, p)
	}
	if p, err := revokedPath(); err == nil {
		paths = append(paths, p)
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A revoke after a session began is acted on whatever the files' times say;
// before it, nothing is due.
func TestARevokeIsDueWhateverTheClock(t *testing.T) {
	rekeyTestHome(t)
	d := newOwner(t)
	a := &Agent{revokedAt: revisionsNow()}
	if a.rekeyDue() {
		t.Fatal("a rekey is due with nothing revoked")
	}
	if _, _, err := RemoveOwner(ownerID(d)); err != nil {
		t.Fatal(err)
	}
	setTimesBack(t)
	if !a.rekeyDue() {
		t.Fatal("a revoke since the session began was missed (its files' times set back)")
	}
}

// A device added after a session began and revoked again leaves the owner
// set as it was, but had its chance to connect: the session must re-key.
func TestAnAddThenARevokeIsDue(t *testing.T) {
	rekeyTestHome(t)
	newOwner(t)
	a := &Agent{revokedAt: revisionsNow()}
	d := newOwner(t)
	if a.rekeyDue() {
		t.Fatal("adding an owner made a rekey due")
	}
	if _, _, err := RemoveOwner(ownerID(d)); err != nil {
		t.Fatal(err)
	}
	if !a.rekeyDue() {
		t.Fatal("an owner added and revoked since the session began went unnoticed")
	}
}

// A self-revoke (the person's revision) is due as well.
func TestASelfRevokeIsDue(t *testing.T) {
	rekeyTestHome(t)
	d := newOwner(t)
	a := &Agent{revokedAt: revisionsNow()}
	if err := RevokeSelf(d); err != nil {
		t.Fatal(err)
	}
	setTimesBack(t)
	if !a.rekeyDue() {
		t.Fatal("a self-revoke since the session began went unnoticed")
	}
}

func rekeyReply(t *testing.T, a *Agent) string {
	t.Helper()
	c1, c2 := net.Pipe()
	defer c1.Close()
	go a.handleControlConn(c2)
	if _, err := c1.Write([]byte("rekey\n")); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(c1).ReadString('\n')
	return line
}

// A burst of revokes restarts a session once: during its restart a rekey
// waits for the new process, and the new process (which records the
// revisions as they are then) has nothing more to do.
func TestABurstOfRevokesRestartsOnce(t *testing.T) {
	rekeyTestHome(t)
	d1, d2 := newOwner(t), newOwner(t)
	a := &Agent{revokedAt: revisionsNow()}
	for _, d := range []ed25519.PublicKey{d1, d2} {
		if _, _, err := RemoveOwner(ownerID(d)); err != nil {
			t.Fatal(err)
		}
	}
	a.rekeying.Store(true) // the first rekey's restart under way
	if got := rekeyReply(t, a); got != "ok restarting\n" {
		t.Fatalf("a second rekey during the restart: %q", got)
	}
	after := &Agent{revokedAt: revisionsNow()} // the restarted process
	if got := rekeyReply(t, after); got != "ok current\n" {
		t.Fatalf("a rekey after the restart: %q, want no second restart", got)
	}
	if after.rekeying.Load() {
		t.Fatal("a second restart was started")
	}
}

// shortRekeyTimings shortens RekeySessions' budget and its pause between
// tries for one test, and puts them back when it ends.
func shortRekeyTimings(t *testing.T, within, every time.Duration) {
	t.Helper()
	origWithin, origEvery := rekeyConfirmWithin.Load(), rekeyRetryEvery.Load()
	rekeyConfirmWithin.Store(within)
	rekeyRetryEvery.Store(every)
	t.Cleanup(func() { rekeyConfirmWithin.Store(origWithin); rekeyRetryEvery.Store(origEvery) })
}

// A sign-out started in the background and not waited for (a self-revoke's,
// handleDirRevokeSelf: go RekeySessions()) can still be trying a session
// when another test shortens the timings for itself. Its reads of the budget
// and of the pause between tries must not race that change: the race
// detector caught exactly this in a CI shard (a revoke-self test's sign-out
// still running under the next rekey test).
func TestRekeyTimingsChangeWhileASignOutRuns(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a stand-in process")
	}
	isolateShortHome(t)
	shortRekeyTimings(t, time.Second, 5*time.Millisecond)
	pid := rekeyStandIn(t) // alive, no socket: the sign-out keeps retrying it
	if err := session.WriteActive(session.Active{ID: "BGRACE01", PID: pid}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { RekeySessions(); close(done) }() // in the background, as a self-revoke starts it
	for i := 0; i < 20; i++ {
		time.Sleep(10 * time.Millisecond)
		shortRekeyTimings(t, time.Second, time.Duration(5+i%3)*time.Millisecond) // a test setting its own
	}
	<-done
}

// fakeControl serves a control socket at the pid's path that answers each
// verb from replies; what it returns lists the verbs it was sent.
func fakeControl(t *testing.T, pid int, replies map[string]string) func() string {
	t.Helper()
	return fakeControlAfter(t, pid, replies, "", 0)
}

// fakeControlAfter is fakeControl answering the verb slow only after delay.
func fakeControlAfter(t *testing.T, pid int, replies map[string]string, slow string, delay time.Duration) func() string {
	t.Helper()
	path, err := controlSockPath(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Skipf("no unix socket here: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	var got []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			verb := strings.TrimSpace(line)
			mu.Lock()
			got = append(got, verb)
			mu.Unlock()
			r, ok := replies[verb]
			if !ok {
				r = "error: unknown command"
			}
			go func(c net.Conn, wait bool) {
				if wait {
					time.Sleep(delay)
				}
				_, _ = c.Write([]byte(r + "\n"))
				c.Close()
			}(c, verb == slow)
		}
	}()
	return func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(got, ",") }
}

// rekeyStandIn starts a process that stays alive (a session's pid with no
// socket: one that does not answer).
func rekeyStandIn(t *testing.T) int {
	t.Helper()
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "REMINAL_TEST_STAND_IN=1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	return c.Process.Pid
}

// RekeySessions reports each session: one restarted; one from a reminal
// before the revisions (it answers "ok unchanged") is sent repin and so
// restarted too; one already signed out is "current"; one with no answer
// is reported, not left out.
func TestRekeySessionsReportsEverySession(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a stand-in process")
	}
	isolateShortHome(t)
	// A short retry budget so the unreachable stand-in is given up on quickly.
	shortRekeyTimings(t, time.Second, 50*time.Millisecond)
	old := rekeyStandIn(t)
	cur := rekeyStandIn(t)
	gone := rekeyStandIn(t)
	newer := os.Getpid()
	newerVerbs := fakeControl(t, newer, map[string]string{"rekey": "ok"})
	oldVerbs := fakeControl(t, old, map[string]string{"rekey": "ok unchanged", "repin": "ok"})
	fakeControl(t, cur, map[string]string{"rekey": "ok current"})
	for _, r := range []session.Active{
		{ID: "NEWER234", PID: newer},
		{ID: "OLDER234", PID: old},
		{ID: "CURRE234", PID: cur},
		{ID: "GONEX234", PID: gone},
	} {
		if err := session.WriteActive(r); err != nil {
			t.Fatal(err)
		}
	}
	res := RekeySessions()
	ids := func(rs []session.Active) string {
		var out []string
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return strings.Join(out, ",")
	}
	if got := ids(res.Restarted); !strings.Contains(got, "NEWER234") || !strings.Contains(got, "OLDER234") {
		t.Errorf("restarted %q, want NEWER234 and OLDER234", got)
	}
	if got := ids(res.Current); got != "CURRE234" {
		t.Errorf("current %q, want CURRE234", got)
	}
	if got := ids(res.Unreached); got != "GONEX234" {
		t.Errorf("unreached %q, want GONEX234 (reported, not left out)", got)
	}
	// Why it was unreached is kept, for the caller to show (no PIN in it).
	if len(res.UnreachedWhy) != 1 || res.UnreachedWhy[0] == "" {
		t.Errorf("unreached reason %q, want the last error kept", res.UnreachedWhy)
	}
	// Reading a record whose PIN cannot be opened asks its session for the
	// PIN first ("pin"), which is not part of the sign-out.
	if got := strings.TrimPrefix(oldVerbs(), "pin,"); got != "rekey,repin" {
		t.Errorf("an older session was sent %q, want rekey then repin", oldVerbs())
	}
	// Only rekey, never repin (a session on the revisions needs no repin); a
	// retry may send rekey more than once if the first did not answer in time.
	if got := strings.TrimPrefix(newerVerbs(), "pin,"); strings.Contains(got, "repin") || !strings.Contains(got, "rekey") {
		t.Errorf("a newer session was sent %q, want rekey(s) and no repin", newerVerbs())
	}
}

// After the re-key the old session key opens nothing: a frame sealed with
// the old key's frame keys does not open with the new ones, and a message
// encrypted with the old key is not taken in.
func TestTheOldKeyOpensNothingAfterARekey(t *testing.T) {
	oldKey, newKey := make([]byte, 32), make([]byte, 32)
	if _, err := rand.Read(oldKey); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(newKey); err != nil {
		t.Fatal(err)
	}
	kOld, err := crypto.NewFrameKeys(oldKey)
	if err != nil {
		t.Fatal(err)
	}
	kNew, err := crypto.NewFrameKeys(newKey)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := kOld.Seal(crypto.FromAgent, "output", 1, 1, 1, crypto.FrameRaw, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := kNew.Open(crypto.FromAgent, "output", 1, 1, 1, sealed); err == nil {
		t.Fatal("a frame sealed under the old key opened under the new one")
	}
	oldBox, err := crypto.NewBox(oldKey)
	if err != nil {
		t.Fatal(err)
	}
	newBox, err := crypto.NewBox(newKey)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := oldBox.Encrypt([]byte(`{"t":"input"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newBox.Decrypt(enc); err == nil {
		t.Fatal("a message encrypted with the old key decrypted with the new one")
	}
}

// midWindow runs begin between a revoke's first raise and its save.
func midWindow(t *testing.T, begin func()) {
	t.Helper()
	revokeMidWindow = begin
	t.Cleanup(func() { revokeMidWindow = nil })
}

// A session that begins while a revoke is being written (its counter
// raised, the list not yet saved, so the device still counts as an owner)
// records the raised counter; the revoke is still due for it after the
// save. For `reminal owners revoke` and for a self-revoke.
func TestASessionBegunMidRevokeIsStillDue(t *testing.T) {
	rekeyTestHome(t)
	d := newOwner(t)
	var mid *Agent
	stillOwner := false
	midWindow(t, func() {
		mid = &Agent{revokedAt: revisionsNow()}
		stillOwner, _ = IsOwner(d)
	})
	if _, _, err := RemoveOwner(ownerID(d)); err != nil {
		t.Fatal(err)
	}
	if mid == nil || !stillOwner {
		t.Fatalf("no session began mid-revoke with the device still an owner (%v, %v)", mid != nil, stillOwner)
	}
	if !mid.rekeyDue() {
		t.Error("owners revoke: a session begun between the raise and the save never sees the revoke as due")
	}

	s := newOwner(t)
	mid, stillOwner = nil, false
	midWindow(t, func() {
		mid = &Agent{revokedAt: revisionsNow()}
		revoked, _ := IsRevoked(s)
		stillOwner = !revoked
	})
	if err := RevokeSelf(s); err != nil {
		t.Fatal(err)
	}
	if mid == nil || !stillOwner {
		t.Fatalf("no session began mid-self-revoke with the device not yet revoked (%v, %v)", mid != nil, stillOwner)
	}
	if !mid.rekeyDue() {
		t.Error("self-revoke: a session begun between the raise and the save never sees the revoke as due")
	}
}

// A counter that goes back (its file removed or reset) is a change too: the
// session re-keys rather than ignore it.
func TestACounterThatWentBackIsDue(t *testing.T) {
	rekeyTestHome(t)
	for i := 0; i < 2; i++ {
		if _, _, err := RemoveOwner(ownerID(newOwner(t))); err != nil {
			t.Fatal(err)
		}
	}
	a := &Agent{revokedAt: revisionsNow()}
	if a.rekeyDue() {
		t.Fatal("due with nothing changed")
	}
	if err := os.WriteFile(machineRevisionPath(), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !a.rekeyDue() {
		t.Error("a counter reset lower was ignored")
	}
	if err := os.Remove(machineRevisionPath()); err != nil {
		t.Fatal(err)
	}
	if !a.rekeyDue() {
		t.Error("a counter file removed was ignored")
	}
}

// A counter file that is there but cannot be read or parsed is never taken
// as 0: a session that recorded a number (here 0, nothing revoked yet)
// re-keys once; the restarted session, which records it unreadable, does
// not re-key again while it stays so (a file that is not a number, or a
// folder at its path); a number again is a change again. An absent file is
// 0 and changes nothing. For the machine's counter and the person's.
func TestAnUnreadableCounterReKeysOnceAndDoesNotLoop(t *testing.T) {
	rekeyTestHome(t)
	if got := readRevision(machineRevisionPath()); got != (revision{}) {
		t.Fatalf("an absent counter reads %+v, want 0", got)
	}
	userPath, err := userRevisionPath()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{machineRevisionPath(), userPath} {
		a := &Agent{revokedAt: revisionsNow()}
		if a.rekeyDue() {
			t.Fatalf("%s absent: due with nothing revoked", path)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("not a number\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if !a.rekeyDue() {
			t.Errorf("%s unreadable: a session that recorded 0 did not re-key", path)
		}
		b := &Agent{revokedAt: revisionsNow()} // the restarted session
		if b.rekeyDue() {
			t.Errorf("%s unreadable at start and now: re-keys again (a loop)", path)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0o700); err != nil { // there, and cannot be read as a file
			t.Fatal(err)
		}
		if b.rekeyDue() {
			t.Errorf("%s unreadable another way: re-keys again (a loop)", path)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("7\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if !b.rekeyDue() {
			t.Errorf("%s a number again: not taken as a change", path)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	// A revoke over an unreadable counter writes a number no session
	// recorded: one that recorded it unreadable re-keys.
	if err := os.WriteFile(machineRevisionPath(), []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &Agent{revokedAt: revisionsNow()}
	if _, _, err := RemoveOwner(ownerID(newOwner(t))); err != nil {
		t.Fatal(err)
	}
	if got := readRevision(machineRevisionPath()); got.Unreadable || !c.rekeyDue() {
		t.Errorf("a revoke over an unreadable counter: now %+v, due %v; want a number, due", got, c.rekeyDue())
	}
}

// restartSeen makes a's restart a stand-in that says when it ran.
func restartSeen(a *Agent) <-chan struct{} {
	ran := make(chan struct{}, 4)
	a.restartFn = func() error { ran <- struct{}{}; return nil }
	return ran
}

// reKeyed waits for a to re-key: first for it to begin (a cheap look at
// the revoke revisions, then rekeying set), held to rekeyBeginsWithin and
// failed with what; then for its restart (ran), which comes only after the
// new PIN's bcrypt hash. That hash is the one slow step and its speed is
// the machine's: under the race detector it took 0.8 s on an idle box and
// over 6 s on a busy one, so a fixed wait for the restart failed on loaded
// CI runners. The restart is awaited as the event it is; rekeyHangGuard
// only stops a test that would otherwise hang.
func reKeyed(t *testing.T, a *Agent, ran <-chan struct{}, what string) {
	t.Helper()
	began := time.Now().Add(rekeyBeginsWithin)
	for !a.rekeying.Load() {
		if time.Now().After(began) {
			t.Fatal(what)
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-ran:
	case <-time.After(rekeyHangGuard):
		t.Fatalf("%s: the re-key began but its restart never ran", what)
	}
}

const (
	rekeyBeginsWithin = 3 * time.Second
	rekeyHangGuard    = 2 * time.Minute
)

// A session no one tells (the command never reached it) re-keys on its own
// timer once a revoke is due, with a new PIN for the restarted session; and
// not before.
func TestASessionNeverToldReKeysOnItsOwn(t *testing.T) {
	rekeyTestHome(t)
	d := newOwner(t)
	a := &Agent{revokedAt: revisionsNow(), pin: "111111"}
	ran := restartSeen(a)
	stop := make(chan struct{})
	defer close(stop)
	go a.watchRevokes(stop, 10*time.Millisecond)
	select {
	case <-ran:
		t.Fatal("restarted with nothing revoked")
	case <-time.After(200 * time.Millisecond):
	}
	if _, _, err := RemoveOwner(ownerID(d)); err != nil {
		t.Fatal(err)
	}
	reKeyed(t, a, ran, "a session never sent a rekey did not re-key on its own")
	if a.nextPIN == "" || a.nextPIN == a.pin {
		t.Errorf("the restarted session's PIN %q, want a new one", a.nextPIN)
	}
}

// A PIN handshake that arrives while a revoke is due is not answered with
// the key from before it: the re-key starts, and the viewer's next try,
// reaching the restarted session, gets that session's new key.
func TestAPINHandshakeWhileDueNeverGetsTheOldKey(t *testing.T) {
	rekeyTestHome(t)
	d := newOwner(t)
	a := pakeAgent(t)
	a.revokedAt = revisionsNow()
	ran := restartSeen(a)
	if _, _, err := RemoveOwner(ownerID(d)); err != nil {
		t.Fatal(err)
	}
	conn, got := ownerConn(t)
	exHex, _, err := crypto.NewExID()
	if err != nil {
		t.Fatal(err)
	}
	exID, _ := crypto.ParseExID(exHex)
	_, mine, err := crypto.NewCPace([]byte(a.pin), []byte(pakeChannel), pakeSID(a.sessionID, exID, false), true)
	if err != nil {
		t.Fatal(err)
	}
	a.handlePakeInit(conn, exHex, base64.StdEncoding.EncodeToString(mine), "", 0, "")
	if reply, ok := nextOwnerMsg(t, got); ok && reply.Wrap != "" {
		t.Fatalf("a PIN handshake while a revoke was due got a key: %+v", reply)
	}
	reKeyed(t, a, ran, "the handshake did not start the re-key")
	// The restarted session: a new key, its revisions as they are now.
	b := pakeAgent(t)
	b.revokedAt = revisionsNow()
	sk, ok := viewerHalf(t, b, b.pin)
	if !ok || !bytes.Equal(sk, b.sessionKey) || bytes.Equal(sk, a.sessionKey) {
		t.Fatal("the next try did not get the restarted session's new key")
	}
}

// An owner's handshake while a revoke is due is not answered with the key
// from before it either; the restarted session answers it.
func TestAnOwnerHandshakeWhileDueNeverGetsTheOldKey(t *testing.T) {
	rekeyTestHome(t)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddOwner(ownerID(pub), "kept"); err != nil {
		t.Fatal(err)
	}
	d := newOwner(t)
	a := ownerAgent(t)
	a.revokedAt = revisionsNow()
	ran := restartSeen(a)
	if _, _, err := RemoveOwner(ownerID(d)); err != nil {
		t.Fatal(err)
	}
	conn, got := ownerConn(t)
	a.handleOwnerInit(conn, ownInit(t, a.sessionID, priv))
	if reply, ok := nextOwnerMsg(t, got); ok && reply.Type == protocol.TypeOwnerResp {
		t.Fatalf("an owner handshake while a revoke was due got a key: %+v", reply)
	}
	reKeyed(t, a, ran, "the handshake did not start the re-key")
	b := ownerAgent(t)
	b.revokedAt = revisionsNow()
	conn2, got2 := ownerConn(t)
	b.handleOwnerInit(conn2, ownInit(t, b.sessionID, priv))
	if reply, ok := nextOwnerMsg(t, got2); !ok || reply.Type != protocol.TypeOwnerResp {
		t.Fatalf("the restarted session did not answer the owner: %+v", reply)
	}
}

// Sessions are asked at the same time: six that each take 1.5 s to answer
// are all signed out in well under the nine seconds one after another
// would take.
func TestRekeySessionsAsksEverySessionAtOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("starts stand-in processes")
	}
	isolateShortHome(t)
	for i := 0; i < 6; i++ {
		pid := rekeyStandIn(t)
		fakeControlAfter(t, pid, map[string]string{"rekey": "ok", "pin": "ok 135790"}, "rekey", 1500*time.Millisecond)
		if err := session.WriteActive(session.Active{ID: "SLOW" + string(rune('A'+i)) + "234", PID: pid}); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	res := RekeySessions()
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("six sessions took %v, want them asked at once", took)
	}
	if len(res.Restarted) != 6 || len(res.Unreached) != 0 {
		t.Errorf("restarted %d, unreached %d; want 6 and 0", len(res.Restarted), len(res.Unreached))
	}
}

// A session mid a hot restart — its process alive but its control socket
// briefly down (the upgrade hot-restarts the offer session last, racing the
// revoke) — is retried until it settles and confirms, not left unreached on
// the first failed ask.
func TestRekeySessionsRetriesASessionMidRestart(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a stand-in process")
	}
	isolateShortHome(t)
	shortRekeyTimings(t, 3*time.Second, 50*time.Millisecond)

	pid := rekeyStandIn(t) // alive, its control socket not up yet
	if err := session.WriteActive(session.Active{ID: "MIDRST01", PID: pid}); err != nil {
		t.Fatal(err)
	}

	done := make(chan RekeyResult, 1)
	go func() { done <- RekeySessions() }()
	// The socket comes up a moment later, as it does once a re-exec settles.
	time.Sleep(400 * time.Millisecond)
	fakeControl(t, pid, map[string]string{"rekey": "ok"})
	res := <-done

	if len(res.Unreached) != 0 {
		t.Fatalf("a session whose socket came up mid-restart was left unreached: %d", len(res.Unreached))
	}
	if len(res.Restarted) != 1 || res.Restarted[0].ID != "MIDRST01" {
		t.Fatalf("restarted %d sessions, want MIDRST01 alone", len(res.Restarted))
	}
}

// A session that ends during the sign-out and is replaced by a successor
// under a new pid (a Windows restart is a new process) is followed by its
// record id, not dropped: the successor answers and is counted signed out.
func TestRekeySessionsFollowsARestartedSuccessor(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a stand-in process")
	}
	isolateShortHome(t)
	shortRekeyTimings(t, 3*time.Second, 50*time.Millisecond)

	// The session as first read: a live process, no control socket yet.
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "REMINAL_TEST_STAND_IN=1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	oldPid := c.Process.Pid
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	if err := session.WriteActive(session.Active{ID: "SUCCES01", PID: oldPid}); err != nil {
		t.Fatal(err)
	}

	done := make(chan RekeyResult, 1)
	go func() { done <- RekeySessions() }()

	// A moment later the old process ends and a successor takes its place
	// under a new pid, answering on its control socket.
	time.Sleep(300 * time.Millisecond)
	_ = c.Process.Kill()
	_ = c.Wait()
	newPid := os.Getpid()
	fakeControl(t, newPid, map[string]string{"rekey": "ok"})
	if err := session.WriteActive(session.Active{ID: "SUCCES01", PID: newPid}); err != nil {
		t.Fatal(err)
	}
	res := <-done

	if len(res.Restarted) != 1 || res.Restarted[0].ID != "SUCCES01" {
		t.Fatalf("restarted %d, want the successor SUCCES01 followed and signed out; unreached %d", len(res.Restarted), len(res.Unreached))
	}
}

// A session whose process is gone with no successor and no record ended
// during the sign-out: it is reported as ended (nothing to sign out), not as
// one that keeps its key and PIN.
func TestRekeySessionsReportsAnEndedSessionSeparately(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a stand-in process")
	}
	isolateShortHome(t)
	shortRekeyTimings(t, time.Second, 50*time.Millisecond)

	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "REMINAL_TEST_STAND_IN=1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	pid := c.Process.Pid
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	if err := session.WriteActive(session.Active{ID: "ENDED001", PID: pid}); err != nil {
		t.Fatal(err)
	}

	done := make(chan RekeyResult, 1)
	go func() { done <- RekeySessions() }()
	time.Sleep(200 * time.Millisecond)
	_ = c.Process.Kill()
	_ = c.Wait()
	_ = session.ClearActive("ENDED001") // it ended: its record is gone
	res := <-done

	if len(res.Ended) != 1 || res.Ended[0].ID != "ENDED001" {
		t.Fatalf("ended %d, want ENDED001 reported as ended", len(res.Ended))
	}
	if len(res.Unreached) != 0 {
		t.Fatalf("an ended session was reported unreached — it would wrongly be told it keeps its key")
	}
}

// The Windows restart window: the old process ends and its record is briefly
// gone before the successor writes its own. A missing record is "no successor
// yet", not "ended" — the loop keeps trying by id until the successor appears
// and is followed, never dropping it early.
func TestRekeySessionsWaitsThroughAMissingRecord(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a stand-in process")
	}
	isolateShortHome(t)
	shortRekeyTimings(t, 3*time.Second, 50*time.Millisecond)

	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "REMINAL_TEST_STAND_IN=1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	if err := session.WriteActive(session.Active{ID: "WINDOW01", PID: c.Process.Pid}); err != nil {
		t.Fatal(err)
	}

	done := make(chan RekeyResult, 1)
	go func() { done <- RekeySessions() }()

	// The old process ends and its record is cleared — gone for a moment.
	time.Sleep(200 * time.Millisecond)
	_ = c.Process.Kill()
	_ = c.Wait()
	_ = session.ClearActive("WINDOW01")
	// A little later the successor writes its own record under a new pid.
	time.Sleep(400 * time.Millisecond)
	newPid := os.Getpid()
	fakeControl(t, newPid, map[string]string{"rekey": "ok"})
	if err := session.WriteActive(session.Active{ID: "WINDOW01", PID: newPid}); err != nil {
		t.Fatal(err)
	}
	res := <-done

	if len(res.Restarted) != 1 || res.Restarted[0].ID != "WINDOW01" {
		t.Fatalf("restarted %d (ended %d, unreached %d), want WINDOW01 followed after the missing record", len(res.Restarted), len(res.Ended), len(res.Unreached))
	}
}
