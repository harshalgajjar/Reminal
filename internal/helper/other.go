// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package helper

import (
	"errors"
	"io"
)

var errWindowsOnly = errors.New("the helper runs on Windows only")

func RunService(string) error { return errWindowsOnly }

func RunWorker() error { return errWindowsOnly }

func RunBanner() error { return errWindowsOnly }

func IsService() bool { return false }

func Install(InstallOptions, io.Writer) error { return errWindowsOnly }

func Uninstall(bool, io.Writer) error { return errWindowsOnly }

func Status(io.Writer) error { return errWindowsOnly }

func HoldSelf() error { return errWindowsOnly }

// PairOptions are pair's choices (install_windows.go).
type PairOptions struct {
	Owner, Cred       string
	Wait              bool
	CodeFile, CodeSID string
}

func WriteUserFile(string, string, []byte) error { return errWindowsOnly }

func Pair(PairOptions, io.Writer) error { return errWindowsOnly }

func PasskeyList(string, io.Writer) error { return errWindowsOnly }
