// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build linux

package client

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"reminal/internal/session"
)

// TestSessionHostStandIn is not a test: run as the session user with
// REMINAL_TEST_SESSION_HOST (a folder) and --headless, it is a session host's
// stand-in — this binary, --headless, serving a control socket of its own in
// that folder (answering "ok pong") until it is killed.
func TestSessionHostStandIn(t *testing.T) {
	dir := os.Getenv("REMINAL_TEST_SESSION_HOST")
	if dir == "" {
		t.Skip("a session host's stand-in, run by another test")
	}
	l, err := net.Listen("unix", filepath.Join(dir, fmt.Sprintf("agent-%d.sock", os.Getpid())))
	if err != nil {
		os.Exit(3)
	}
	for {
		c, err := l.Accept()
		if err != nil {
			os.Exit(4)
		}
		go func(c net.Conn) {
			defer c.Close()
			if _, err := bufio.NewReader(c).ReadString('\n'); err == nil {
				io.WriteString(c, "ok pong\n")
			}
		}(c)
	}
}

// sessionUserRig is a session user (nobody) with a home of its own, a
// ~/.reminal of its own, and a session host of its own running there (a copy
// of this test binary it can run, as sessionHostExe names it).
type sessionUserRig struct {
	acct sessionAccount
	dir  string // its ~/.reminal
	host *exec.Cmd
}

func newSessionUserRig(t *testing.T) *sessionUserRig {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root: a session host running as another user")
	}
	nobody, err := user.Lookup("nobody")
	if err != nil {
		t.Skip("no user nobody here:", err)
	}
	uid, _ := strconv.Atoi(nobody.Uid)
	gid, _ := strconv.Atoi(nobody.Gid)
	base := t.TempDir()
	openToOthers(t, base)
	home := filepath.Join(base, "home")
	dir := filepath.Join(home, ".reminal")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(dir, uid, gid); err != nil {
		t.Fatal(err)
	}
	// This binary, where the session user can run it.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(base, "reminal")
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, b, 0o755); err != nil {
		t.Fatal(err)
	}
	wasExe := sessionHostExe
	sessionHostExe = func() (string, error) { return bin, nil }
	t.Cleanup(func() { sessionHostExe = wasExe })
	host := exec.Command(bin, "-test.run=^TestSessionHostStandIn$", "--", "--headless")
	host.Env = append(os.Environ(), "REMINAL_TEST_SESSION_HOST="+dir)
	host.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
	if err := host.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Process.Kill(); _, _ = host.Process.Wait() })
	sock := filepath.Join(dir, fmt.Sprintf("agent-%d.sock", host.Process.Pid))
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Lstat(sock); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the session host's stand-in did not come up")
		}
	}
	return &sessionUserRig{acct: sessionAccount{name: "nobody", uid: uint32(uid), gid: uint32(gid), home: home}, dir: dir, host: host}
}

// record writes a record for pid named id in dir, owned by uid.
func (r *sessionUserRig) record(t *testing.T, dir, id string, pid, uid int) string {
	t.Helper()
	b, err := json.Marshal(session.Active{ID: id, PID: pid, PIN: "123456", StartedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "active-"+id+".json")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(p, uid, int(r.acct.gid)); err != nil {
		t.Fatal(err)
	}
	return p
}

func ids(recs []session.Active) string {
	var out []string
	for _, a := range recs {
		out = append(out, a.ID)
	}
	return strings.Join(out, " ")
}

// The session user's sessions are read from its own ~/.reminal as its own:
// a record of its, for a session host of its, counts; a record root wrote, a
// link, a record for a process of its that is not a session host, or for
// root's own process, does not; nor does a ~/.reminal that is a link.
func TestASessionUsersSessionsAreReadAsItsOwn(t *testing.T) {
	r := newSessionUserRig(t)
	uid, pid := int(r.acct.uid), r.host.Process.Pid
	r.record(t, r.dir, "GOOD2345", pid, uid)
	r.record(t, r.dir, "ROOT2345", pid, 0) // root's, in its folder
	// A link to a record of its, elsewhere.
	elsewhere := t.TempDir()
	if err := os.Chown(elsewhere, uid, int(r.acct.gid)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.record(t, elsewhere, "LINK2345", pid, uid), filepath.Join(r.dir, "active-LINK2345.json")); err != nil {
		t.Fatal(err)
	}
	// A process of its that is not a session host.
	sleeper := exec.Command("sleep", "60")
	sleeper.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: r.acct.uid, Gid: r.acct.gid}}
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleeper.Process.Kill(); _, _ = sleeper.Process.Wait() })
	r.record(t, r.dir, "SLEP2345", sleeper.Process.Pid, uid)
	r.record(t, r.dir, "SELF2345", os.Getpid(), uid) // root's own process
	if got := ids(sessionUserActiveOf(r.acct)); got != "GOOD2345" {
		t.Fatalf("read %q, want only GOOD2345", got)
	}
	// Its ~/.reminal a link to a folder of its holding a good record: none.
	linked := sessionAccount{name: r.acct.name, uid: r.acct.uid, gid: r.acct.gid, home: filepath.Join(t.TempDir(), "home")}
	if err := os.MkdirAll(linked.home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.dir, filepath.Join(linked.home, ".reminal")); err != nil {
		t.Fatal(err)
	}
	if got := ids(sessionUserActiveOf(linked)); got != "" {
		t.Fatalf("through a linked ~/.reminal: read %q, want none", got)
	}
}

// A session user's session is driven over its own control socket, checked as
// its own and connected to through the very socket checked; a link to it, or
// a socket root made, is refused.
func TestASessionUsersControlSocketIsCheckedAsItsOwn(t *testing.T) {
	r := newSessionUserRig(t)
	pid := r.host.Process.Pid
	c, ok, err := sessionUserDialOf(r.acct, pid, 3*time.Second)
	if !ok || err != nil {
		t.Fatalf("its own socket: ok %v err %v", ok, err)
	}
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintln(c, "ping")
	got, _ := bufio.NewReader(c).ReadString('\n')
	c.Close()
	if got != "ok pong\n" {
		t.Fatalf("its session answered %q", got)
	}
	// Another home of its: there, a link to that socket; and in a third, a
	// socket root made under that name.
	mk := func() sessionAccount {
		a := r.acct
		a.home = filepath.Join(t.TempDir(), "home")
		d := filepath.Join(a.home, ".reminal")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(d, int(a.uid), int(a.gid)); err != nil {
			t.Fatal(err)
		}
		return a
	}
	name := fmt.Sprintf("agent-%d.sock", pid)
	link := mk()
	if err := os.Symlink(filepath.Join(r.dir, name), filepath.Join(link.home, ".reminal", name)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sessionUserDialOf(link, pid, time.Second); err == nil {
		t.Fatal("connected through a link to a socket")
	}
	rooted := mk()
	l, err := net.Listen("unix", filepath.Join(rooted.home, ".reminal", name))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, _, err := sessionUserDialOf(rooted, pid, time.Second); err == nil {
		t.Fatal("connected to a socket root made in the session user's folder")
	}
}
