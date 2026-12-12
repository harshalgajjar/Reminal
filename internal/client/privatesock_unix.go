// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// listenPrivate serves a local socket at path, this user's alone (see
// privatesock.go): its folder made or tightened to 0700 and refused if it is
// still not this user's alone (a ~/.reminal that is a link: socketDir); bound at a short random name in that folder,
// set to 0600 and checked, and only then renamed to path (replacing a stale
// socket left there); its Accept takes only this user, or root where
// allowRoot. The window between Listen and the mode is closed by
// construction: the folder lets no one else in, and the name a client dials
// does not exist until the socket has its mode. A client dialling before
// then sees no socket (as before Listen), and after, this one.
func listenPrivate(path string, allowRoot bool) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := ensurePrivateDir(dir); err != nil {
		return nil, err
	}
	real, err := socketDir(dir)
	if err != nil {
		if !isReminalDir(dir) {
			// A folder reminal did not make (a REMINAL_*_SOCK setting):
			// never changed, so it is served only if already private.
			return nil, fmt.Errorf("%s: %w: %v, and reminal does not change a folder it did not make", dir, errNotPrivate, err)
		}
		return nil, fmt.Errorf("%s: %w: %v", dir, errNotPrivate, err)
	}
	// The folder chosen (where ~/.reminal leads, if it is a link) is held
	// open and checked on the handle, and the socket is named only while
	// dir still leads to that folder. Names stay under dir as given, so a
	// path that fits the system's limit through the link still fits.
	d, dfi, err := openPrivateDir(real)
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %v", dir, errNotPrivate, err)
	}
	defer d.Close()
	var ln net.Listener
	var tmp string
	for i := 0; ; i++ {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		// Short, so a path that fits the system's limit (104 bytes on macOS)
		// still fits while it carries this name.
		tmp = filepath.Join(dir, ".s"+hex.EncodeToString(b[:]))
		var err error
		ln, err = net.Listen("unix", tmp)
		if err == nil {
			break
		}
		if i >= 3 || !errors.Is(err, syscall.EADDRINUSE) {
			return nil, err
		}
	}
	// The name is given by rename, so Close must not unlink the bound one
	// (peerListener.Close removes the name it was given).
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	fail := func(err error) (net.Listener, error) {
		_ = ln.Close()
		_ = os.Remove(tmp)
		return nil, err
	}
	if err := chmodSocket(tmp, 0o600); err != nil {
		return fail(fmt.Errorf("%s: %w: %v", path, errNotPrivate, err))
	}
	if now, err := os.Stat(dir); err != nil || !os.SameFile(now, dfi) {
		return fail(fmt.Errorf("%s: %w: the folder was replaced while the socket was made", dir, errNotPrivate))
	}
	if err := os.Rename(tmp, path); err != nil {
		return fail(err)
	}
	info, _ := os.Lstat(path)
	return &peerListener{Listener: ln, allowRoot: allowRoot, path: path, info: info}, nil
}

// LocalSocketsProblem says, in plain words, why a session started now would
// have no local sockets (listenPrivate refuses its folder): ~/.reminal is
// another user's, open to others and cannot be made private, or a link
// socketDir does not follow or leads to a folder not private. "" when the
// folder is fine (or is not there yet: it is made private then). For
// `reminal new` and a plain `reminal` start to say on their own output.
func LocalSocketsProblem() string {
	dir, err := reminalDir()
	if err != nil {
		return ""
	}
	if _, err := os.Lstat(dir); err != nil {
		return ""
	}
	_ = ensurePrivateDir(dir)
	if _, err := socketDir(dir); err != nil {
		return fmt.Sprintf("%s is not yours alone (%v), so `reminal list`, rename and attach will not reach this session until that folder is yours.", dir, err)
	}
	return ""
}

// tightenDir sets dir to 0700 through the folder itself: opened without
// following a link (a link at dir fails to open and is left as it is), then
// its mode set on what was opened, so nothing put at the path in between is
// changed. A folder this user cannot open or change is left as it is.
func tightenDir(dir string) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.IsDir() && fi.Mode().Perm() != 0o700 {
		_ = f.Chmod(0o700)
	}
}

// dirIsPrivate reports why dir is not this user's alone: a link (to a
// folder reminal does not look into), not a folder, owned by another user,
// or open to its group or to others.
func dirIsPrivate(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return errors.New("the folder is a link to another folder")
	}
	if err := statPrivate(fi); err != nil {
		return fmt.Errorf("the folder is %v", err)
	}
	return nil
}

// runtimeDirTightenable: dir is a real folder of this user's that neither
// its group nor others can write in, so no one else can have put anything
// in it; only such a runtime folder is set to 0700 (ensurePrivateDir).
func runtimeDirTightenable(dir string) bool {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid() && fi.Mode().Perm()&0o022 == 0
}

// statPrivate reports why the folder fi describes is not this user's alone:
// not a folder, another user's, or open to its group or to others.
func statPrivate(fi os.FileInfo) error {
	if !fi.IsDir() {
		return errors.New("not a folder")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return errors.New("another user's")
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("open to others (mode %o)", fi.Mode().Perm())
	}
	return nil
}

// socketDir is the folder a socket set in dir is made in, or why there is
// none. A real folder is itself, if it is this user's alone. A link is
// followed only where it is reminal's own ~/.reminal (a dotfile manager, a
// home on another volume), and only while the home folder it sits in is
// this user's and no one else can write in it (homeIsSafe), so no one else
// can have put the link there. Then the folder it leads to is used, only if
// it is already this user's alone: one reached through a link is never
// changed. Any other link (a REMINAL_*_SOCK folder) is refused.
func socketDir(dir string) (string, error) {
	li, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if li.Mode()&os.ModeSymlink == 0 {
		return dir, dirIsPrivate(dir)
	}
	if !isReminalDir(dir) {
		return "", errors.New("the folder is a link to another folder")
	}
	if err := homeIsSafe(); err != nil {
		return "", fmt.Errorf("it is a link, and %v", err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", errors.New("it is a link to a folder that is not there")
	}
	fi, err := os.Lstat(real)
	if err != nil {
		return "", errors.New("it is a link to a folder that is not there")
	}
	if err := statPrivate(fi); err != nil {
		return "", fmt.Errorf("it is a link to %s, which is %v", real, err)
	}
	return real, nil
}

// homeIsSafe reports why the home folder could hold a link someone else put
// there: it is another user's, or its group or others can write in it.
func homeIsSafe() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	fi, err := os.Stat(home)
	if err != nil {
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return errors.New("your home folder is another user's")
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("others can write in your home folder (mode %o)", fi.Mode().Perm())
	}
	return nil
}

// openPrivateDir opens dir, a folder socketDir chose, without following a
// link, and checks on what was opened that it is this user's alone. The
// socket is then made only while dir is still that folder.
func openPrivateDir(dir string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err == nil {
		err = statPrivate(fi)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, fi, nil
}
