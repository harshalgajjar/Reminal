// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build linux

package client

import (
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"reminal/internal/session"
)

// A machine that runs its sessions as a session user (machineSessionUser)
// keeps their records and control sockets where that user's sessions put
// them: its own ~/.reminal, not the home of the reminal (root) that lists,
// finds or drives them. These read them there, as that user's — a less
// trusted user than root, who could put a link or a file of its own in their
// place — so nothing it put there can steer root elsewhere:
//
//   - its ~/.reminal is opened from "/" one folder at a time, never through
//     a link, and must be a folder of that user's;
//   - a record counts only as a plain file of that user's (not a link), its
//     process a live reminal session host running as that user (this very
//     binary, --headless);
//   - a control socket only as a socket of that user's (not a link), its
//     process the same, and it is connected to through the socket it was
//     checked as (/proc/self/fd), never by its path again.
//
// Linux only (/proc): elsewhere a machine names no session user's sessions.

func init() { session.OtherActive = sessionUserActive }

// sessionHostExe is this binary, as a session host's /proc/<pid>/exe names
// it (a test's own stand-in).
var sessionHostExe = func() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// sessionUserActive is the records of the running sessions of the machine's
// session user, where reminal runs as root and the machine names one; none
// otherwise.
func sessionUserActive() []session.Active {
	acct, ok, err := machineSessionUser()
	if err != nil || !ok {
		return nil
	}
	return sessionUserActiveOf(acct)
}

// sessionUserActiveOf is acct's running sessions' records, as acct's own.
func sessionUserActiveOf(acct sessionAccount) []session.Active {
	fd, err := openSessionDir(acct)
	if err != nil {
		return nil
	}
	dir := os.NewFile(uintptr(fd), filepath.Join(acct.home, ".reminal"))
	defer dir.Close()
	// At most sessionUserRecordsMax records read, the folder read in chunks:
	// however many the user puts there, root's listing costs no more. One
	// record for each live session host: the newest of those naming it.
	byPID := map[int]session.Active{}
	read := 0
	for read < sessionUserRecordsMax {
		names, err := dir.Readdirnames(sessionUserReadChunk)
		for _, name := range names {
			if read >= sessionUserRecordsMax {
				break
			}
			if !strings.HasPrefix(name, "active-") || !strings.HasSuffix(name, ".json") {
				continue
			}
			read++
			if sessionUserRecordRead != nil {
				sessionUserRecordRead(name)
			}
			a, ok := readSessionUserRecord(fd, name, acct)
			if was, seen := byPID[a.PID]; ok && (!seen || a.StartedAt.After(was.StartedAt)) {
				byPID[a.PID] = a
			}
		}
		if err != nil || len(names) == 0 {
			break
		}
	}
	out := make([]session.Active, 0, len(byPID))
	for _, a := range byPID {
		out = append(out, a)
	}
	return out
}

// sessionUserRecordsMax caps the session user's records read in one listing;
// sessionUserReadChunk is how many names its folder is read in at a time.
var sessionUserRecordsMax = 256

const sessionUserReadChunk = 128

// sessionUserRecordRead, set by a test, hears each record read.
var sessionUserRecordRead func(name string)

// openSessionDir opens acct's ~/.reminal from "/" one folder at a time, never
// through a link (O_NOFOLLOW), and says it only if it is a folder of acct's.
func openSessionDir(acct sessionAccount) (int, error) {
	if !filepath.IsAbs(acct.home) {
		return -1, errors.New("session user's home is not absolute")
	}
	p := filepath.Join(filepath.Clean(acct.home), ".reminal")
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for _, part := range strings.Split(strings.Trim(p, "/"), "/") {
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Uid != acct.uid {
		unix.Close(fd)
		return -1, errors.New("not the session user's own")
	}
	return fd, nil
}

// readSessionUserRecord is the record name in the folder dirfd, if it is one
// of acct's: a plain file of acct's (not a link), whose process is a live
// session host of acct's.
func readSessionUserRecord(dirfd int, name string, acct sessionAccount) (session.Active, bool) {
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return session.Active{}, false
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != acct.uid || st.Size > session.MaxActiveRecord {
		return session.Active{}, false
	}
	data, err := io.ReadAll(io.LimitReader(f, session.MaxActiveRecord+1))
	if err != nil || len(data) > session.MaxActiveRecord {
		return session.Active{}, false
	}
	a, err := session.ParseActiveRecord(data)
	if err != nil || !a.Alive() || !isSessionHostOf(a.PID, acct) {
		return session.Active{}, false
	}
	// Its shell only if it is that user's and inside its session (the host or
	// a process under it): a record must never make a process outside it —
	// root's own — look like it is in the user's session (session.Enclosing).
	if a.ShellPID != 0 && !(procOwnedBy(a.ShellPID, acct.uid) && descendsFrom(a.ShellPID, a.PID)) {
		a.ShellPID, a.ShellIdent = 0, ""
	}
	return *a, true
}

// procOwnedBy says whether process pid runs as uid (the owner of /proc/<pid>).
func procOwnedBy(pid int, uid uint32) bool {
	var st unix.Stat_t
	return pid > 0 && unix.Stat("/proc/"+strconv.Itoa(pid), &st) == nil && st.Uid == uid
}

// descendsFrom says whether process pid is ancestor or under it, by its parents
// in /proc/<pid>/stat (at most 64 of them).
func descendsFrom(pid, ancestor int) bool {
	for i := 0; i < 64 && pid > 1; i++ {
		if pid == ancestor {
			return true
		}
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return false
		}
		// "pid (comm) state ppid …": the comm may hold spaces and parens.
		s := string(b)
		j := strings.LastIndexByte(s, ')')
		if j < 0 {
			return false
		}
		f := strings.Fields(s[j+1:])
		if len(f) < 2 {
			return false
		}
		if pid, err = strconv.Atoi(f[1]); err != nil {
			return false
		}
	}
	return pid == ancestor
}

// isSessionHostOf says whether pid is a running reminal session host of
// acct's: its process running as acct, this very binary, --headless.
func isSessionHostOf(pid int, acct sessionAccount) bool {
	if pid <= 0 {
		return false
	}
	proc := "/proc/" + strconv.Itoa(pid)
	var st unix.Stat_t
	if err := unix.Stat(proc, &st); err != nil || st.Uid != acct.uid {
		return false
	}
	want, err := sessionHostExe()
	if err != nil {
		return false
	}
	cmd, err := os.ReadFile(proc + "/cmdline")
	if err != nil {
		return false
	}
	args := strings.Split(strings.TrimRight(string(cmd), "\x00"), "\x00")
	// This very binary: by its exe link; where root may not read it (a
	// container's root, without CAP_SYS_PTRACE, may not look into another
	// user's process), by its first argument naming the same file. (That
	// one a process of the user could name itself: it would then pass only
	// for that user's own session, root still never steered elsewhere — the
	// folder, file and socket are checked as the user's.)
	switch exe, err := os.Readlink(proc + "/exe"); {
	case err == nil:
		if exe != want {
			return false
		}
	case errors.Is(err, fs.ErrPermission):
		if len(args) == 0 || !sameFileAs(args[0], want) {
			return false
		}
	default:
		return false
	}
	return slices.Contains(args[1:], "--headless")
}

// sameFileAs says whether path names the very file want does.
func sameFileAs(path, want string) bool {
	a, err := os.Stat(path)
	if err != nil {
		return false
	}
	b, err := os.Stat(want)
	return err == nil && os.SameFile(a, b)
}

// sessionUserDial connects to the control socket of pid, if it is a session
// of the machine's session user's (ok false where it is not one to look for:
// no session user, or reminal not root). The socket must be a socket of that
// user's in its own ~/.reminal (not a link), its process a session host of
// that user's; it is connected to through the very socket checked.
func sessionUserDial(pid int, d time.Duration) (net.Conn, bool, error) {
	acct, ok, err := machineSessionUser()
	if err != nil || !ok {
		return nil, false, nil
	}
	return sessionUserDialOf(acct, pid, d)
}

// openSessionRuntimeDir opens the session user's runtime folder for control
// sockets (controlsock.go: <controlRuntimeBase>/reminal-<uid>) without
// following a link, and only if it is that user's alone.
func openSessionRuntimeDir(acct sessionAccount) (int, error) {
	base, err := unix.Open(controlRuntimeBase, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	defer unix.Close(base)
	fd, err := unix.Openat(base, "reminal-"+strconv.FormatUint(uint64(acct.uid), 10), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Uid != acct.uid || st.Mode&0o077 != 0 {
		unix.Close(fd)
		return -1, errors.New("not the session user's own")
	}
	return fd, nil
}

// sessionUserDialOf is sessionUserDial for acct: its runtime folder first,
// then its ~/.reminal (a session started before the runtime folder).
func sessionUserDialOf(acct sessionAccount, pid int, d time.Duration) (net.Conn, bool, error) {
	if dirfd, err := openSessionRuntimeDir(acct); err == nil {
		c, ok, err := sessionUserDialIn(dirfd, controlSockName(pid), acct, pid, d)
		unix.Close(dirfd)
		if err == nil || !errors.Is(err, unix.ENOENT) {
			return c, ok, err
		}
	}
	dirfd, err := openSessionDir(acct)
	if err != nil {
		return nil, true, err
	}
	defer unix.Close(dirfd)
	return sessionUserDialIn(dirfd, legacyControlSockName(pid), acct, pid, d)
}

// sessionUserDialIn dials the socket name in the folder dirfd, if it is the
// session user's own and served by its session pid.
func sessionUserDialIn(dirfd int, name string, acct sessionAccount, pid int, d time.Duration) (net.Conn, bool, error) {
	fd, err := unix.Openat(dirfd, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, true, err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != acct.uid {
		return nil, true, errors.New("not the session user's own socket")
	}
	if !isSessionHostOf(pid, acct) {
		return nil, true, errors.New("not a session of the session user's")
	}
	via := "/proc/self/fd/" + strconv.Itoa(fd)
	var c net.Conn
	if d > 0 {
		c, err = net.DialTimeout("unix", via, d)
	} else {
		c, err = net.Dial("unix", via)
	}
	if err != nil {
		return nil, true, err
	}
	// The very process checked serves it (SO_PEERCRED), as that user: never
	// another listener the user put at its name. What it answers is still
	// that user's word, never trusted as root's.
	if uid, peer, ok := peerCredOf(c); !ok || peer != pid || uid != acct.uid {
		c.Close()
		return nil, true, errors.New("the socket is not served by the session checked")
	}
	return c, true, nil
}

// peerCredOf is the uid and pid of the process at the other end of c.
func peerCredOf(c net.Conn) (uid uint32, pid int, ok bool) {
	uc, isUnix := c.(*net.UnixConn)
	if !isUnix {
		return 0, 0, false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, 0, false
	}
	var cred *unix.Ucred
	var serr error
	if err := raw.Control(func(fd uintptr) { cred, serr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil || serr != nil || cred == nil {
		return 0, 0, false
	}
	return cred.Uid, int(cred.Pid), true
}
