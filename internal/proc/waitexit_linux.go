// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build linux

package proc

import (
	"errors"

	"golang.org/x/sys/unix"
)

// WaitExit returns a channel closed when process pid has exited: an event
// from the kernel (a pidfd that becomes readable), never a poll of the
// process table. pid need not be this process's child. A process already
// gone has its channel closed at once. An error when it cannot be watched
// (a kernel without pidfd_open, before 5.3).
func WaitExit(pid int) (<-chan struct{}, error) {
	if pid <= 0 {
		return nil, errors.New("proc: no pid to watch")
	}
	done := make(chan struct{})
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		close(done)
		return done, nil
	}
	if err != nil {
		return nil, err
	}
	go func() {
		defer close(done)
		defer unix.Close(fd)
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		for {
			if _, err := unix.Poll(fds, -1); err == nil || !errors.Is(err, unix.EINTR) {
				return
			}
		}
	}()
	return done, nil
}
