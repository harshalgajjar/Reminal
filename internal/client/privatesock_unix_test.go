// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// shortDir is a private folder whose sockets fit macOS's 104-byte limit.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "rp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// leftovers lists the names in dir that are not want.
func leftovers(t *testing.T, dir string, want ...string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		keep := false
		for _, w := range want {
			keep = keep || e.Name() == w
		}
		if !keep {
			out = append(out, e.Name())
		}
	}
	return out
}

// The socket's name exists only once it is 0600: when its mode is set the
// name is not there yet, and after, it is there at 0600 with no other name
// left in the folder.
func TestAPrivateSocketsNameComesOnlyWithItsMode(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "x.sock")
	was := chmodSocket
	sawName := false
	chmodSocket = func(p string, m os.FileMode) error {
		if _, err := os.Lstat(path); err == nil {
			sawName = true
		}
		return was(p, m)
	}
	t.Cleanup(func() { chmodSocket = was })
	ln, err := listenPrivate(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if sawName {
		t.Error("the socket's name existed before its mode was set")
	}
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0o600 {
		t.Errorf("%s is %v, want a socket at 0600", path, st.Mode())
	}
	if l := leftovers(t, dir, "x.sock"); len(l) != 0 {
		t.Errorf("left in the folder: %v", l)
	}
}

// ~/.reminal open to others is made this user's alone before a socket is
// made in it.
func TestAPrivateSocketsFolderIsTightened(t *testing.T) {
	home := shortDir(t)
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".reminal")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err := listenPrivate(filepath.Join(dir, "x.sock"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Errorf("~/.reminal mode %o, want 700", st.Mode().Perm())
	}
}

// A socket whose mode cannot be set is not served: an error that says so,
// no socket at its name and nothing left in the folder.
func TestAPrivateSocketNotMadePrivateLeavesNothing(t *testing.T) {
	dir := shortDir(t)
	failChmod(t)
	path := filepath.Join(dir, "x.sock")
	ln, err := listenPrivate(path, false)
	if err == nil {
		ln.Close()
		t.Fatal("served a socket whose mode could not be set")
	}
	if !errors.Is(err, errNotPrivate) {
		t.Errorf("error %v, want errNotPrivate", err)
	}
	if l := leftovers(t, dir); len(l) != 0 {
		t.Errorf("left in the folder: %v", l)
	}
}

// A stale socket left at the name is replaced, and the new one answers.
func TestAPrivateSocketReplacesAStaleOne(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "x.sock")
	old, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	old.(*net.UnixListener).SetUnlinkOnClose(false)
	old.Close() // a crashed run's socket: its name stays, no one answers
	ln, err := listenPrivate(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			_, _ = c.Write([]byte("hello"))
			c.Close()
		}
	}()
	if got := dialAndRead(path); got != 0 {
		t.Errorf("dial after replacing a stale socket: %d, want answered", got)
	}
}

// Close removes the socket's own name, and leaves a newer socket bound at
// the same name since alone.
func TestAPrivateSocketsCloseRemovesOnlyItsOwnName(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "x.sock")
	a, err := listenPrivate(path, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := listenPrivate(path, false) // a newer one, at the same name
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("closing the older socket removed the newer one's name: %v", err)
	}
	b.Close()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("closing the socket left its name: %v", err)
	}
}

// Only this user is taken: a process of another user that reaches the
// socket (its folder and mode opened here on purpose, so only the peer
// check stands) is closed unanswered; this user's own is answered. Needs
// root, to run a process as another user.
func TestAPrivateSocketRefusesAnotherUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root, to run a process as another user")
	}
	dir := shortDir(t)
	path := filepath.Join(dir, "x.sock")
	ln, err := listenPrivate(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("hello"))
			c.Close()
		}
	}()
	// Open the way in, so the peer check alone decides.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o777); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(copyTestBinary(t))
	cmd.Env = append(os.Environ(), "REMINAL_TEST_DIAL="+path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	err = cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 {
		t.Errorf("another user's dial: %v, want connected and closed unanswered (exit 1)", err)
	}
	if got := dialAndRead(path); got != 0 {
		t.Errorf("this user's own dial: %d, want answered", got)
	}
}

// copyTestBinary puts this test program where another user can run it (go
// test builds it in a folder only this user can open).
func copyTestBinary(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	dir := shortDir(t)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "t")
	if err := os.WriteFile(exe, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(exe, 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

// `reminal new` and a plain start say when ~/.reminal would leave a session
// with no local sockets: nothing for a missing or private folder; a plain
// sentence for one that belongs to another user (needs root, to give it
// away).
func TestLocalSocketsProblemIsSaid(t *testing.T) {
	home := isolateShortHome(t)
	if p := LocalSocketsProblem(); p != "" {
		t.Errorf("no ~/.reminal yet: %q, want nothing", p)
	}
	dir := filepath.Join(home, ".reminal")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if p := LocalSocketsProblem(); p != "" {
		t.Errorf("this user's own folder (made private): %q, want nothing", p)
	}
	if os.Geteuid() != 0 {
		return
	}
	if err := os.Chown(dir, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	if p := LocalSocketsProblem(); p == "" || !strings.Contains(p, "reminal list") {
		t.Errorf("another user's folder: %q, want a plain sentence", p)
	}
}
