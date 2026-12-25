// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package helper

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Checks on folders SYSTEM runs from or keeps state in: who owns them, and
// that no one but SYSTEM, Administrators and TrustedInstaller can change
// what is in them. The known folders are where Windows says, but a folder
// there could still have been made, or loosened, by someone else.

// trustedInstaller is the NT SERVICE\TrustedInstaller SID, Program Files'
// owner.
const trustedInstaller = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"

// fileDeleteChild is FILE_DELETE_CHILD (not in x/sys).
const fileDeleteChild = 0x40

// writeMask is every right that changes a folder's contents, names or
// permissions.
const writeMask = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES |
	fileDeleteChild | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_WRITE | windows.GENERIC_ALL

// adminSID: SYSTEM, Administrators, TrustedInstaller.
func adminSID(s *windows.SID) bool {
	return s != nil && (s.IsWellKnown(windows.WinLocalSystemSid) || s.IsWellKnown(windows.WinBuiltinAdministratorsSid) || s.String() == trustedInstaller)
}

// adminOwned says whether SYSTEM, Administrators or TrustedInstaller owns
// path.
func adminOwned(path string) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false, err
	}
	return adminSID(owner), nil
}

// checkAdminOnly refuses path unless it is a plain folder, an admin owns
// it, and, when noUserWrite, no one else may change its contents (an
// allow entry with write rights for anyone else, CREATOR OWNER's
// inherit-only entry aside, which applies to what admins create).
func checkAdminOnly(path string, noUserWrite bool) error {
	p16, _ := windows.UTF16PtrFromString(path)
	attrs, err := windows.GetFileAttributes(p16)
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return fmt.Errorf("%s is not a plain folder", path)
	}
	if ok, err := adminOwned(path); err != nil || !ok {
		return fmt.Errorf("%s is not owned by SYSTEM, Administrators or TrustedInstaller", path)
	}
	if !noUserWrite {
		return nil
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		return fmt.Errorf("%s has no permissions set: anyone may write to it", path)
	}
	for i := 0; i < int(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil {
			return err
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if uint32(ace.Mask)&writeMask != 0 && !adminSID(sid) {
			return fmt.Errorf("%s can be changed by %s", path, sid.String())
		}
	}
	return nil
}

// programSD: Administrators own it; SYSTEM and Administrators may change
// it; users may read and run what is in it; protected from what is above.
const programSD = "O:BAG:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)"

// makeAdminDir makes dir with sd in one step, or checks the one there
// (plain, admin-owned) and gives it sd. It says whether it made it.
func makeAdminDir(dir, sdText string) (bool, error) {
	sd, err := windows.SecurityDescriptorFromString(sdText)
	if err != nil {
		return false, err
	}
	p16, _ := windows.UTF16PtrFromString(dir)
	if _, err := windows.GetFileAttributes(p16); err != nil {
		sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
		if err := windows.CreateDirectory(p16, &sa); err != nil {
			return false, fmt.Errorf("make %s: %v", dir, err)
		}
		return true, nil
	}
	if err := checkAdminOnly(dir, false); err != nil {
		return false, err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return false, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false, err
	}
	return false, windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, owner, nil, dacl, nil)
}
