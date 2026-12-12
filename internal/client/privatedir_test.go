// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"net"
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
	// ~/.reminal open to all (0777), and read-only to all (0555): each made
	// 0700 (not 0500: its owner can still make a socket in it).
	for _, mode := range []os.FileMode{0o777, 0o555} {
		home, err := os.MkdirTemp("", "rh")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(home) })
		t.Setenv("HOME", home)
		own := filepath.Join(home, ".reminal")
		if err := os.Mkdir(own, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(own, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(own, 0o700) })
		if err := ensurePrivateDir(own); err != nil {
			t.Fatal(err)
		}
		if fi, _ := os.Stat(own); fi.Mode().Perm() != 0o700 {
			t.Errorf("~/.reminal at %o: now %o, want 700", mode, fi.Mode().Perm())
		}
		if os.Geteuid() != 0 { // root can write anywhere; the point is the owner
			ln, err := listenPrivate(filepath.Join(own, "x.sock"), false)
			if err != nil {
				t.Fatalf("no socket in ~/.reminal that was %o: %v", mode, err)
			}
			ln.Close()
		}
	}
	// A folder it makes (for a socket set elsewhere) is made 0700.
	fresh := filepath.Join(t.TempDir(), "fresh", "socks")
	if err := ensurePrivateDir(fresh); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(fresh); fi.Mode().Perm() != 0o700 {
		t.Errorf("a folder it made: %o, want 700", fi.Mode().Perm())
	}
}

// A socket set somewhere else (REMINAL_NOTES_SOCK and the like) never
// changes the folder it is in: a home, or a folder open to its group, is
// left exactly as it was, and the socket is refused unless the folder is
// already this user's alone.
func TestASocketSetElsewhereNeverChangesItsFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows folders are governed by their access control")
	}
	home, err := os.MkdirTemp("", "rh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	for _, mode := range []os.FileMode{0o755, 0o750} {
		// The home folder itself (REMINAL_NOTES_SOCK=$HOME/notes.sock).
		if err := os.Chmod(home, mode); err != nil {
			t.Fatal(err)
		}
		ln, err := listenPrivate(filepath.Join(home, "notes.sock"), false)
		if err == nil {
			ln.Close()
			t.Errorf("served a socket in a home folder at %o", mode)
		} else if !errors.Is(err, errNotPrivate) || !strings.Contains(err.Error(), "does not change a folder it did not make") {
			t.Errorf("home at %o: %v, want the not-private refusal", mode, err)
		}
		if fi, _ := os.Stat(home); fi.Mode().Perm() != mode {
			t.Errorf("the home folder was changed from %o to %o", mode, fi.Mode().Perm())
		}
		// A project folder open to its group.
		project := filepath.Join(home, "project")
		if err := os.MkdirAll(project, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(project, mode); err != nil {
			t.Fatal(err)
		}
		if ln, err := listenPrivate(filepath.Join(project, "s.sock"), false); err == nil {
			ln.Close()
			t.Errorf("served a socket in a project folder at %o", mode)
		}
		if fi, _ := os.Stat(project); fi.Mode().Perm() != mode {
			t.Errorf("the project folder was changed from %o to %o", mode, fi.Mode().Perm())
		}
	}
	// Already private (0700): served there, and left at 0700.
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := listenPrivate(filepath.Join(home, "notes.sock"), false)
	if err != nil {
		t.Fatalf("a socket in a home folder already at 700: %v", err)
	}
	ln.Close()
	// A folder listenPrivate makes for such a socket is 0700.
	made := filepath.Join(home, "made", "here")
	ln, err = listenPrivate(filepath.Join(made, "s.sock"), false)
	if err != nil {
		t.Fatalf("a socket in a folder it made: %v", err)
	}
	ln.Close()
	if fi, _ := os.Stat(made); fi.Mode().Perm() != 0o700 {
		t.Errorf("a folder it made: %o, want 700", fi.Mode().Perm())
	}
}

// linkHome is a home at homeMode holding a folder at targetMode ("elsewhere"),
// the place a link in the test is made to.
func linkHome(t *testing.T, homeMode, targetMode os.FileMode) (home, target string) {
	t.Helper()
	home, err := os.MkdirTemp("", "rh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	target = filepath.Join(home, "elsewhere")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		p string
		m os.FileMode
	}{{target, targetMode}, {home, homeMode}} {
		if err := os.Chmod(c.p, c.m); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.Chmod(home, 0o700) })
	return home, target
}

// A ~/.reminal that is a link (a dotfile manager, a home on another volume)
// is used where it leads, when that folder is already this user's alone and
// the home it sits in is this user's and no one else can write in it: the
// socket is served there and dialled through the link, nothing is changed,
// and neither `reminal new` nor doctor warns. Never changed through: one
// leading to a folder open to others is refused and left as it is; so is one
// in a home others can write in (someone else could have put the link
// there), and one leading nowhere. Each refusal is named.
func TestALinkedReminalFolderIsUsedOnlyWhenPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows folders are governed by their access control")
	}
	link := func(home, target string) string {
		l := filepath.Join(home, ".reminal")
		if err := os.Symlink(target, l); err != nil {
			t.Fatal(err)
		}
		return l
	}

	// Served: a home at 0700, a link to a folder at 0700.
	home, target := linkHome(t, 0o700, 0o700)
	l := link(home, target)
	ln, err := listenPrivate(filepath.Join(l, "s.sock"), false)
	if err != nil {
		t.Fatalf("a ~/.reminal linked to a private folder: %v, want served", err)
	}
	if st, err := os.Lstat(filepath.Join(target, "s.sock")); err != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0o600 {
		t.Errorf("the socket where the link leads: %v %v, want a socket at 0600", st, err)
	}
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.Close()
		}
	}()
	if c, err := net.Dial("unix", filepath.Join(l, "s.sock")); err != nil {
		t.Errorf("dialled through the link: %v", err)
	} else {
		c.Close()
	}
	ln.Close()
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o700 {
		t.Errorf("the folder the link leads to is now %o, want 700", fi.Mode().Perm())
	}
	if li, err := os.Lstat(l); err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Errorf("~/.reminal is no longer the link it was: %v", err)
	}
	if p := LocalSocketsProblem(); p != "" {
		t.Errorf("a link to a private folder: `reminal new` says %q, want nothing", p)
	}
	if lvl, msg := checkConfigDir(); lvl != levelOK {
		t.Errorf("a link to a private folder: doctor %v %q, want ok", lvl, msg)
	}

	// Refused, each named and left as it was.
	for _, c := range []struct {
		name                 string
		homeMode, targetMode os.FileMode
		dangling             bool
		says                 string
	}{
		{"a link to a folder at 755", 0o700, 0o755, false, "open to others"},
		{"a link in a home its group can write in", 0o770, 0o700, false, "home folder"},
		{"a link in a home others can write in", 0o757, 0o700, false, "home folder"},
		{"a link to nothing", 0o700, 0o700, true, "not there"},
	} {
		home, target := linkHome(t, c.homeMode, c.targetMode)
		to := target
		if c.dangling {
			to = filepath.Join(home, "gone")
		}
		l := link(home, to)
		ln, err := listenPrivate(filepath.Join(l, "s.sock"), false)
		if err == nil {
			ln.Close()
			t.Errorf("%s: served", c.name)
		} else if !errors.Is(err, errNotPrivate) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want the not-private refusal saying %q", c.name, err, c.says)
		}
		if p := LocalSocketsProblem(); !strings.Contains(p, c.says) {
			t.Errorf("%s: `reminal new` says %q, want %q named", c.name, p, c.says)
		}
		if !c.dangling {
			if lvl, msg := checkConfigDir(); lvl != levelWarn || !strings.Contains(msg, c.says) {
				t.Errorf("%s: doctor %v %q, want a warning naming %q", c.name, lvl, msg, c.says)
			}
		}
		if fi, _ := os.Stat(target); fi.Mode().Perm() != c.targetMode {
			t.Errorf("%s: the folder was changed from %o to %o", c.name, c.targetMode, fi.Mode().Perm())
		}
		if fi, _ := os.Stat(home); fi.Mode().Perm() != c.homeMode {
			t.Errorf("%s: the home folder was changed from %o to %o", c.name, c.homeMode, fi.Mode().Perm())
		}
		if ents, _ := os.ReadDir(target); len(ents) != 0 {
			t.Errorf("%s: left in the folder: %d names", c.name, len(ents))
		}
	}
}

// A link placed where a socket set elsewhere goes (REMINAL_*_SOCK) is never
// followed: not taken as a folder reminal made, never changed through, and
// the socket refused, whether the folder it points to is open or already
// private.
func TestALinkAtASocketFolderSetElsewhereIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows folders are governed by their access control")
	}
	for _, mode := range []os.FileMode{0o755, 0o700} {
		home, target := linkHome(t, 0o700, mode)
		for _, link := range []string{filepath.Join(home, "socks")} {
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			ln, err := listenPrivate(filepath.Join(link, "s.sock"), false)
			if err == nil {
				ln.Close()
				t.Errorf("%s, a link to a folder at %o: a socket was served through it", link, mode)
			} else if !errors.Is(err, errNotPrivate) {
				t.Errorf("%s, a link to a folder at %o: %v, want the not-private refusal", link, mode, err)
			}
			if fi, _ := os.Stat(target); fi.Mode().Perm() != mode {
				t.Errorf("%s: the folder it links to was changed from %o to %o", link, mode, fi.Mode().Perm())
			}
			if li, err := os.Lstat(link); err != nil || li.Mode()&os.ModeSymlink == 0 {
				t.Errorf("%s is no longer the link it was: %v", link, err)
			}
			if ents, _ := os.ReadDir(target); len(ents) != 0 {
				t.Errorf("%s: left in the folder it links to: %d names", link, len(ents))
			}
		}
	}
}

// The control socket's folder (the runtime folder, controlsock.go) is made
// private as the socket is made.
func TestTheControlSocketTightensItsFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows folders are governed by their access control")
	}
	isolateHome(t)
	runtimeBase(t)
	dir := controlRuntimeDir()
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
		t.Errorf("%s mode %o after the control socket was made, want 700", dir, got)
	}
	if _, err := os.Stat(filepath.Join(dir, controlSockName(os.Getpid()))); err != nil {
		t.Errorf("the control socket is not in its tightened folder: %v", err)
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
