// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"runtime"
)

// ensurePrivateDir makes dir (~/.reminal, where the local sockets live) if it
// is missing, and on Linux and macOS puts it back to 0700 if it is wider:
// MkdirAll sets the mode only on a folder it creates, so one made wider
// before (by hand, or by another program) kept its mode. Done before every
// socket is made (listenPrivate, which then refuses a folder that is still
// not this user's alone). Windows folders are governed by their access
// control, not this mode.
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

// chmodSocket is os.Chmod, setting a new socket's mode (listenPrivate); a
// test makes it fail.
var chmodSocket = os.Chmod
