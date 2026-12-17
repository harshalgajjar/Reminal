// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build darwin

package proc

import (
	"errors"

	"golang.org/x/sys/unix"
)

// WaitExit returns a channel closed when process pid has exited: an event
// from the kernel (kqueue EVFILT_PROC, NOTE_EXIT), never a poll of the
// process table. pid need not be this process's child. A process already
// gone has its channel closed at once.
func WaitExit(pid int) (<-chan struct{}, error) {
	if pid <= 0 {
		return nil, errors.New("proc: no pid to watch")
	}
	kq, err := unix.Kqueue()
	if err != nil {
		return nil, err
	}
	var ev unix.Kevent_t
	unix.SetKevent(&ev, pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	ev.Fflags = unix.NOTE_EXIT
	done := make(chan struct{})
	if _, err := unix.Kevent(kq, []unix.Kevent_t{ev}, nil, nil); err != nil {
		unix.Close(kq)
		if errors.Is(err, unix.ESRCH) {
			close(done)
			return done, nil
		}
		return nil, err
	}
	go func() {
		defer close(done)
		defer unix.Close(kq)
		out := make([]unix.Kevent_t, 1)
		for {
			if _, err := unix.Kevent(kq, nil, out, nil); err == nil || !errors.Is(err, unix.EINTR) {
				return
			}
		}
	}()
	return done, nil
}
