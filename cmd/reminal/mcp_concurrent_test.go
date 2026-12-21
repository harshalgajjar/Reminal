// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// slowToolServer runs the whole server on pipes with one extra tool, "slow",
// that is not in the real list: it returns only once release is closed. Every
// other name goes to the real tools. It returns a way to write a request line,
// the server's output lines, and a stop that closes stdin and waits for the
// server to return.
func slowToolServer(t *testing.T, release <-chan struct{}) (write func(string), lines <-chan map[string]any, stop func()) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(bootVersionEnv, "")
	t.Setenv(reloadedEnv, "")
	// Stopping lets a slow call still running go, so a test that fails part
	// way still ends with the server stopped.
	abort := make(chan struct{})
	oldRun := mcpRunTool
	mcpRunTool = func(srv *mcpServer, name string, args map[string]any) ([]any, string, error) {
		if name == "slow" {
			select {
			case <-release:
			case <-abort:
			}
			return nil, "slow done", nil
		}
		return oldRun(srv, name, args)
	}
	t.Cleanup(func() {
		mcpRunTool = oldRun
		mcpIdle = maybeReexec
		toolsListServed.Store(false)
		cacheReuseWarned.Store(false)
	})

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{})
	go func() { _ = serveMCP(inR, outW); _ = outW.Close(); close(served) }()

	out := make(chan map[string]any, 64)
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 0, 1<<20), 8<<20)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				m = map[string]any{"broken": sc.Text()}
			}
			out <- m
		}
		close(out)
	}()
	write = func(line string) {
		t.Helper()
		if _, err := fmt.Fprintln(inW, line); err != nil {
			t.Fatal(err)
		}
	}
	stop = func() {
		_ = inW.Close()
		close(abort)
		select {
		case <-served:
		case <-time.After(10 * time.Second):
			t.Fatal("the server did not stop after stdin closed")
		}
	}
	return write, out, stop
}

// nextLine waits for the server's next line, failing the test after wait.
func nextLine(t *testing.T, lines <-chan map[string]any, wait time.Duration) map[string]any {
	t.Helper()
	select {
	case m, ok := <-lines:
		if !ok {
			t.Fatal("the server closed its output")
		}
		if b, bad := m["broken"]; bad {
			t.Fatalf("not a JSON line: %v", b)
		}
		return m
	case <-time.After(wait):
		t.Fatal("nothing from the server")
	}
	return nil
}

func lineID(m map[string]any) int {
	id, _ := m["id"].(float64)
	return int(id)
}

// A tool call that takes a long time does not hold up the requests sent
// after it: a ping and another tool call are both answered while it runs,
// and it is answered too once it ends.
func TestASlowToolCallDoesNotHoldUpLaterRequests(t *testing.T) {
	release := make(chan struct{})
	write, lines, stop := slowToolServer(t, release)
	defer stop()

	write(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow","arguments":{}}}`)
	write(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	write(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`)

	seen := map[int]bool{}
	for len(seen) < 2 {
		m := nextLine(t, lines, 5*time.Second)
		if lineID(m) == 1 {
			t.Fatal("the slow call was answered before it was let go")
		}
		seen[lineID(m)] = true
	}
	if !seen[2] || !seen[3] {
		t.Fatalf("want the ping (2) and the fast call (3) answered while the slow one runs, got %v", seen)
	}
	close(release)
	if m := nextLine(t, lines, 5*time.Second); lineID(m) != 1 {
		t.Fatalf("want the slow call's answer once it ends, got %v", m)
	}
}

// A call that carries a progress token is kept alive with progress
// notifications, counting up, until it returns, and none follow its result.
// A call without a token gets none.
func TestALongCallWithAProgressTokenSendsProgress(t *testing.T) {
	oldEvery := mcpProgressEvery
	mcpProgressEvery = 20 * time.Millisecond
	defer func() { mcpProgressEvery = oldEvery }()

	t.Run("with a token", func(t *testing.T) {
		release := make(chan struct{})
		write, lines, stop := slowToolServer(t, release)
		defer stop()
		write(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"slow","arguments":{},"_meta":{"progressToken":"tok-1"}}}`)
		last := 0.0
		for i := 0; i < 3; i++ {
			m := nextLine(t, lines, 5*time.Second)
			if m["method"] != "notifications/progress" {
				t.Fatalf("want a progress notification while the call runs, got %v", m)
			}
			p, _ := m["params"].(map[string]any)
			if p["progressToken"] != "tok-1" {
				t.Fatalf("progress carries token %v, want the call's own", p["progressToken"])
			}
			n, _ := p["progress"].(float64)
			if n <= last {
				t.Fatalf("progress went from %v to %v; it must count up", last, n)
			}
			last = n
		}
		close(release)
		for {
			m := nextLine(t, lines, 5*time.Second)
			if lineID(m) == 7 {
				break
			}
			if m["method"] != "notifications/progress" {
				t.Fatalf("unexpected line before the result: %v", m)
			}
		}
		write(`{"jsonrpc":"2.0","id":8,"method":"ping"}`)
		if m := nextLine(t, lines, 5*time.Second); lineID(m) != 8 {
			t.Fatalf("progress went on after the result: %v", m)
		}
	})

	// Claude Code sends the token as a number (the request's own id), and
	// takes progress only with exactly that token: it is sent back as it
	// came, a number, never turned into a string.
	t.Run("with a number for a token", func(t *testing.T) {
		release := make(chan struct{})
		write, lines, stop := slowToolServer(t, release)
		defer stop()
		write(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"slow","arguments":{},"_meta":{"claudecode/toolUseId":"toolu_x","progressToken":2}}}`)
		m := nextLine(t, lines, 5*time.Second)
		p, _ := m["params"].(map[string]any)
		if m["method"] != "notifications/progress" || p["progressToken"] != float64(2) {
			t.Fatalf("want progress with the number 2 for its token, got %v", m)
		}
		close(release)
	})

	t.Run("without a token", func(t *testing.T) {
		release := make(chan struct{})
		write, lines, stop := slowToolServer(t, release)
		defer stop()
		write(`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"slow","arguments":{}}}`)
		time.Sleep(10 * mcpProgressEvery)
		close(release)
		if m := nextLine(t, lines, 5*time.Second); lineID(m) != 9 {
			t.Fatalf("a call with no progress token got %v before its result", m)
		}
	})
}

// A newly installed binary is never swapped in while a tool call is running,
// however long the reader sits idle meanwhile; once the call has answered,
// the swap happens at the next idle moment.
func TestNoSwapWhileAToolCallIsRunning(t *testing.T) {
	oldWait, oldExec := mcpIdleWait, mcpExec
	mcpIdleWait = 20 * time.Millisecond
	var execs atomic.Int32
	mcpExec = func(string, []string, []string) { execs.Add(1) }
	defer func() {
		mcpIdleWait, mcpExec = oldWait, oldExec
		binarySwapped.Store(false)
	}()

	release := make(chan struct{})
	write, lines, stop := slowToolServer(t, release)
	defer stop()
	write(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow","arguments":{}}}`)
	binarySwapped.Store(true)
	time.Sleep(15 * mcpIdleWait)
	if n := execs.Load(); n != 0 {
		t.Fatalf("swapped onto the new binary %d time(s) with a call running", n)
	}
	close(release)
	if m := nextLine(t, lines, 5*time.Second); lineID(m) != 1 {
		t.Fatalf("want the slow call's answer, got %v", m)
	}
	deadline := time.Now().Add(5 * time.Second)
	for execs.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("never swapped once the call had answered")
		}
		time.Sleep(mcpIdleWait)
	}
}
