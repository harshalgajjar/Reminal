// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package proc

import (
	"io"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

// TestWaitExitHelper is the process the test below watches: it blocks until
// it is killed. Not a test of its own.
func TestWaitExitHelper(t *testing.T) {
	if os.Getenv("REMINAL_WAITEXIT_HELPER") != "1" {
		t.Skip("helper process")
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	select {}
}

// A process's exit is told as it happens, not before; one already gone is
// told at once.
func TestWaitExitTellsAProcessesExit(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("not watched here")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestWaitExitHelper$")
	cmd.Env = append(os.Environ(), "REMINAL_WAITEXIT_HELPER=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	pid := cmd.Process.Pid
	done, err := WaitExit(pid)
	if err != nil {
		t.Fatalf("watch: %v", err)
	}
	select {
	case <-done:
		t.Fatal("told an exit before the process exited")
	case <-time.After(300 * time.Millisecond):
	}
	_ = cmd.Process.Kill()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the exit was not told")
	}
	_ = cmd.Wait()
	gone, err := WaitExit(pid)
	if err == nil {
		select {
		case <-gone:
		case <-time.After(5 * time.Second):
			t.Fatal("a process already gone was not told at once")
		}
	}
}
