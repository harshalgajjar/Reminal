// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package proc

import (
	"errors"

	"golang.org/x/sys/windows"
)

// WaitExit returns a channel closed when process pid has exited: a wait on
// the process's handle, never a poll of the process table. A process already
// gone has its channel closed at once.
func WaitExit(pid int) (<-chan struct{}, error) {
	if pid <= 0 {
		return nil, errors.New("proc: no pid to watch")
	}
	done := make(chan struct{})
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			close(done) // no such process: gone already
			return done, nil
		}
		return nil, err
	}
	go func() {
		defer close(done)
		defer windows.CloseHandle(h)
		_, _ = windows.WaitForSingleObject(h, windows.INFINITE)
	}()
	return done, nil
}
