// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package client

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fileID is what says a file is still the one seen at ask time.
type fileID struct {
	vol, idx uint64
	mtime    int64
	size     int64
}

func statID(p string) (fileID, bool) {
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(p), 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fileID{}, false
	}
	defer windows.CloseHandle(h)
	var fi windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &fi) != nil {
		return fileID{}, false
	}
	return fileID{
		vol:   uint64(fi.VolumeSerialNumber),
		idx:   uint64(fi.FileIndexHigh)<<32 | uint64(fi.FileIndexLow),
		mtime: fi.LastWriteTime.Nanoseconds(),
		size:  int64(fi.FileSizeHigh)<<32 | int64(fi.FileSizeLow),
	}, true
}

func secretParentOK(dir string, st os.FileInfo) string {
	if st.Mode()&os.ModeSymlink != 0 {
		return "the folder for the file is a link"
	}
	return ""
}

func secretReplaceOK(p string) string {
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return "the file there is not a plain file, so it is not replaced"
	}
	return ""
}

func userCanChange(p string) bool {
	f, err := os.OpenFile(filepath.Join(filepath.Dir(p), ".reminal-wtest-"+randHex()), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	_ = os.Remove(name)
	return true
}

func randHex() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// secretOwnerOnlySA is a security descriptor granting the file to this user
// and SYSTEM only, with no inherited entries.
func secretOwnerOnlySA() (*windows.SecurityAttributes, error) {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + u.User.Sid.String() + ")(A;;FA;;;SY)")
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

// secretWriteFile creates the file new (CREATE_NEW: never through an
// existing name or a link) with a DACL of this user and SYSTEM only, in the
// folder seen at ask time; or a temp beside it moved over the old one.
func secretWriteFile(w *secretWhere, value []byte) error {
	if id, ok := statID(w.parentReal); !ok || id.vol != w.parentID.vol || id.idx != w.parentID.idx {
		return errors.New("the folder changed after the ask, so nothing was written")
	}
	if fi, err := os.Lstat(w.parentReal); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return errors.New("the folder changed after the ask, so nothing was written")
	}
	sa, err := secretOwnerOnlySA()
	if err != nil {
		return errors.New("the file could not be made private")
	}
	target := filepath.Join(w.parentReal, w.base)
	name := target
	if w.replace {
		name = filepath.Join(w.parentReal, "."+w.base+".reminal-"+randHex())
		if secretReplaceOK(target) != "" {
			return errors.New("the file there changed, so it was not replaced")
		}
	}
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(name), windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return errors.New("a file is already there, so nothing was written")
		}
		return fmt.Errorf("the file could not be created: %w", err)
	}
	f := os.NewFile(uintptr(h), name)
	ok := false
	defer func() {
		f.Close()
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if _, err := f.Write(value); err != nil || f.Sync() != nil {
		return errors.New("the file could not be written")
	}
	if w.replace {
		f.Close()
		if err := windows.MoveFileEx(windows.StringToUTF16Ptr(name), windows.StringToUTF16Ptr(target), windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); err != nil {
			return fmt.Errorf("the file could not be replaced: %w", err)
		}
	}
	ok = true
	return nil
}

// secretCmdAttrs: its own process group, no console window.
func secretCmdAttrs(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
		HideWindow:    true,
	}
}

// secretProc holds the job object the command and what it starts run in,
// so a kill takes them all.
type secretProc struct {
	job windows.Handle
	cmd *exec.Cmd
}

func secretAfterStart(c *exec.Cmd) (*secretProc, error) {
	p := &secretProc{cmd: c}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return p, nil
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, _ = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	ph, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(c.Process.Pid))
	if err == nil {
		_ = windows.AssignProcessToJobObject(job, ph)
		windows.CloseHandle(ph)
	}
	p.job = job
	return p, nil
}

func (p *secretProc) kill() {
	if p == nil {
		return
	}
	if p.job != 0 {
		_ = windows.TerminateJobObject(p.job, 1)
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

func (p *secretProc) close() {
	if p != nil && p.job != 0 {
		windows.CloseHandle(p.job)
		p.job = 0
	}
}
