// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A ~/.reminal made wider before is put back to 0700 when a socket is made
// in it; a missing one is made 0700.
func TestTheSocketFolderIsMadePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows folders are governed by their access control")
	}
	base := t.TempDir()
	wide := filepath.Join(base, "wide")
	if err := os.Mkdir(wide, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(wide, 0o777); err != nil {
		t.Fatal(err)
	}
	// Read-only to all (0555): made 0700, not 0500, so its owner can still
	// make a socket in it.
	readOnly := filepath.Join(base, "readonly")
	if err := os.Mkdir(readOnly, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(readOnly, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(readOnly, 0o700) })
	fresh := filepath.Join(base, "fresh", ".reminal")
	for _, dir := range []string{wide, readOnly, fresh} {
		if err := ensurePrivateDir(dir); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != 0o700 {
			t.Errorf("%s: mode %o, want 700", dir, got)
		}
	}
	// And a socket can be made in the one that was read-only.
	if os.Geteuid() != 0 { // root can write anywhere; the point is the owner
		short, err := os.MkdirTemp("", "ro")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(short, 0o700); _ = os.RemoveAll(short) })
		if err := os.Chmod(short, 0o555); err != nil {
			t.Fatal(err)
		}
		ln, err := listenPrivate(filepath.Join(short, "x.sock"), false)
		if err != nil {
			t.Fatalf("no socket in a folder that was 0555: %v", err)
		}
		ln.Close()
	}
}

// The control socket's folder is made private as the socket is made.
func TestTheControlSocketTightensItsFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows folders are governed by their access control")
	}
	home := isolateHome(t)
	dir := filepath.Join(home, ".reminal")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	a := &Agent{}
	t.Cleanup(a.listenControl())
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o700 {
		t.Errorf("~/.reminal mode %o after the control socket was made, want 700", got)
	}
}

// doctor says when ~/.reminal can be opened by other users (a folder reminal
// could not make private), and says nothing when it is private.
func TestDoctorSaysTheFolderIsTooOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows folders are governed by their access control")
	}
	home := isolateHome(t)
	dir := filepath.Join(home, ".reminal")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if lvl, msg := checkConfigDir(); lvl != levelWarn || !strings.Contains(msg, "other users") {
		t.Errorf("0755: %v %q, want a warning that other users can open it", lvl, msg)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if lvl, msg := checkConfigDir(); lvl != levelOK {
		t.Errorf("0700: %v %q, want ok", lvl, msg)
	}
}
