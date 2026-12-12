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
	ctime    int64 // ChangeTime: moves on any change, its security included
	size     int64
}

func statID(p string) (fileID, bool) {
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(p), windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fileID{}, false
	}
	defer windows.CloseHandle(h)
	return handleID(h)
}

func handleID(h windows.Handle) (fileID, bool) {
	var fi windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &fi) != nil {
		return fileID{}, false
	}
	var bi fileBasicInfo
	if windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&bi)), uint32(unsafe.Sizeof(bi))) != nil {
		return fileID{}, false
	}
	return fileID{
		vol:   uint64(fi.VolumeSerialNumber),
		idx:   uint64(fi.FileIndexHigh)<<32 | uint64(fi.FileIndexLow),
		mtime: fi.LastWriteTime.Nanoseconds(),
		ctime: bi.ChangeTime,
		size:  int64(fi.FileSizeHigh)<<32 | int64(fi.FileSizeLow),
	}, true
}

// FILE_BASIC_INFO, FILE_DISPOSITION_INFO and two access rights, as the
// Windows headers define them (x/sys/windows does not).
type fileBasicInfo struct {
	CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
	FileAttributes                                          uint32
	_                                                       uint32
}

type fileDispositionInfo struct {
	DeleteFile uint8
}

const (
	fileAddFile     = 0x0002
	fileDeleteChild = 0x0040
)

// Write access of any kind, to a file or a folder.
const secretWriteMask = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA |
	fileDeleteChild | windows.FILE_WRITE_ATTRIBUTES | windows.DELETE | windows.WRITE_DAC |
	windows.WRITE_OWNER | windows.GENERIC_WRITE | windows.GENERIC_ALL

const (
	sidSystem         = "S-1-5-18"
	sidAdministrators = "S-1-5-32-544"
	sidEveryone       = "S-1-1-0"
	sidAuthUsers      = "S-1-5-11"
	sidUsers          = "S-1-5-32-545"
	sidInteractive    = "S-1-5-4"
)

func currentUserSID() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}

// tokenOwner is TOKEN_OWNER.
type tokenOwner struct {
	Owner *windows.SID
}

// currentDefaultOwnerSID is the owner this process's token gives what it
// creates (TokenOwner). For a member of Administrators that is usually
// BUILTIN\Administrators, not the user: folders and files the user made
// are owned by it.
func currentDefaultOwnerSID() (string, error) {
	tok := windows.GetCurrentProcessToken()
	var n uint32
	_ = windows.GetTokenInformation(tok, windows.TokenOwner, nil, 0, &n)
	if n == 0 {
		return "", errors.New("no token owner")
	}
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(tok, windows.TokenOwner, &buf[0], n, &n); err != nil {
		return "", err
	}
	o := (*tokenOwner)(unsafe.Pointer(&buf[0]))
	if o.Owner == nil {
		return "", errors.New("no token owner")
	}
	return o.Owner.String(), nil
}

// ownedByMe reports whether owner is this user, or BUILTIN\Administrators
// where that is the owner this user's processes give what they create
// (secretOwnerAccepted).
func ownedByMe(owner string) bool {
	me, err := currentUserSID()
	if err != nil {
		return false
	}
	def, _ := currentDefaultOwnerSID() // "" if it cannot be read: the user's SID alone
	return secretOwnerAccepted(owner, me, def)
}

// secretACL reads p's owner and the SIDs its DACL lets write it (allow
// entries that apply to p itself).
func secretACL(p string) (owner string, writers []string, err error) {
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", nil, err
	}
	o, _, err := sd.Owner()
	if err != nil || o == nil {
		return "", nil, errors.New("no owner")
	}
	owner = o.String()
	dacl, _, err := sd.DACL()
	if err != nil {
		return "", nil, err
	}
	if dacl == nil {
		// No DACL at all: everyone may do anything.
		return owner, []string{sidEveryone}, nil
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil || ace == nil {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if uint32(ace.Mask)&secretWriteMask == 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		writers = append(writers, sid.String())
	}
	return owner, writers, nil
}

// secretParentOK: the folder is not a link, is owned by this user, and no
// one but this user, SYSTEM and Administrators may write in it.
func secretParentOK(dir string, st os.FileInfo) string {
	if st.Mode()&os.ModeSymlink != 0 {
		return "the folder for the file is a link"
	}
	me, err := currentUserSID()
	if err != nil {
		return "cannot tell who this user is"
	}
	owner, writers, err := secretACL(dir)
	if err != nil {
		return "the folder's permissions cannot be read"
	}
	if !ownedByMe(owner) {
		return "the folder for the file is not yours"
	}
	for _, w := range writers {
		if w != me && w != sidSystem && w != sidAdministrators {
			return "the folder for the file can be written by others"
		}
	}
	return ""
}

func secretReplaceOK(p string) string {
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return "the file there is not a plain file, so it is not replaced"
	}
	// As the folder: yours, and no one but you, SYSTEM and Administrators
	// can write it.
	me, err := currentUserSID()
	if err != nil {
		return "cannot tell who this user is"
	}
	owner, writers, err := secretACL(p)
	if err != nil || !ownedByMe(owner) {
		return "the file there is not yours, so it is not replaced"
	}
	for _, w := range writers {
		if w != me && w != sidSystem && w != sidAdministrators {
			return "the file there can be written by others, so it is not replaced"
		}
	}
	return ""
}

// userCanChange: the program, or its folder, may be written by this user
// or by a group every user is in. Read from the permissions: nothing is
// written to find out.
func userCanChange(p string) bool {
	me, err := currentUserSID()
	if err != nil {
		return true
	}
	for _, q := range []string{p, filepath.Dir(p)} {
		_, writers, err := secretACL(q)
		if err != nil {
			return true
		}
		for _, w := range writers {
			switch w {
			case me, sidEveryone, sidAuthUsers, sidUsers, sidInteractive:
				return true
			}
		}
	}
	return false
}

func randHex() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// secretOwnerOnlySD is a security descriptor granting the file to this user
// and SYSTEM only, with no inherited entries.
func secretOwnerOnlySD() (*windows.SECURITY_DESCRIPTOR, error) {
	me, err := currentUserSID()
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + me + ")(A;;FA;;;SY)")
}

// fileRenameInfo is FILE_RENAME_INFO, its name following it.
type fileRenameInfo struct {
	Flags          uint32 // ReplaceIfExists in its first byte
	RootDirectory  windows.Handle
	FileNameLength uint32
	FileName       [1]uint16
}

// secretCreateIn creates name new in the folder dir is a handle to (never
// a path walked again), with sd, no link followed.
func secretCreateIn(dir windows.Handle, name string, sd *windows.SECURITY_DESCRIPTOR) (windows.Handle, error) {
	uname, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{
		RootDirectory:      dir,
		ObjectName:         uname,
		Attributes:         windows.OBJ_CASE_INSENSITIVE,
		SecurityDescriptor: sd,
	}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var h windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, windows.GENERIC_WRITE|windows.SYNCHRONIZE|windows.DELETE, &oa, &iosb, nil,
		windows.FILE_ATTRIBUTE_NORMAL, 0, windows.FILE_CREATE,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		return 0, err
	}
	return h, nil
}

// secretRenameIn renames the open file h to name in the folder dir,
// replacing what is there.
func secretRenameIn(h, dir windows.Handle, name string) error {
	u := windows.StringToUTF16(name) // with its NUL
	off := unsafe.Offsetof(fileRenameInfo{}.FileName)
	buf := make([]byte, off+uintptr(len(u))*2)
	ri := (*fileRenameInfo)(unsafe.Pointer(&buf[0]))
	ri.Flags = 1
	ri.RootDirectory = dir
	ri.FileNameLength = uint32((len(u) - 1) * 2)
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&buf[off])), len(u)), u)
	return windows.SetFileInformationByHandle(h, windows.FileRenameInfo, &buf[0], uint32(len(buf)))
}

// secretWriteFile writes the value in the folder seen at ask time, opened
// once by handle (not a link, the same folder) and everything else done
// relative to that handle: the file created new (no existing name, no
// link), with a DACL of this user and SYSTEM only; or a temp beside it
// renamed over the old one.
func secretWriteFile(w *secretWhere, value []byte) error {
	dir, err := windows.CreateFile(windows.StringToUTF16Ptr(w.parentReal),
		windows.FILE_LIST_DIRECTORY|fileAddFile|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return fmt.Errorf("the folder could not be opened: %w", err)
	}
	defer windows.CloseHandle(dir)
	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(dir, &fi); err != nil {
		return fmt.Errorf("the folder could not be read: %w", err)
	}
	if fi.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("the folder changed after the ask, so nothing was written")
	}
	if id, ok := handleID(dir); !ok || id.vol != w.parentID.vol || id.idx != w.parentID.idx {
		return errors.New("the folder changed after the ask, so nothing was written")
	}
	sd, err := secretOwnerOnlySD()
	if err != nil {
		return fmt.Errorf("the file could not be made private: %w", err)
	}
	name := w.base
	if w.replace {
		name = "." + w.base + ".reminal-" + randHex()
		if secretReplaceOK(filepath.Join(w.parentReal, w.base)) != "" {
			return errors.New("the file there changed, so it was not replaced")
		}
	}
	h, err := secretCreateIn(dir, name, sd)
	if err != nil {
		if errors.Is(err, windows.STATUS_OBJECT_NAME_COLLISION) {
			return errors.New("a file is already there, so nothing was written")
		}
		return fmt.Errorf("the file could not be created: %w", err)
	}
	f := os.NewFile(uintptr(h), name)
	ok := false
	defer func() {
		if !ok {
			// Marked for deletion through the handle: no path is walked.
			info := fileDispositionInfo{DeleteFile: 1}
			_ = windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
		}
		f.Close()
	}()
	if _, err := f.Write(value); err != nil {
		return fmt.Errorf("the file could not be written: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("the file could not be written: %w", err)
	}
	if w.replace {
		if err := secretRenameIn(h, dir, w.base); err != nil {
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
