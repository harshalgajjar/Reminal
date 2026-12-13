// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// sessionUserFile is where a machine set up to run its sessions as a user of
// their own (not the root reminal runs as there) names that user, on one
// line. A machine image writes it; a person's own computer has none.
const sessionUserFile = "/etc/reminal/session-user"

// Stood in for by the tests: the file, reminal's own euid, and who must own
// the file and its directory (root).
var (
	sessionUserPath  = sessionUserFile
	geteuid          = os.Geteuid
	sessionUserOwner = uint32(0)
)

var sessionUserNameRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// sessionAccount is the machine's session user, as asSessionUser runs a
// session as it.
type sessionAccount struct {
	name     string
	uid, gid uint32
	groups   []uint32
	home     string
}

// machineSessionUser is the user this machine's sessions run as: named by
// sessionUserFile, and only when reminal runs as root (ok false otherwise —
// nothing changes; with no such file, nothing changes either). The file and
// its directory are trusted only as root's own, writable by no one else, and
// it must name a user the machine has, never root: anything else is an
// error — a session refused, never started as root by default.
func machineSessionUser() (acct sessionAccount, ok bool, err error) {
	if geteuid() != 0 {
		return acct, false, nil
	}
	if _, err := os.Lstat(sessionUserPath); os.IsNotExist(err) {
		return acct, false, nil
	}
	b, err := readRootsOwn(sessionUserPath)
	if err != nil {
		return acct, false, fmt.Errorf("the machine's session user (%s): %w", sessionUserPath, err)
	}
	name, _, _ := strings.Cut(string(b), "\n")
	name = strings.TrimSpace(name)
	if name == "" || name == "root" {
		return acct, false, fmt.Errorf("the machine's session user (%s) names no user but root", sessionUserPath)
	}
	if !sessionUserNameRe.MatchString(name) {
		return acct, false, fmt.Errorf("the machine's session user %q is not a user name", name)
	}
	u, err := user.Lookup(name)
	if err != nil {
		return acct, false, fmt.Errorf("the machine's session user %q: %w", name, err)
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return acct, false, fmt.Errorf("the machine's session user %q: uid %q", name, u.Uid)
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return acct, false, fmt.Errorf("the machine's session user %q: gid %q", name, u.Gid)
	}
	if uid == 0 {
		return acct, false, fmt.Errorf("the machine's session user %q is root (uid 0)", name)
	}
	acct = sessionAccount{name: name, uid: uint32(uid), gid: uint32(gid), home: u.HomeDir}
	if ids, err := u.GroupIds(); err == nil {
		for _, g := range ids {
			if n, err := strconv.ParseUint(g, 10, 32); err == nil {
				acct.groups = append(acct.groups, uint32(n))
			}
		}
	}
	return acct, true, nil
}

// readRootsOwn reads a small file only if it and its directory are what
// sessionUserOwner (root) alone could have written: neither a link, both
// owned by it, neither writable by group or others.
func readRootsOwn(p string) ([]byte, error) {
	for _, q := range []string{filepath.Dir(p), p} {
		fi, err := os.Lstat(q)
		if err != nil {
			return nil, err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%s is a link", q)
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != sessionUserOwner {
			return nil, fmt.Errorf("%s is not root's own", q)
		}
		if fi.Mode().Perm()&0o022 != 0 {
			return nil, fmt.Errorf("%s is writable by others than root (%v)", q, fi.Mode().Perm())
		}
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", p)
	}
	return io.ReadAll(io.LimitReader(f, 4<<10))
}

// asSessionUser makes cmd, a session about to start, run as the machine's
// session user (machineSessionUser): its uid, gid and groups, and its HOME,
// USER and LOGNAME. Anywhere else nothing changes; a file naming a user the
// machine does not have refuses the session, so it never starts as root by
// mistake. Call it after prepareHandshake, which sets cmd.SysProcAttr.
func asSessionUser(cmd *exec.Cmd) error {
	acct, ok, err := machineSessionUser()
	if !ok {
		return err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: acct.uid, Gid: acct.gid, Groups: acct.groups}
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	// Its own ~/.local/bin first on its PATH (what it installs, npm's and
	// pip's), for it alone: never on reminal's own, which is root's.
	path := "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok && v != "" {
			path = v
		}
	}
	if own := filepath.Join(acct.home, ".local", "bin"); !slices.Contains(filepath.SplitList(path), own) {
		path = own + string(os.PathListSeparator) + path
	}
	cmd.Env = withEnv(env, "HOME="+acct.home, "USER="+acct.name, "LOGNAME="+acct.name, "PATH="+path)
	return nil
}

// withEnv is env with each of set's keys set to its value (the old one
// dropped).
func withEnv(env []string, set ...string) []string {
	drop := map[string]bool{}
	for _, kv := range set {
		k, _, _ := strings.Cut(kv, "=")
		drop[k] = true
	}
	out := make([]string, 0, len(env)+len(set))
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); !drop[k] {
			out = append(out, kv)
		}
	}
	return append(out, set...)
}

// spawnHome is the home a new session's "~" means: its session user's, where
// the machine runs sessions as one (machineSessionUser), else this process's.
func spawnHome() (string, error) {
	acct, ok, err := machineSessionUser()
	if err != nil {
		return "", err
	}
	if ok && acct.home != "" {
		return acct.home, nil
	}
	return os.UserHomeDir()
}

// spawnDirOpenable says whether a session started now could list and enter
// dir (a folder, its links resolved): checked as the user it runs as. Where
// the machine runs sessions as a session user, that is by each folder's
// owner, group and mode — dir listable and enterable, each folder above it
// enterable — as the kernel will judge the start; else by access(2), as this
// process.
func spawnDirOpenable(dir string) bool {
	acct, ok, err := machineSessionUser()
	if err != nil {
		return false
	}
	if !ok {
		return syscall.Access(dir, 0o4|0o1) == nil // R_OK|X_OK
	}
	return acct.openable(dir)
}

// openable says whether acct could list and enter dir: dir listable and
// enterable, each folder above it enterable, by owner, group and mode.
func (acct sessionAccount) openable(dir string) bool {
	want := fs.FileMode(0o5) // the folder itself: read and enter
	for p := dir; ; p = filepath.Dir(p) {
		if !acct.may(p, want) {
			return false
		}
		if p == filepath.Dir(p) {
			return true
		}
		want = 0o1 // each folder above it: enter
	}
}

// may says whether acct has the rights want (as "other"'s bits: 4 read,
// 2 write, 1 enter) on p, by its owner, group and mode.
func (acct sessionAccount) may(p string, want fs.FileMode) bool {
	fi, err := os.Stat(p)
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return acct.mayBy(st.Uid, st.Gid, fi.Mode().Perm(), want)
}

// mayBy is may for a file of owner uid, group gid and permissions perm.
func (acct sessionAccount) mayBy(uid, gid uint32, perm, want fs.FileMode) bool {
	switch {
	case uid == acct.uid:
		return perm>>6&want == want
	case gid == acct.gid || slices.Contains(acct.groups, gid):
		return perm>>3&want == want
	}
	return perm&want == want
}

// chownMadeDir gives a folder a spawn just made to the machine's session user,
// so a root host never leaves a root-owned folder in that user's home. Where
// the machine does not run sessions as a session user it does nothing. Lchown
// (not Chown) so a final component that is somehow a link is never followed.
func chownMadeDir(p string) error {
	acct, ok, err := machineSessionUser()
	if err != nil || !ok {
		return err
	}
	return os.Lchown(p, int(acct.uid), int(acct.gid))
}

// spawnAsSessionUser says whether a session started now runs as the machine's
// session user (machineSessionUser).
func spawnAsSessionUser() bool {
	_, ok, _ := machineSessionUser()
	return ok
}

// runsAsMachineSessionUser says whether this process — not root — runs as
// the user this machine names its session user (sessionUserFile, read as
// strictly as machineSessionUser reads it: root's own, writable by no one
// else, never a link): a session root's reminal runs for the machine. On a
// person's own computer (no such file, or another user named) it is not.
func runsAsMachineSessionUser() bool {
	if geteuid() == 0 {
		return false
	}
	b, err := readRootsOwn(sessionUserPath)
	if err != nil {
		return false
	}
	name, _, _ := strings.Cut(string(b), "\n")
	name = strings.TrimSpace(name)
	if name == "" || name == "root" || !sessionUserNameRe.MatchString(name) {
		return false
	}
	me, err := currentUserName()
	return err == nil && me == name
}

// currentUserName is the name of the user this process runs as (a test's
// own stand-in).
var currentUserName = func() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.Username, nil
}
