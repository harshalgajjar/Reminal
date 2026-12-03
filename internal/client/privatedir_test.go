// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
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

// A link placed where a socket's folder goes is never followed: not taken
// as a folder reminal made, never changed through, and the socket refused,
// whether the link is a folder set elsewhere or ~/.reminal itself, and
// whether the folder it points to is open or already private. doctor says
// so for ~/.reminal.
func TestALinkAtTheSocketsFolderIsNeitherFollowedNorChanged(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows folders are governed by their access control")
	}
	for _, mode := range []os.FileMode{0o755, 0o700} {
		home, err := os.MkdirTemp("", "rh")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(home) })
		t.Setenv("HOME", home)
		target := filepath.Join(home, "elsewhere")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(target, mode); err != nil {
			t.Fatal(err)
		}
		for _, link := range []string{filepath.Join(home, "socks"), filepath.Join(home, ".reminal")} {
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
		if p := LocalSocketsProblem(); !strings.Contains(p, "link") {
			t.Errorf("~/.reminal a link: `reminal new` says %q, want it named", p)
		}
		if lvl, msg := checkConfigDir(); lvl != levelWarn || !strings.Contains(msg, "link") {
			t.Errorf("~/.reminal a link: doctor %v %q, want a warning that names it", lvl, msg)
		}
		if fi, _ := os.Stat(target); fi.Mode().Perm() != mode {
			t.Errorf("after doctor and `reminal new`: the folder ~/.reminal links to was changed from %o to %o", mode, fi.Mode().Perm())
		}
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
