// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"runtime"
)

// ensurePrivateDir readies the folder a local socket is made in, before
// every socket (listenPrivate, which then refuses a folder that is still not
// this user's alone). It makes the folder if it is missing. On Linux and
// macOS it sets to exactly 0700 only reminal's own folder (~/.reminal: a
// folder made wider before kept its mode, as MkdirAll sets one only on a
// folder it creates) or a folder it has just made. Any other folder (where a
// REMINAL_*_SOCK setting puts a socket: a home, a project, /tmp) is never
// changed. 0700 exactly, not the mode less the others' bits: a folder at
// 0555 would become 0500, which its owner cannot make a socket in. Windows
// folders are governed by their access control, not this mode.
func ensurePrivateDir(dir string) error {
	_, statErr := os.Stat(dir)
	made := os.IsNotExist(statErr)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS == "windows" || !(made || isReminalDir(dir)) {
		return nil
	}
	// One that is not this user's cannot be changed and is left
	// (listenPrivate then refuses it).
	if fi, err := os.Stat(dir); err == nil && fi.Mode().Perm() != 0o700 {
		_ = os.Chmod(dir, 0o700)
	}
	return nil
}

// isReminalDir reports whether dir is reminal's own folder (~/.reminal).
func isReminalDir(dir string) bool {
	own, err := reminalDir()
	return err == nil && filepath.Clean(dir) == filepath.Clean(own)
}

// chmodSocket is os.Chmod, setting a new socket's mode (listenPrivate); a
// test makes it fail.
var chmodSocket = os.Chmod
