// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"io"
	"os"
	"os/exec"
)

// asSessionUser: sessions on Windows run as whoever starts them (no machine
// names a session user there).
func asSessionUser(*exec.Cmd) error { return nil }

// spawnHome is the home a new session's "~" means: this process's.
func spawnHome() (string, error) { return os.UserHomeDir() }

// spawnDirOpenable says whether a session started now could list dir: it
// opens, and its first name reads.
func spawnDirOpenable(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	return err == nil || errors.Is(err, io.EOF)
}

// spawnAsSessionUser: never, on Windows.
func spawnAsSessionUser() bool { return false }

// spawnOpener: a folder listed is one a session may go into, on Windows (it
// runs as whoever starts it).
func spawnOpener() func(string) bool { return func(string) bool { return true } }
