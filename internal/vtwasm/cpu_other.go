// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !linux && !darwin && !windows

package vtwasm

import "time"

// cpuTime stands in the clock's time where the process's CPU time is not
// read: a call's limit is then time on the clock, as it was.
func cpuTime() time.Duration { return time.Since(processStart) }
