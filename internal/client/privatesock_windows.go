// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"net"
	"os"
	"path/filepath"
)

// LocalSocketsProblem: on Windows the folder's access control governs it,
// and nothing here refuses it.
func LocalSocketsProblem() string { return "" }

// tightenDir: Windows folders are governed by their access control, not a
// mode; ensurePrivateDir does not call it here.
func tightenDir(string) {}

// runtimeDirTightenable: Windows has no runtime folder for control sockets.
func runtimeDirTightenable(string) bool { return false }

// dirIsPrivate: on Windows a folder's access control governs it.
func dirIsPrivate(string) error { return nil }

// socketDir: on Windows a socket is made in its folder as set.
func socketDir(dir string) (string, error) { return dir, nil }

// listenPrivate on Windows serves a local socket at path as before: its
// folder made if missing (access to it is the user profile's access
// control, which a socket's mode does not change), a stale socket removed,
// then Listen. Accept goes through peerAllowed, which is the Windows check
// (peer_owner_windows.go).
func listenPrivate(path string, allowRoot bool) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// Go removes the name it bound when the listener closes.
	return &peerListener{Listener: ln, allowRoot: allowRoot}, nil
}
