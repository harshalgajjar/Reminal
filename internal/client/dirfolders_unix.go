// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// folderListing is a folder opened for listing as a new session's user
// would see it (suggestFolders).
type folderListing struct {
	f    *os.File
	dir  string
	acct sessionAccount
	as   bool // judged as acct, the machine's session user; else by the kernel, as this process
}

var errFolderRefused = errors.New("not the session user's to open")

// openFolderListing opens dir (absolute, its links resolved: as
// resolveSpawnDir gives it) for listing.
//
// Where sessions run as a session user, reminal (root) could open anything,
// and a folder checked by its path can be swapped for a link before it is
// opened. So it walks dir from "/" one folder at a time, never following a
// link (O_NOFOLLOW: one put in a folder's place since the check is refused,
// not followed), and judges each folder it opened, by fstat of that very
// folder, as the session user: each one above enterable, dir itself listable
// and enterable. What is listed is exactly what was judged.
//
// Otherwise this process is the session's own user, and the kernel judges
// the open.
func openFolderListing(dir string) (*folderListing, error) {
	acct, as, err := machineSessionUser()
	if err != nil {
		return nil, err
	}
	if !as {
		f, err := os.Open(dir)
		if err != nil {
			return nil, err
		}
		return &folderListing{f: f, dir: dir}, nil
	}
	if !filepath.IsAbs(dir) {
		return nil, errFolderRefused
	}
	var parts []string
	if c := strings.Trim(filepath.Clean(dir), "/"); c != "" {
		parts = strings.Split(c, "/")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	for i := 0; ; i++ {
		want := fs.FileMode(0o1) // a folder above it: enter
		if i == len(parts) {
			want = 0o5 // the folder itself: read and enter
		}
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil || !acct.mayBy(st.Uid, st.Gid, fs.FileMode(st.Mode)&fs.ModePerm, want) {
			unix.Close(fd)
			return nil, errFolderRefused
		}
		if i == len(parts) {
			break
		}
		next, err := unix.Openat(fd, parts[i], unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err != nil {
			return nil, errFolderRefused
		}
		fd = next
	}
	return &folderListing{f: os.NewFile(uintptr(fd), dir), dir: dir, acct: acct, as: true}, nil
}

// folder says whether e, a name in the folder opened, is a folder a session
// could go into, as its user. As the session user: a folder by fstatat in
// the folder opened (never following a link), its own mode; a link by where
// it leads, resolved, and the whole way there (openable). Else by access(2).
func (l *folderListing) folder(e os.DirEntry) bool {
	p := filepath.Join(l.dir, e.Name())
	if !l.as {
		if e.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(p); err != nil || !st.IsDir() {
				return false
			}
		} else if !e.IsDir() {
			return false
		}
		return unix.Access(p, unix.R_OK|unix.X_OK) == nil
	}
	var st unix.Stat_t
	if err := unix.Fstatat(int(l.f.Fd()), e.Name(), &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return false
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		return l.acct.mayBy(st.Uid, st.Gid, fs.FileMode(st.Mode)&fs.ModePerm, 0o5)
	case unix.S_IFLNK:
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			return false
		}
		if fi, err := os.Stat(target); err != nil || !fi.IsDir() {
			return false
		}
		return l.acct.openable(target)
	}
	return false
}
