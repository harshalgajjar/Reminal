// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package helper

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The program install copies into Program Files usually runs from a folder
// its user can write to (Downloads, the user's programs folder). Copied by
// path, the file there could be swapped between the start and the copy for
// another one, which would then run as SYSTEM. So install opens its own
// image as soon as it starts, sharing it for reading only (no one can
// write, rename or delete it while it is held), and copies from that
// handle; its SHA-256 is printed to compare with the release's.

var (
	selfMu    sync.Mutex
	selfImage *os.File
)

// HoldSelf opens this program's own file and keeps it open.
func HoldSelf() error {
	selfMu.Lock()
	defer selfMu.Unlock()
	if selfImage != nil {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	// Opened by path, after the start: the file there now must be the one
	// this process runs from (the image the loader mapped), not one put
	// in its place.
	if err := sameAsMappedImage(h); err != nil {
		windows.CloseHandle(h)
		return err
	}
	selfImage = os.NewFile(uintptr(h), exe)
	return nil
}

var procGetMappedFileNameW = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetMappedFileNameW")

// sameAsMappedImage compares the file held with the file mapped as this
// process's image, by volume and file id.
func sameAsMappedImage(held windows.Handle) error {
	var base windows.Handle
	if err := windows.GetModuleHandleEx(0, nil, &base); err != nil {
		return err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, _, err := procGetMappedFileNameW.Call(uintptr(windows.CurrentProcess()), uintptr(base), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return fmt.Errorf("cannot name this program's image: %v", err)
	}
	// The name is the image's current one, in the kernel's form
	// (\Device\HarddiskVolumeN\...): reached through GLOBALROOT.
	mapped, err := windows.UTF16PtrFromString(`\\?\GLOBALROOT` + windows.UTF16ToString(buf[:n]))
	if err != nil {
		return err
	}
	m, err := windows.CreateFile(mapped, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return fmt.Errorf("cannot open this program's image: %v", err)
	}
	defer windows.CloseHandle(m)
	var a, b windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(held, &a); err != nil {
		return err
	}
	if err := windows.GetFileInformationByHandle(m, &b); err != nil {
		return err
	}
	if a.VolumeSerialNumber != b.VolumeSerialNumber || a.FileIndexHigh != b.FileIndexHigh || a.FileIndexLow != b.FileIndexLow {
		return errors.New("this program's file was replaced after it started: run it again")
	}
	return nil
}

func heldSelf() (*os.File, error) {
	if err := HoldSelf(); err != nil {
		return nil, err
	}
	selfMu.Lock()
	defer selfMu.Unlock()
	if _, err := selfImage.Seek(0, 0); err != nil {
		return nil, err
	}
	return selfImage, nil
}
