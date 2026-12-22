// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !linux && !darwin

package main

// Windows has no exec, so a server never swaps in place and inherits nothing.
func childPIDs() []int { return nil }

func waitPID(int) {}
