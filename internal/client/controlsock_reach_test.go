// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// longHome makes and sets a HOME whose path is at least n characters.
func longHome(t *testing.T, n int) string {
	t.Helper()
	home := t.TempDir()
	for i := 0; len(home) < n; i++ {
		home = filepath.Join(home, fmt.Sprintf("a-rather-long-folder-name-%02d", i))
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("REMINAL_OWNERS_DIR", filepath.Join(home, "etc-reminal"))
	return home
}

// askControl sends verb to session pid's control socket and returns the
// reply line, or why there was none.
func askControl(pid int, verb string) (string, error) {
	c, err := DialControl(pid, 2*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := fmt.Fprintln(c, verb); err != nil {
		return "", err
	}
	return bufio.NewReader(c).ReadString('\n')
}

// A session whose home folder has a long path (300 characters) listens, and
// a client reaches it: the socket's path no longer grows with the home's.
func TestASessionWithALongHomeCanBeReached(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps the socket in ~/.reminal")
	}
	longHome(t, 300)
	a := &Agent{}
	t.Cleanup(a.listenControl())
	reply, err := askControl(os.Getpid(), "no-such-verb")
	if err != nil {
		t.Fatalf("a session with a 300-character home could not be reached: %v", err)
	}
	if !strings.Contains(reply, "unknown command") {
		t.Fatalf("reply %q", reply)
	}
}

// A session started by a reminal from before the runtime folder listens in
// ~/.reminal as agent-<pid>.sock: it is still found.
func TestASessionListeningInTheOldPlaceIsStillFound(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix sockets as the old place had them")
	}
	home, err := os.MkdirTemp("", "h")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	const pid = 999999 // not this process: no runtime-folder socket of its
	dir := filepath.Join(home, ".reminal")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(dir, fmt.Sprintf("agent-%d.sock", pid)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = bufio.NewReader(c).ReadString('\n')
			_, _ = fmt.Fprintln(c, "ok old")
			c.Close()
		}
	}()
	reply, err := askControl(pid, "ping")
	if err != nil || strings.TrimSpace(reply) != "ok old" {
		t.Fatalf("the old-place session was not reached: %q %v", reply, err)
	}
}

// When the session cannot listen, the person is told so in its terminal,
// in the signed words: never silence. (A 300-character home: before the
// runtime folder, listening there failed.)
func TestALongHomeSessionIsReachableOrSaysWhy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps the socket in ~/.reminal")
	}
	longHome(t, 300)
	f, err := os.CreateTemp("", "out")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close(); os.Remove(f.Name()) })
	old := os.Stdout
	os.Stdout = f
	a := &Agent{}
	stop := a.listenControl()
	os.Stdout = old
	t.Cleanup(stop)
	out, _ := os.ReadFile(f.Name())
	_, err = askControl(os.Getpid(), "no-such-verb")
	said := strings.Contains(string(out), "its control channel couldn't start")
	if err != nil && !said {
		t.Fatalf("the session could not listen and said nothing (printed %q): %v", out, err)
	}
}
