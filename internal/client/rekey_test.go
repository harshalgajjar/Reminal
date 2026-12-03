// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"reminal/internal/crypto"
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
	a := &Agent{revokedAt: currentRevokeRevisions()}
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
	a := &Agent{revokedAt: currentRevokeRevisions()}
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
	a := &Agent{revokedAt: currentRevokeRevisions()}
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
	a := &Agent{revokedAt: currentRevokeRevisions()}
	for _, d := range []ed25519.PublicKey{d1, d2} {
		if _, _, err := RemoveOwner(ownerID(d)); err != nil {
			t.Fatal(err)
		}
	}
	a.rekeying.Store(true) // the first rekey's restart under way
	if got := rekeyReply(t, a); got != "ok restarting\n" {
		t.Fatalf("a second rekey during the restart: %q", got)
	}
	after := &Agent{revokedAt: currentRevokeRevisions()} // the restarted process
	if got := rekeyReply(t, after); got != "ok current\n" {
		t.Fatalf("a rekey after the restart: %q, want no second restart", got)
	}
	if after.rekeying.Load() {
		t.Fatal("a second restart was started")
	}
}

// fakeControl serves a control socket at the pid's path that answers each
// verb from replies; what it returns lists the verbs it was sent.
func fakeControl(t *testing.T, pid int, replies map[string]string) func() string {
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
			_, _ = c.Write([]byte(r + "\n"))
			c.Close()
		}
	}()
	return func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(got, ",") }
}

// standIn starts a process that stays alive (a session's pid with no
// socket: one that does not answer).
func standIn(t *testing.T) int {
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
	old := standIn(t)
	cur := standIn(t)
	gone := standIn(t)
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
	if got := oldVerbs(); got != "rekey,repin" {
		t.Errorf("an older session was sent %q, want rekey then repin", got)
	}
	if got := newerVerbs(); got != "rekey" {
		t.Errorf("a newer session was sent %q, want rekey alone", got)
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
