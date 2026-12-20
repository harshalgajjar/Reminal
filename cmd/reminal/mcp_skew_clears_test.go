// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// A server that swapped onto a newer build tells its client the tool list
// changed, and the client lists again. From then on the client's list is this
// build's: the "your client cached its tool list at v<old>" warning was still
// put on every result, for as long as the agent ran, though nothing was stale.
// It said a client that had done exactly what it asked was out of date. It
// holds until the client lists, and no longer; and a later swap is measured
// from the list the client has now, not the one it had first.
func TestTheSkewWarningEndsOnceTheClientListsAgain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(bootVersionEnv, "3.2.38")
	t.Setenv(reloadedEnv, "1")
	oldVersion, oldDisk, oldTicks := version, onDiskReminalVersion, mcpToolsTicks
	version = "3.2.46"
	onDiskReminalVersion = func() string { return "" }
	mcpToolsTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
	t.Cleanup(func() {
		version, onDiskReminalVersion, mcpToolsTicks = oldVersion, oldDisk, oldTicks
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
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 0, 1<<20), 8<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	next := func() string {
		t.Helper()
		select {
		case l := <-lines:
			return l
		case <-time.After(5 * time.Second):
			t.Fatal("nothing from the server")
		}
		return ""
	}
	const skew = "version skew"
	if l := next(); !strings.Contains(l, "notifications/tools/list_changed") {
		t.Fatalf("a reloaded server opens with the notice, got %s", l)
	}
	call := func(id int) string {
		t.Helper()
		fmt.Fprintf(inW, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`+"\n", id)
		return next()
	}
	if l := call(1); !strings.Contains(l, skew) {
		t.Fatalf("before the client lists again its list is the old build's, and is said to be: %s", l)
	}
	fmt.Fprintln(inW, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if l := next(); !strings.Contains(l, `"tools"`) {
		t.Fatalf("tools/list: %.200s", l)
	}
	for id := 3; id <= 4; id++ {
		if l := call(id); strings.Contains(l, skew) {
			t.Fatalf("call %d, after the client listed this build's tools, still says its list is stale: %.400s", id, l)
		}
	}
	if got := os.Getenv(bootVersionEnv); got != "3.2.46" {
		t.Fatalf("a later swap is measured from the list the client has (3.2.46), not %q", got)
	}
	_ = inW.Close()
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not stop")
	}
}
