// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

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

	"golang.org/x/sys/unix"
)

// fileID is what says a file is still the one seen at ask time.
type fileID struct {
	dev, ino uint64
	mtime    int64
	ctime    int64 // moves on any change to the file, its mode included
	size     int64
}

func statID(p string) (fileID, bool) {
	var st unix.Stat_t
	if unix.Stat(p, &st) != nil {
		return fileID{}, false
	}
	return fileID{dev: uint64(st.Dev), ino: uint64(st.Ino), mtime: st.Mtim.Nano(), ctime: st.Ctim.Nano(), size: st.Size}, true
}

// secretParentOK: the folder is this user's and no one else can write in it.
func secretParentOK(dir string, _ os.FileInfo) string {
	var st unix.Stat_t
	if unix.Stat(dir, &st) != nil {
		return "the folder for the file cannot be read"
	}
	if int(st.Uid) != os.Geteuid() {
		return "the folder for the file is not yours"
	}
	if st.Mode&0o022 != 0 {
		return "the folder for the file can be written by others"
	}
	return ""
}

func secretReplaceOK(p string) string {
	var st unix.Stat_t
	if unix.Lstat(p, &st) != nil {
		return "the file there cannot be read"
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || int(st.Uid) != os.Geteuid() || st.Nlink != 1 {
		return "the file there is not a plain file of yours with one name, so it is not replaced"
	}
	return ""
}

func userCanChange(p string) bool {
	return unix.Access(p, unix.W_OK) == nil || unix.Access(filepath.Dir(p), unix.W_OK) == nil
}

// secretWriteFile writes value into the folder checked at ask time: the
// folder must be the same one (dev/inode), the name is created new with no
// symlink followed, 0600, or (replace) a temp beside it renamed over it.
func secretWriteFile(w *secretWhere, value []byte) error {
	dfd, err := unix.Open(w.parentReal, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("the folder could not be opened: %w", err)
	}
	defer unix.Close(dfd)
	var dst unix.Stat_t
	if unix.Fstat(dfd, &dst) != nil || uint64(dst.Dev) != w.parentID.dev || uint64(dst.Ino) != w.parentID.ino {
		return errors.New("the folder changed after the ask, so nothing was written")
	}
	if int(dst.Uid) != os.Geteuid() || dst.Mode&0o022 != 0 {
		return errors.New("the folder is no longer yours alone, so nothing was written")
	}
	name := w.base
	if w.replace {
		var b [8]byte
		_, _ = rand.Read(b[:])
		name = "." + w.base + ".reminal-" + hex.EncodeToString(b[:])
		var st unix.Stat_t
		if unix.Fstatat(dfd, w.base, &st, unix.AT_SYMLINK_NOFOLLOW) == nil {
			if st.Mode&unix.S_IFMT != unix.S_IFREG || int(st.Uid) != os.Geteuid() || st.Nlink != 1 {
				return errors.New("the file there changed, so it was not replaced")
			}
		}
	}
	fd, err := unix.Openat(dfd, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		if errors.Is(err, unix.EEXIST) {
			return errors.New("a file is already there, so nothing was written")
		}
		return fmt.Errorf("the file could not be created: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = unix.Unlinkat(dfd, name, 0)
		}
	}()
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	if unix.Fchmod(fd, 0o600) != nil {
		return errors.New("the file could not be made private")
	}
	var fst unix.Stat_t
	if unix.Fstat(fd, &fst) != nil || fst.Mode&0o777 != 0o600 || fst.Mode&unix.S_IFMT != unix.S_IFREG || int(fst.Uid) != os.Geteuid() {
		return errors.New("the file is not private")
	}
	if _, err := f.Write(value); err != nil {
		return fmt.Errorf("the file could not be written: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("the file could not be written: %w", err)
	}
	if w.replace {
		if err := unix.Renameat(dfd, name, dfd, w.base); err != nil {
			return fmt.Errorf("the file could not be replaced: %w", err)
		}
	}
	ok = true
	_ = unix.Fsync(dfd)
	return nil
}

// secretCmdAttrs: a new session, no controlling terminal.
func secretCmdAttrs(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

type secretProc struct{ pid int }

func secretAfterStart(c *exec.Cmd) (*secretProc, error) { return &secretProc{pid: c.Process.Pid}, nil }

// kill ends the whole process group the command leads.
func (p *secretProc) kill() {
	if p != nil && p.pid > 0 {
		_ = syscall.Kill(-p.pid, syscall.SIGKILL)
	}
}

func (p *secretProc) close() {}
