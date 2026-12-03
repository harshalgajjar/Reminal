// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"runtime"
)

// ensurePrivateDir makes dir (~/.reminal, where the control and notes
// sockets live) if it is missing, and on Linux and macOS puts it back to
// 0700 if it is wider: MkdirAll sets the mode only on a folder it creates, so
// one made wider before (by hand, or by another program) kept its mode, and
// with it the moment between a socket's Listen and its Chmod to 0600. Done
// before every socket is made. A folder this user cannot change (another
// owner's) is left as it is; the sockets' peer check still holds.
// Windows folders are governed by their access control, not this mode.
func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	if fi, err := os.Stat(dir); err == nil && fi.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(dir, fi.Mode().Perm()&0o700)
	}
	return nil
}

// makeSocketPrivate sets a socket the control or notes server has just made
// to 0600, on Linux and macOS (on Windows the mode means nothing: the
// folder's access control governs it). A socket it could not set is not
// served: the caller closes and removes it, and says why.
func makeSocketPrivate(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return chmodSocket(path, 0o600)
}

// chmodSocket is os.Chmod; a test makes it fail.
var chmodSocket = os.Chmod
