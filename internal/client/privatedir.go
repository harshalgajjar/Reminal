// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// ensurePrivateDir readies the folder a local socket is made in, before
// every socket (listenPrivate, which then refuses a folder that is still not
// this user's alone). It makes the folder if it is missing: its parents with
// MkdirAll, then the folder itself with one Mkdir, so "made here" is exactly
// that Mkdir succeeding (a real folder, never a link; anything already at the
// path, a link included, makes it fail and is not taken as made). On Linux
// and macOS it sets to exactly 0700 only reminal's own folder (~/.reminal: a
// folder made wider before kept its mode) or the folder it has just made,
// through the folder itself, never through a link (tightenDir: a ~/.reminal
// that is a link is used only if where it leads is already private, see
// socketDir, and is never changed). Any other
// folder (where a REMINAL_*_SOCK setting puts a socket: a home, a project,
// /tmp) is never changed. 0700 exactly, not the mode less the others' bits:
// a folder at 0555 would become 0500, which its owner cannot make a socket
// in. Windows folders are governed by their access control, not this mode.
func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	made := false
	switch err := os.Mkdir(dir, 0o700); {
	case err == nil:
		made = true
	case errors.Is(err, fs.ErrExist):
	default:
		return err
	}
	// The runtime folder control sockets are in (controlsock.go) is tightened
	// only where no one else could ever have written in it (this user's, not
	// a link, not writable by its group or others): one that was writable by
	// others may hold what they put there, and is refused as it is.
	ownRuntime := controlRuntimeDir() != "" && filepath.Clean(dir) == filepath.Clean(controlRuntimeDir()) && runtimeDirTightenable(dir)
	if runtime.GOOS == "windows" || !(made || isReminalDir(dir) || ownRuntime) {
		return nil
	}
	// One that is not this user's, or is a link, is left as it is
	// (listenPrivate then refuses it).
	tightenDir(dir)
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
