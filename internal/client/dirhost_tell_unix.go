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
	u, err := targetUser()
	if err != nil || u.HomeDir == "" {
		return false
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil || uid == 0 {
		return false
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return false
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
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "daemon", "--nudge")
	cmd.Dir = "/"
	cmd.Env = asUserEnv(u.HomeDir, u.Username)
	// Its one line (that it waits for the service) goes to this terminal.
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groups}}
	err = cmd.Run()
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == NudgeServiceDownExit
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
