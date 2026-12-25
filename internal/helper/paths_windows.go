// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package helper

import (
	"fmt"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Paths are the helper's two folders. They come from the machine's own
// settings, never from the environment: an elevated prompt's environment
// can be set by the user (HKCU\Environment), and a program folder taken
// from it would have SYSTEM run whatever that user put there.
type Paths struct {
	Program string // Program Files\reminal\helper: admin-only by inheritance
	State   string // ProgramData\reminal-helper: SYSTEM and Administrators only
}

// machineFolder reads a folder from the machine's registry (HKLM, which
// only administrators write) and expands %SystemDrive% in it with the
// Windows folder's drive, as the kernel reports it. The known-folder API
// expands from the caller's environment instead (measured: a SystemDrive
// set in the environment moved ProgramData).
func machineFolder(key, value string) (string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer k.Close()
	raw, _, err := k.GetStringValue(value) // not expanded
	if err != nil {
		return "", err
	}
	win, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return "", err
	}
	return expandSystemDrive(raw, filepath.VolumeName(win))
}

// SystemPaths finds the two folders.
func SystemPaths() (Paths, error) {
	pf, err := machineFolder(`SOFTWARE\Microsoft\Windows\CurrentVersion`, "ProgramFilesDir")
	if err != nil {
		return Paths{}, fmt.Errorf("cannot find the Program Files folder: %v", err)
	}
	pd, err := machineFolder(`SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList`, "ProgramData")
	if err != nil {
		return Paths{}, fmt.Errorf("cannot find the ProgramData folder: %v", err)
	}
	// And they must be the system's: Program Files owned by an admin and
	// closed to users; ProgramData owned by an admin (any user may create
	// folders in it, which install allows for: prepareState).
	if err := checkAdminOnly(pf, true); err != nil {
		return Paths{}, err
	}
	if err := checkAdminOnly(pd, false); err != nil {
		return Paths{}, err
	}
	return Paths{
		Program: filepath.Join(pf, "reminal", "helper"),
		State:   filepath.Join(pd, "reminal-helper"),
	}, nil
}

func (p Paths) Exe() string      { return filepath.Join(p.Program, "reminal-helper.exe") }
func (p Paths) Config() string   { return filepath.Join(p.State, "helper.json") }
func (p Paths) Key() string      { return filepath.Join(p.State, "helper_ed25519") }
func (p Paths) Log() string      { return filepath.Join(p.State, "helper.log") }
func (p Paths) Notices() string  { return filepath.Join(p.State, "notices.json") }
func (p Paths) Passkeys() string { return filepath.Join(p.State, "passkeys.json") }
func (p Paths) Pairing() string  { return filepath.Join(p.State, "pairing.json") }
