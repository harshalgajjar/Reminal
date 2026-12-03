// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// startDirHost runs a directory host until the test ends, and waits for it
// to have stopped before the test's cleanups run (the ones that put package
// state back).
func startDirHost(t *testing.T, isDaemon bool) {
	t.Helper()
	drainDirHostNudge()
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { defer close(done); runDirectoryHost(stop, isDaemon, "test") }()
	t.Cleanup(func() { close(stop); <-done; drainDirHostNudge() })
}

func drainDirHostNudge() {
	select {
	case <-dirHostNudge:
	default:
	}
}

// seemServiceInstalled makes this machine's reminal service look installed
// (or not) for the test.
func seemServiceInstalled(t *testing.T, installed bool) {
	t.Helper()
	f := func() bool { return installed }
	was := serviceInstalledFor.Swap(&f)
	t.Cleanup(func() { serviceInstalledFor.Store(was) })
}

// A machine's first owner is answered at once, not at the next owner
// recheck (a minute): `reminal add owner` wakes the waiting host.
func TestAFirstOwnerIsServedAtOnce(t *testing.T) {
	isolateHome(t)
	startTestRelay(t)
	machinePub, err := MachinePub()
	if err != nil {
		t.Fatal(err)
	}
	startDirHost(t, true)
	// Let the host find no owners and settle into its wait.
	time.Sleep(300 * time.Millisecond)

	id, err := MyOwnerID()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddOwner(id, "self"); err != nil {
		t.Fatal(err)
	}
	// What the daemon's notes socket does with {"cmd":"dirhost"}, which
	// `reminal add owner` sends (TellDirectoryHosts).
	if r := (&notesDaemon{}).dispatch(notesReq{Cmd: "dirhost"}); !r.OK {
		t.Fatalf("dirhost on the notes socket: %+v", r)
	}

	deadline := time.Now().Add(8 * time.Second)
	for {
		if _, qerr := QueryDirectory(machinePub, DirectoryTimeout); qerr == nil {
			return
		} else if time.Now().After(deadline) {
			t.Fatalf("the first owner was not answered within 8s of being added: %v", qerr)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// A session serves its machine while the machine's reminal service is
// installed but not running, and its answer says the service is down, so
// the machine is not silently offline to its owners.
func TestASessionServesWhileTheServiceIsDown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Windows session starts the daemon itself (respawnDaemonAfterUpgrade)")
	}
	isolateHome(t)
	startTestRelay(t)
	seemServiceInstalled(t, true)
	id, err := MyOwnerID()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddOwner(id, "self"); err != nil {
		t.Fatal(err)
	}
	machinePub, err := MachinePub()
	if err != nil {
		t.Fatal(err)
	}
	startDirHost(t, false)

	deadline := time.Now().Add(10 * time.Second)
	for {
		r, qerr := QueryDirectory(machinePub, DirectoryTimeout)
		if qerr == nil {
			if !r.ServiceDown {
				t.Fatal("served with the service down, and the answer does not say so")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("with its service installed but down, the machine was not served: %v", qerr)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// When the daemon comes up, a session serving in its place hands the
// directory over at once: the daemon tells the sessions, and the session lets
// go of the machine's lock.
func TestASessionHandsTheDirectoryToADaemonThatStarts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Windows session starts the daemon itself (respawnDaemonAfterUpgrade)")
	}
	home := isolateHome(t)
	startTestRelay(t)
	seemServiceInstalled(t, true)
	id, err := MyOwnerID()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddOwner(id, "self"); err != nil {
		t.Fatal(err)
	}
	startDirHost(t, false)

	// The session takes the machine's lock.
	deadline := time.Now().Add(10 * time.Second)
	for {
		l, ok := tryLockDirHost()
		if !ok {
			break
		}
		unlockDirHost(l)
		if time.Now().After(deadline) {
			t.Fatal("the session never took the directory")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// A daemon starts: its pid recorded (a stand-in whose args say daemon),
	// then the word to the sessions (control verb "dirhost").
	c := &exec.Cmd{Path: os.Args[0], Args: []string{"reminal", "daemon"}, Env: append(os.Environ(), "REMINAL_TEST_STAND_IN=1")}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	pidFile := filepath.Join(home, ".reminal", "daemon.pid")
	if err := os.MkdirAll(filepath.Dir(pidFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(c.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	if !daemonRunning() {
		t.Fatal("the stand-in daemon does not count as running")
	}
	NudgeDirectoryHost()

	deadline = time.Now().Add(5 * time.Second)
	for {
		if l, ok := tryLockDirHost(); ok {
			unlockDirHost(l)
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the session kept the directory for 5s after a daemon started")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// doctor says when the service is installed but not running.
func TestDoctorSaysTheServiceIsDown(t *testing.T) {
	isolateHome(t)
	seemServiceInstalled(t, true)
	if lvl, msg := checkBackgroundService(); lvl != levelWarn {
		t.Errorf("installed, not running: %v %q, want a warning", lvl, msg)
	}
	seemServiceInstalled(t, false)
	if lvl, msg := checkBackgroundService(); lvl != levelOK {
		t.Errorf("not installed: %v %q, want ok", lvl, msg)
	}
}
