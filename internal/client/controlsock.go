// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Where a session's control socket lives.
//
// It used to be ~/.reminal/agent-<pid>.sock. A unix socket's path may be at
// most 104 bytes (macOS) or 108 (Linux, Windows), so a session whose home
// folder has a long path could not listen at all: speak, the browser tools,
// request_secret and every `reminal` command that reaches a session stopped
// working, with nothing said but "not private".
//
// On Linux and macOS it is now <controlRuntimeBase>/reminal-<uid>/a<pid>.sock
// (/tmp/reminal-501/a12345.sock): short whatever the home folder. The folder
// is made 0700 and used only while it is this user's alone (listenPrivate
// refuses a link, another user's folder, or one open to others), and a
// client dials there only after the same check. /tmp and not
// $XDG_RUNTIME_DIR: every client must find the socket where the session put
// it, and a client's environment (sudo, cron, ssh, root's daemon looking for
// a session user's session) does not always carry the session's
// XDG_RUNTIME_DIR; a per-login runtime folder is also removed at logout,
// while sessions live on. Where that folder cannot be used, the session
// listens in ~/.reminal as before, if the path fits.
//
// Clients look in both places, so sessions started by a reminal from
// before this (they keep running the binary they started with) are still
// reached. Windows keeps ~/.reminal: its home paths are short and its
// folders are governed by their access control.

// controlRuntimeBase is the folder the per-user runtime folder is made in.
// A test's own.
var controlRuntimeBase = "/tmp"

// controlSockMax is the longest socket path the system takes.
func controlSockMax() int {
	if runtime.GOOS == "darwin" {
		return 103 // 104 with its NUL
	}
	return 107
}

// controlRuntimeDir is this user's runtime folder for control sockets, or
// "" where there is none (Windows).
func controlRuntimeDir() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return filepath.Join(controlRuntimeBase, "reminal-"+strconv.Itoa(os.Geteuid()))
}

// controlSockName is a session's socket name in the runtime folder.
func controlSockName(pid int) string { return "a" + strconv.Itoa(pid) + ".sock" }

// legacyControlSockName is its name in ~/.reminal, as reminal before the
// runtime folder named it.
func legacyControlSockName(pid int) string { return fmt.Sprintf("agent-%d.sock", pid) }

// legacyControlSockPath is a session's socket in ~/.reminal.
func legacyControlSockPath(pid int) (string, error) {
	dir, err := reminalDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, legacyControlSockName(pid)), nil
}

// controlSockPath is where a session started by this binary listens first:
// in the runtime folder, or (Windows) in ~/.reminal.
func controlSockPath(pid int) (string, error) {
	if dir := controlRuntimeDir(); dir != "" {
		return filepath.Join(dir, controlSockName(pid)), nil
	}
	return legacyControlSockPath(pid)
}

// controlSockCandidates are where a client looks for session pid's socket,
// in order: the runtime folder (only while it is this user's alone), then
// ~/.reminal (where a session from before the runtime folder listens).
func controlSockCandidates(pid int) []string {
	var out []string
	if dir := controlRuntimeDir(); dir != "" && dirIsPrivate(dir) == nil {
		out = append(out, filepath.Join(dir, controlSockName(pid)))
	}
	if p, err := legacyControlSockPath(pid); err == nil {
		out = append(out, p)
	}
	for _, p := range out {
		refuseRealSocket(p)
	}
	return out
}

// ControlSocket is one session's control socket found on this machine.
type ControlSocket struct {
	PID  int
	Path string
}

// ControlSockets lists every session control socket of this user's: in the
// runtime folder (while it is this user's alone) and in ~/.reminal. A pid
// found in both is listed once, at the runtime folder's.
func ControlSockets() []ControlSocket {
	var out []ControlSocket
	seen := map[int]bool{}
	add := func(dir, prefix string) {
		refuseRealSocket(dir)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".sock") {
				continue
			}
			pid, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".sock"))
			if err != nil || pid <= 0 || seen[pid] {
				continue
			}
			seen[pid] = true
			out = append(out, ControlSocket{PID: pid, Path: filepath.Join(dir, name)})
		}
	}
	if dir := controlRuntimeDir(); dir != "" && dirIsPrivate(dir) == nil {
		add(dir, "a")
	}
	if dir, err := reminalDir(); err == nil {
		add(dir, "agent-")
	}
	return out
}

// listenControlSocket listens for session pid: in the runtime folder, else
// in ~/.reminal where the path fits. On failure it returns the folder it
// tried first (for the person to look at) and why.
func listenControlSocket(pid int) (ln net.Listener, path, tried string, err error) {
	var firstErr error
	if dir := controlRuntimeDir(); dir != "" {
		tried = dir
		p := filepath.Join(dir, controlSockName(pid))
		if ln, err := listenPrivate(p, true); err == nil {
			return ln, p, dir, nil
		} else {
			firstErr = err
		}
	}
	old, err := legacyControlSockPath(pid)
	if err != nil {
		if firstErr == nil {
			firstErr = err
		}
		return nil, "", tried, firstErr
	}
	if tried == "" {
		tried = filepath.Dir(old)
	}
	if len(old) > controlSockMax() {
		if firstErr == nil {
			firstErr = fmt.Errorf("the socket's path in %s is %d characters, past the %d this system takes", filepath.Dir(old), len(old), controlSockMax())
		}
		return nil, "", tried, firstErr
	}
	ln, err = listenPrivate(old, true)
	if err != nil {
		if firstErr == nil {
			firstErr = err
		}
		return nil, "", tried, firstErr
	}
	return ln, old, filepath.Dir(old), nil
}

// controlFailLines are the two lines the person sees in the session's
// terminal when its control socket could not start: what stopped working
// and why, then what to do. dir is the folder tried.
func controlFailLines(dir string, reason error) (string, string) {
	why := "unknown"
	if reason != nil {
		why = reason.Error()
	}
	first := "reminal: agents in this session can't speak, use the browser tools or ask for keys, because its control channel couldn't start (" + why + ")."
	second := "Restart this session to try again. If it keeps happening, check that " + dir + " can be written to."
	if dir == "" || strings.Contains(why, dir) {
		second = "Restart this session to try again. If it keeps happening, check that folder's permissions."
	}
	return first, second
}

// keepControlSocketFresh touches the socket and its folder every hour until
// stop: a system that clears old files from /tmp (systemd-tmpfiles, macOS's
// daily clean-up) judges them by their times, and a session lives for weeks.
func keepControlSocketFresh(path string, stop <-chan struct{}) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			now := time.Now()
			_ = os.Chtimes(path, now, now)
			_ = os.Chtimes(filepath.Dir(path), now, now)
		}
	}
}

// errNoControlSocket: no control socket of that session's was found.
var errNoControlSocket = errors.New("no control socket found for that session")
