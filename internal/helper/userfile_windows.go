// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package helper

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// WriteUserFile writes data to a new file at path that the user sid may
// only read and delete (SYSTEM and Administrators own it): how an elevated
// setup hands the pairing code and its result back to the person who
// started it. path must be directly in a setup folder (SetupDir: made and
// owned by an administrator, no link on the way), never in a folder of
// that person's, which a program of theirs could swap for a link. It is
// created in one step with that DACL, and never over anything already
// there (a file or a link in its place is refused, never followed).
func WriteUserFile(path, sid string, data []byte) error {
	s, err := windows.StringToSid(sid)
	if err != nil {
		return err
	}
	if err := checkSetupFile(path); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(setupFileSD(s.String()))
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p16, windows.GENERIC_WRITE, 0, &sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var n uint32
	return windows.WriteFile(h, data, &n, nil)
}
