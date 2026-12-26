// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

// helperSystem: full control is for Windows computers.
func helperSystem() (helperDeps, error) { return helperDeps{}, ErrHelperWindowsOnly }

// RunHelperElevated is the elevated step of a setup: Windows only.
func RunHelperElevated([]string) error { return ErrHelperWindowsOnly }

// HelperInstalledID is the full-control helper's id this computer records:
// none off Windows.
func HelperInstalledID() string { return "" }

// ProcessElevated is Windows' question: false elsewhere.
func ProcessElevated() bool { return false }
