// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// NudgeServiceDownExit is the exit status of `reminal daemon --nudge` when
// the reminal service is installed but not answering.
const NudgeServiceDownExit = 3

// tellDirectoryHostsAsUser is TellDirectoryHosts for root (sudo): it runs
// `reminal daemon --nudge` as the person who ran sudo (SUDO_USER), with their
// uid, gid, groups and home, so the session records it reads and the sockets
// it dials are looked up as them, under their own permissions, never by root.
// With no such person (SUDO_USER unset, or root, or not a user here), nobody
// is told and nothing is said about the service.
func tellDirectoryHostsAsUser() (serviceDown bool) {
	// Its one line (that it waits for the service) goes to this terminal.
	code, err := RunAsPerson(15*time.Second, "daemon", "--nudge")
	return err == nil && code == NudgeServiceDownExit
}

// ActingForAPerson reports whether this process runs as root on behalf of
// the person who ran sudo: what is that person's (their session records,
// their sockets) is then done by RunAsPerson, never by root.
func ActingForAPerson() bool { return os.Geteuid() == 0 }

// errNoPerson: root with no person to act for (SUDO_USER unset, or root, or
// not a user here).
var errNoPerson = errors.New("there is no person to act for (run it as yourself, or through sudo)")

// RunAsPerson runs this reminal with args as the person who ran sudo
// (SUDO_USER): their uid, gid, groups and home, an environment made from
// nothing (asUserEnv), its output on this terminal, for up to timeout. It
// returns the child's exit status; an error when it could not be run at all
// (errNoPerson, or the program could not be started).
func RunAsPerson(timeout time.Duration, args ...string) (int, error) {
	u, err := targetUser()
	if err != nil || u.HomeDir == "" {
		return 0, errNoPerson
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil || uid == 0 {
		return 0, errNoPerson
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return 0, errNoPerson
	}
	var groups []uint32
	if ids, err := u.GroupIds(); err == nil {
		for _, s := range ids {
			if g, err := strconv.ParseUint(s, 10, 32); err == nil {
				groups = append(groups, uint32(g))
			}
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = "/"
	cmd.Env = asUserEnv(u.HomeDir, u.Username)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groups}}
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	if err != nil {
		return 0, err
	}
	return 0, nil
}

// asUserEnv is the whole environment of the child run as the person, made
// from nothing: their HOME, USER and LOGNAME, and a fixed system PATH. Not
// root's environment less some names: under `sudo -E` that would carry the
// caller's XDG_RUNTIME_DIR, TMPDIR or REMINAL_* settings in. What the child
// looks up is under HOME (~/.reminal: session records, agent-<pid>.sock,
// notes.sock, daemon.pid) or in the system's user database (the service
// files, via the uid); none of it reads XDG_RUNTIME_DIR or TMPDIR.
func asUserEnv(home, name string) []string {
	return []string{
		"HOME=" + home,
		"USER=" + name,
		"LOGNAME=" + name,
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin",
	}
}
