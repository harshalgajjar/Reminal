// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// hunt-1216 (412 on staging, a loaded machine on a slow relay): a move's new
// session failed with "detached reminal didn't report ready within 15s",
// and once `reminal new` with "read handshake: EOF" and nothing more. A
// child alive and still connecting to the relay is waited for past
// spawnHandshakeTimeout, up to spawnHandshakeBound; one that ends first is
// said in its own words.
//
// The children here are shell scripts on the real handshake pipe (fd 3, as
// prepareHandshake hands it), the waits scaled down: spawnHandshakeTimeout
// 1 s, spawnHandshakeBound 4 s.
func fakeChild(t *testing.T, script string) (func(time.Duration, ...recvOpt) (string, error), *exec.Cmd) {
	t.Helper()
	wT, wB := spawnHandshakeTimeout, spawnHandshakeBound
	spawnHandshakeTimeout, spawnHandshakeBound = time.Second, 4*time.Second
	t.Cleanup(func() { spawnHandshakeTimeout, spawnHandshakeBound = wT, wB })
	cmd := exec.Command("sh", "-c", script)
	recv, afterStart, err := prepareHandshake(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		afterStart()
		t.Fatal(err)
	}
	afterStart()
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	return recv, cmd
}

const readyLine = `{"id":"WAIT0001","pin":"","open_url":"x","pid":1}`

// Alive, still connecting (it says so every half second), ready at 2 s:
// past the 1 s timeout. Before: failed at 1 s. Now: waited for, said once.
func TestASpawnStillConnectingPastTheTimeoutIsWaitedFor(t *testing.T) {
	recv, _ := fakeChild(t, `for i in 1 2 3 4; do echo '{"progress":"connecting","id":"WAIT0001"}' >&3; sleep 0.5; done; echo '`+readyLine+`' >&3`)
	var slow atomic.Int32
	start := time.Now()
	line, err := recv(spawnHandshakeTimeout, withSlowNote(func(id string) {
		if id == "WAIT0001" {
			slow.Add(1)
		}
	}))
	if err != nil {
		t.Fatalf("a start alive and still connecting failed after %v: %v", time.Since(start).Round(100*time.Millisecond), err)
	}
	if !strings.Contains(line, `"id":"WAIT0001"`) {
		t.Fatalf("handshake %q", line)
	}
	if slow.Load() != 1 {
		t.Fatalf("still connecting said %d times, want once", slow.Load())
	}
	if SpawnSlowWords != "Still connecting. The new session is running and waiting for the relay." {
		t.Fatalf("the words said while it waits: %q", SpawnSlowWords)
	}
}

// Ended at 0.5 s, before its line: said at once, in its own words (its crash
// file), never a bare EOF, and never waited out to the timeout.
func TestASpawnThatDiesBeforeReadySaysWhyAtOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".reminal", "restore")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "crash-DEAD0001.log"), []byte("# started\npanic: relay key unreadable\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recv, _ := fakeChild(t, `echo '{"progress":"connecting","id":"DEAD0001"}' >&3; sleep 0.5; exit 2`)
	start := time.Now()
	_, err := recv(spawnHandshakeTimeout)
	took := time.Since(start)
	if err == nil {
		t.Fatal("a child that ended was taken as ready")
	}
	if took > 900*time.Millisecond {
		t.Fatalf("a child that ended at 0.5 s was waited on for %v", took.Round(100*time.Millisecond))
	}
	if err.Error() != "The new session ended before it was ready: panic: relay key unreadable" {
		t.Fatalf("its end not said in the signed words with its own reason: %q", err)
	}
}

// Alive and saying it is connecting, never ready: given up at the bound, and
// said so (it may yet come up), not before and not never.
func TestASpawnStillConnectingAtTheBoundIsGivenUp(t *testing.T) {
	recv, _ := fakeChild(t, `while :; do echo '{"progress":"connecting","id":"HANG0001"}' >&3; sleep 0.5; done`)
	start := time.Now()
	_, err := recv(spawnHandshakeTimeout)
	took := time.Since(start)
	if err == nil {
		t.Fatal("a child that never got ready was taken as ready")
	}
	if took < 3500*time.Millisecond || took > 6*time.Second {
		t.Fatalf("given up after %v, want at the bound (4 s)", took.Round(100*time.Millisecond))
	}
	if err.Error() != "Still connecting after 2 minutes. It may still come up; check with: reminal list" {
		t.Fatalf("words: %q", err)
	}
}

// A child says progress lines only when its parent asks (envHandshakeProgress):
// a parent from before takes the first line as the credentials. This parent
// asks.
func TestASpawnParentAsksForProgress(t *testing.T) {
	recv, _ := fakeChild(t, `echo "{\"id\":\"ASK$REMINAL_HS_PROGRESS\"}" >&3`)
	line, err := recv(spawnHandshakeTimeout)
	if err != nil || !strings.Contains(line, `"ASK1"`) {
		t.Fatalf("the child was not asked for progress lines: %q %v", line, err)
	}
}

// A child from before (it says nothing until its line): the timeout, as before.
func TestASpawnThatSaysNothingKeepsTheTimeout(t *testing.T) {
	recv, _ := fakeChild(t, `sleep 3; echo '`+readyLine+`' >&3`)
	start := time.Now()
	_, err := recv(spawnHandshakeTimeout)
	took := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "didn't report ready within") {
		t.Fatalf("a silent child: %v", err)
	}
	if took > 2*time.Second {
		t.Fatalf("a silent child waited on for %v, want the timeout (1 s)", took.Round(100*time.Millisecond))
	}
}
