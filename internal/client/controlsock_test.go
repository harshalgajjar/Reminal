// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// runtimeBase points the runtime folder's parent at a fresh short folder
// for this test.
func runtimeBase(t *testing.T) string {
	t.Helper()
	base, err := os.MkdirTemp("", "rb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	was := controlRuntimeBase
	controlRuntimeBase = base
	t.Cleanup(func() { controlRuntimeBase = was })
	return base
}

func shortTestHome(t *testing.T) string {
	t.Helper()
	home, err := os.MkdirTemp("", "h")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	return home
}

// A runtime folder that is a link, open to others, or another user's is
// refused: the session listens in ~/.reminal instead, nothing is put in
// that folder, and no client dials into it (a socket planted there is not
// reached).
func TestARuntimeFolderNotTheUsersAloneIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no runtime folder on Windows")
	}
	for _, c := range []struct {
		name string
		make func(t *testing.T, dir string)
	}{
		{"a link", func(t *testing.T, dir string) {
			target := t.TempDir()
			if err := os.Symlink(target, dir); err != nil {
				t.Fatal(err)
			}
		}},
		{"open to everyone", func(t *testing.T, dir string) {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0o777); err != nil {
				t.Fatal(err)
			}
		}},
		{"another user's", func(t *testing.T, dir string) {
			if os.Geteuid() != 0 {
				t.Skip("making a folder another user's needs root")
			}
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chown(dir, 12345, 12345); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := runtimeBase(t)
			shortTestHome(t)
			dir := filepath.Join(base, "reminal-"+strconv.Itoa(os.Geteuid()))
			c.make(t, dir)
			// A socket planted in that folder, as if it were this session's.
			planted := filepath.Join(dir, controlSockName(os.Getpid()))
			if pl, err := net.Listen("unix", planted); err == nil {
				t.Cleanup(func() { pl.Close() })
				go func() {
					for {
						cn, err := pl.Accept()
						if err != nil {
							return
						}
						_, _ = bufio.NewReader(cn).ReadString('\n')
						_, _ = fmt.Fprintln(cn, "ok planted")
						cn.Close()
					}
				}()
			}
			a := &Agent{}
			t.Cleanup(a.listenControl())
			reply, err := askControl(os.Getpid(), "no-such-verb")
			if err != nil {
				t.Fatalf("the session, refused its runtime folder, could not be reached in ~/.reminal: %v", err)
			}
			if strings.Contains(reply, "planted") {
				t.Fatal("a client dialled a socket in a folder that is not the user's alone")
			}
			if !strings.Contains(reply, "unknown command") {
				t.Fatalf("reply %q", reply)
			}
			legacy, _ := legacyControlSockPath(os.Getpid())
			if _, err := os.Stat(legacy); err != nil {
				t.Errorf("the session is not listening in ~/.reminal: %v", err)
			}
			for _, s := range ControlSockets() {
				if filepath.Dir(s.Path) == dir {
					t.Errorf("a socket in the refused folder was listed: %s", s.Path)
				}
			}
		})
	}
}

// The control: a runtime folder that is the user's alone is used, made
// 0700, and the socket in it is short and listed.
func TestARuntimeFolderTheUsersAloneIsUsed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no runtime folder on Windows")
	}
	base := runtimeBase(t)
	shortTestHome(t)
	a := &Agent{}
	t.Cleanup(a.listenControl())
	dir := filepath.Join(base, "reminal-"+strconv.Itoa(os.Geteuid()))
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("runtime folder %v %v", fi, err)
	}
	sock := filepath.Join(dir, controlSockName(os.Getpid()))
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("no socket in the runtime folder: %v", err)
	}
	found := false
	for _, s := range ControlSockets() {
		if s.Path == sock && s.PID == os.Getpid() {
			found = true
		}
	}
	if !found {
		t.Error("the runtime folder's socket is not listed")
	}
	if reply, err := askControl(os.Getpid(), "no-such-verb"); err != nil || !strings.Contains(reply, "unknown command") {
		t.Fatalf("not reached: %q %v", reply, err)
	}
}

// The two signed lines, in both forms.
func TestControlFailLines(t *testing.T) {
	first, second := controlFailLines("/tmp/reminal-501", errors.New("bind: address already in use"))
	if first != "reminal: agents in this session can't speak, use the browser tools or ask for keys, because its control channel couldn't start (bind: address already in use)." {
		t.Errorf("first line: %q", first)
	}
	if second != "Restart this session to try again. If it keeps happening, check that /tmp/reminal-501 can be written to." {
		t.Errorf("second line: %q", second)
	}
	_, second = controlFailLines("/tmp/reminal-501", errors.New("/tmp/reminal-501: could not be made private: the folder is another user's"))
	if second != "Restart this session to try again. If it keeps happening, check that folder's permissions." {
		t.Errorf("second line when the reason names the folder: %q", second)
	}
}

// Listening that fails puts both lines in the session's terminal, naming
// the real folder tried.
func TestAControlChannelThatCannotStartSaysSo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no runtime folder on Windows")
	}
	base := runtimeBase(t)
	longHome(t, 300) // ~/.reminal too long to fall back to
	// The runtime folder's name taken by a plain file: it cannot be made.
	dir := filepath.Join(base, "reminal-"+strconv.Itoa(os.Geteuid()))
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.CreateTemp("", "out")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close(); os.Remove(f.Name()) })
	old := os.Stdout
	os.Stdout = f
	a := &Agent{}
	stop := a.listenControl()
	os.Stdout = old
	t.Cleanup(stop)
	out, _ := os.ReadFile(f.Name())
	s := string(out)
	if !strings.Contains(s, "reminal: agents in this session can't speak, use the browser tools or ask for keys, because its control channel couldn't start (") {
		t.Fatalf("no first line: %q", s)
	}
	if !strings.Contains(s, "Restart this session to try again. If it keeps happening, check that") {
		t.Fatalf("no second line: %q", s)
	}
	if !strings.Contains(s, dir) {
		t.Errorf("the folder tried (%s) is not named: %q", dir, s)
	}
}
