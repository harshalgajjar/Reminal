// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// childPIDs lists this process's children from the kernel's process table.
func childPIDs() []int {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	self := os.Getpid()
	var pids []int
	for _, p := range procs {
		if int(p.Eproc.Ppid) == self {
			pids = append(pids, int(p.Proc.P_pid))
		}
	}
	return pids
}
