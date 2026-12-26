// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package helper

// SetupDir is an administrator's setup folder (setupdir_windows.go).
func SetupDir(string) (string, error) { return "", errWindowsOnly }

// FindSetupDir finds an administrator's setup folder: Windows only.
func FindSetupDir(string) (string, error) { return "", errWindowsOnly }

// PendingCodeDir is this person's pending-code setup folder: Windows only.
func PendingCodeDir(bool) (string, error) { return "", errWindowsOnly }

// CleanSetupDirs removes stale setup folders: nothing to do off Windows.
func CleanSetupDirs() {}
