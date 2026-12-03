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
// still not this user's alone; bound at a short random name in that folder,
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
	if err := dirIsPrivate(dir); err != nil {
		if !isReminalDir(dir) {
			// A folder reminal did not make (a REMINAL_*_SOCK setting):
			// never changed, so it is served only if already private.
			return nil, fmt.Errorf("%s: %w: %v, and reminal does not change a folder it did not make", dir, errNotPrivate, err)
		}
		return nil, fmt.Errorf("%s: %w: %v", dir, errNotPrivate, err)
	}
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
	if err := os.Rename(tmp, path); err != nil {
		return fail(err)
	}
	info, _ := os.Lstat(path)
	return &peerListener{Listener: ln, allowRoot: allowRoot, path: path, info: info}, nil
}

// LocalSocketsProblem says, in plain words, why a session started now would
// have no local sockets (listenPrivate refuses its folder): ~/.reminal is
// another user's, or open to others and cannot be made private. "" when the
// folder is fine (or is not there yet: it is made private then). For
// `reminal new` and a plain `reminal` start to say on their own output.
func LocalSocketsProblem() string {
	dir, err := reminalDir()
	if err != nil {
		return ""
	}
	if _, err := os.Stat(dir); err != nil {
		return ""
	}
	_ = ensurePrivateDir(dir)
	if dirIsPrivate(dir) == nil {
		return ""
	}
	return dir + " is not yours alone (it belongs to another user, or others can open it and it cannot be changed), so `reminal list`, rename and attach will not reach this session until that folder is yours."
}

// dirIsPrivate reports why dir is not this user's alone: owned by another
// user, or open to its group or to others.
func dirIsPrivate(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return errors.New("the folder is another user's")
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("the folder is open to others (mode %o)", fi.Mode().Perm())
	}
	return nil
}
