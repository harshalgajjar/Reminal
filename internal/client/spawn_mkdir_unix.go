// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// mkdirUnderHomeRace, when set by a test, runs once after home is opened and
// before the components are walked — the moment an attacker would try to swap a
// folder in the path for a link out of home. It has no effect in production.
var mkdirUnderHomeRace func()

// makeDirsUnderHome creates the folders named by parts (home-relative, outermost
// first) under home, binding every step to a file descriptor so the path cannot
// be redirected between the check and the make. It opens home, then for each
// component opens it relative to its parent's handle with O_NOFOLLOW|O_DIRECTORY
// — a link or a non-folder in the way is refused, never followed — and makes a
// missing one with mkdirat (0755) relative to that same handle before opening
// it. Because every name is resolved against an open parent, not re-walked from
// a string, a folder swapped into the path lands nowhere but where its real
// parent is, and a link is refused outright, so nothing is ever created outside
// home. A folder made here is set to the session user (by its fd) where the
// machine runs sessions as one, so a root host leaves nothing root-owned.
func makeDirsUnderHome(home string, parts []string) error {
	uid, gid, chown := sessionChownTarget()
	// home itself is trusted (the session user's, from the account database), so
	// it is opened following links; its contents are not.
	fd, err := unix.Open(home, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open home folder: %w", err)
	}
	if mkdirUnderHomeRace != nil {
		mkdirUnderHomeRace()
	}
	for i, name := range parts {
		next, oerr := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		made := false
		if errors.Is(oerr, unix.ENOENT) {
			merr := unix.Mkdirat(fd, name, 0o755)
			if merr != nil && !errors.Is(merr, unix.EEXIST) {
				unix.Close(fd)
				return fmt.Errorf("%s: %w", filepath.Join(parts[:i+1]...), merr)
			}
			made = merr == nil // EEXIST: raced in by someone else, not ours to chown
			next, oerr = unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		}
		unix.Close(fd)
		if oerr != nil {
			// A link or non-folder in the path (O_NOFOLLOW / O_DIRECTORY) lands
			// here, as does a folder raced away — the make stops, having made
			// nothing it should not.
			return fmt.Errorf("%s: %w", filepath.Join(parts[:i+1]...), oerr)
		}
		fd = next
		if made && chown {
			// Before handing the folder to the session user, confirm the open fd
			// is the empty, daemon-owned folder just made — not one swapped in
			// between the mkdirat and the open (O_NOFOLLOW already refused a
			// link). An attacker who is the session user cannot forge a
			// root-owned folder, and Nlink == 2 ("." and "..") is an empty one.
			var st unix.Stat_t
			if ferr := unix.Fstat(fd, &st); ferr != nil {
				unix.Close(fd)
				return fmt.Errorf("%s: %w", filepath.Join(parts[:i+1]...), ferr)
			}
			if st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != os.Geteuid() || st.Nlink != 2 {
				unix.Close(fd)
				return fmt.Errorf("%s: the new folder is not the one just made", filepath.Join(parts[:i+1]...))
			}
			if cerr := unix.Fchown(fd, int(uid), int(gid)); cerr != nil {
				unix.Close(fd)
				return fmt.Errorf("%s: %w", filepath.Join(parts[:i+1]...), cerr)
			}
		}
	}
	unix.Close(fd)
	return nil
}

// sessionChownTarget is the session user a made folder is set to, where the
// machine runs sessions as one (machineSessionUser); ok is false otherwise and
// nothing is chowned.
func sessionChownTarget() (uid, gid uint32, ok bool) {
	acct, has, err := machineSessionUser()
	if err != nil || !has {
		return 0, 0, false
	}
	return acct.uid, acct.gid, true
}
