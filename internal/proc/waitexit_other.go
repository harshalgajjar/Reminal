// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !linux && !darwin && !windows

package proc

import "errors"

// WaitExit is not available here: nothing is watched (the daemon then
// leaves such sessions to `reminal restore`, as before).
func WaitExit(pid int) (<-chan struct{}, error) {
	return nil, errors.New("proc: watching a process's exit is not supported here")
}
