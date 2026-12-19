// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build linux || darwin

package main

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reminal/internal/client"
	"reminal/internal/session"
)

// isolationChildHome, set, is the stand-in for a person's home this test
// binary was started in by TestATestRunInASessionNeverReachesIt.
const isolationChildHome = "REMINAL_TEST_ISOLATION_CHILD_HOME"

// A test binary run in a reminal session (a person's terminal, an agent's)
// never reaches it. This test is that session: a live record names this
// process, in a stand-in for the person's home, and its control socket
// listens there. It runs this binary as its child with that home as HOME, as
// `go test` run in the session would be, and the child's test of "outside
// a session" (TestRequestSecretOutsideASessionSaysSo), which once found the
// session by the process tree and posted a secret request to it, and its
// guard test: neither may reach the session.
func TestATestRunInASessionNeverReachesIt(t *testing.T) {
	if os.Getenv(isolationChildHome) != "" {
		t.Skip("the child run")
	}
	home, err := os.MkdirTemp("", "h") // short: a socket's path in it must fit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("REMINAL_KEYSTORE", "file")
	if err := session.WriteActive(session.Active{ID: "REAL2345", PID: os.Getpid(), StartedAt: time.Now(), Kind: session.KindShell}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(home, ".reminal", fmt.Sprintf("agent-%d.sock", os.Getpid())))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	reached := make(chan string, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			line, _ := bufio.NewReader(c).ReadString('\n')
			reached <- strings.TrimSpace(line)
			_, _ = c.Write([]byte("error: the session a test ran in\n"))
			c.Close()
		}
	}()

	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-test.v", "-test.count=1",
		"-test.run=^(TestRequestSecretOutsideASessionSaysSo|TestAnIsolatedTestCannotReachTheRealSessions)$")
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k != "HOME" && k != "USERPROFILE" && k != "REMINAL_SESSION" {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "HOME="+home, "USERPROFILE="+home, "REMINAL_KEYSTORE=file",
		isolationChildHome+"="+home, "REMINAL_RELAY=ws://127.0.0.1:1", "REMINAL_WEB=http://127.0.0.1:1")
	out, err := cmd.CombinedOutput()
	ln.Close()
	var lines []string
	for len(reached) > 0 {
		lines = append(lines, <-reached)
	}
	if len(lines) > 0 {
		t.Errorf("a test reached the session it ran in, %d time(s); it said %q", len(lines), lines)
	}
	if err != nil {
		t.Errorf("the child run failed: %v", err)
	}
	for _, name := range []string{"TestRequestSecretOutsideASessionSaysSo", "TestAnIsolatedTestCannotReachTheRealSessions"} {
		if !strings.Contains(string(out), "--- PASS: "+name+" ") {
			t.Errorf("%s did not pass in the child", name)
		}
	}
	if t.Failed() {
		t.Logf("the child's output:\n%s", out)
	}
}

// Run as TestATestRunInASessionNeverReachesIt's child: with HOME set back to
// the home this binary started in (the person's, there a stand-in), reading
// the sessions there or dialling one's socket panics instead.
func TestAnIsolatedTestCannotReachTheRealSessions(t *testing.T) {
	home := os.Getenv(isolationChildHome)
	if home == "" {
		t.Skip("run by TestATestRunInASessionNeverReachesIt")
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	refused := func(what string, f func()) {
		t.Helper()
		defer func() {
			if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), "test isolation") {
				t.Errorf("%s in the real home was not refused (recovered %v)", what, r)
			}
		}()
		f()
	}
	refused("finding the enclosing session", func() {
		if id := enclosingSessionID(); id != "" {
			t.Errorf("found the session it runs in: %s", id)
		}
	})
	refused("dialling the session's socket", func() {
		if c, err := client.DialControl(os.Getppid(), time.Second); err == nil {
			c.Close()
			t.Error("dialled the session it runs in")
		}
	})
}
