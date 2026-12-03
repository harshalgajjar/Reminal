// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// noTempSockets reports names a socket was bound at for a moment (".s…")
// still in the snap's folder.
func noTempSockets(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".s") {
			t.Errorf("left in the snap's folder: %s", e.Name())
		}
	}
}

// The snap's socket has its name only once it is 0600, and every connection
// to it is checked (it is a peerListener, this user only).
func TestTheSnapsSocketComesOnlyWithItsMode(t *testing.T) {
	home, exe := snapHome(t)
	if err := SnapBrowserSetUp(home, exe); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(SnapBrowserDir(home), snapSockName)
	was := snapChmod
	sawName := false
	snapChmod = func(p string, m uint32) error {
		if _, err := os.Lstat(sock); err == nil {
			sawName = true
		}
		return was(p, m)
	}
	t.Cleanup(func() { snapChmod = was })
	ln, dir, err := snapBrowserListen(home)
	if err != nil {
		t.Fatal(err)
	}
	defer snapBrowserUnlisten(dir)
	defer ln.Close()
	if sawName {
		t.Error("the snap's socket had its name before its mode was set")
	}
	st, err := os.Lstat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0o600 {
		t.Errorf("%s is %v, want a socket at 0600", sock, st.Mode())
	}
	if pl, ok := ln.(*peerListener); !ok || pl.allowRoot {
		t.Errorf("the snap's listener is %T, want a peerListener taking this user only", ln)
	}
	noTempSockets(t, SnapBrowserDir(home))
}

// A snap socket whose mode cannot be set is not served: an error that says
// so, and no socket left in the folder under any name.
func TestASnapSocketNotMadePrivateIsNotServed(t *testing.T) {
	home, exe := snapHome(t)
	if err := SnapBrowserSetUp(home, exe); err != nil {
		t.Fatal(err)
	}
	was := snapChmod
	snapChmod = func(string, uint32) error { return errors.New("refused") }
	t.Cleanup(func() { snapChmod = was })
	ln, dir, err := snapBrowserListen(home)
	if err == nil {
		ln.Close()
		snapBrowserUnlisten(dir)
		t.Fatal("served a snap socket whose mode could not be set")
	}
	if !errors.Is(err, errNotPrivate) {
		t.Errorf("error %v, want errNotPrivate", err)
	}
	if _, err := os.Lstat(filepath.Join(SnapBrowserDir(home), snapSockName)); !os.IsNotExist(err) {
		t.Errorf("a socket was left at its name: %v", err)
	}
	noTempSockets(t, SnapBrowserDir(home))
}
