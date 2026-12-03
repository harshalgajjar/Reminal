// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// shortHome is a home whose sockets fit macOS's 104-byte path limit
// (t.TempDir() embeds the test's name).
func shortHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "rh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	return dir
}

// failChmod makes setting a socket's mode fail, as it would on a file
// system that refuses it.
func failChmod(t *testing.T) {
	t.Helper()
	was := chmodSocket
	chmodSocket = func(string, os.FileMode) error { return errors.New("refused") }
	t.Cleanup(func() { chmodSocket = was })
}

// A control socket that could not be made private is not served: it is
// closed and removed, and nothing can connect to it.
func TestAControlSocketNotMadePrivateIsNotServed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the mode means nothing on Windows")
	}
	shortHome(t)
	failChmod(t)
	path, err := controlSockPath(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{}
	t.Cleanup(a.listenControl())
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the socket was left at %s: %v", path, err)
	}
	if c, err := net.DialTimeout("unix", path, 500*time.Millisecond); err == nil {
		c.Close()
		t.Error("connected to a control socket that could not be made private")
	}
}

// The notes socket likewise: the server returns without serving, and
// removes it.
func TestANotesSocketNotMadePrivateIsNotServed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the mode means nothing on Windows")
	}
	home := shortHome(t)
	sock := filepath.Join(home, "notes.sock")
	t.Setenv("REMINAL_NOTES_SOCK", sock)
	t.Setenv("REMINAL_OVERLAY_BIN", filepath.Join(home, "does-not-exist"))
	failChmod(t)
	stop := make(chan struct{})
	defer close(stop)
	done := make(chan struct{})
	go func() { defer close(done); serveNotesOn(newNotesDaemon(), stop) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the notes server kept serving a socket it could not make private")
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Errorf("the socket was left at %s: %v", sock, err)
	}
}

// With the mode set, both are served as before.
func TestAControlSocketMadePrivateIsServed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the mode means nothing on Windows")
	}
	shortHome(t)
	path, err := controlSockPath(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{}
	t.Cleanup(a.listenControl())
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("control socket mode %o, want 600", got)
	}
	if !controlSocketAnswers(t, path) {
		t.Error("the control socket does not answer")
	}
}
