// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package main

import (
	"bufio"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// idleServer runs the whole server on pipes for a client that has done its
// handshake and then says nothing. It returns the request writer and a stop.
func idleServer(t *testing.T) (ask func(id int, method string), stop func()) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(bootVersionEnv, "")
	t.Setenv(reloadedEnv, "")
	t.Cleanup(func() {
		mcpIdle = maybeReexec
		toolsListServed.Store(false)
		cacheReuseWarned.Store(false)
		binarySwapped.Store(false)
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
	answers := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 0, 1<<20), 8<<20)
		for sc.Scan() {
			answers <- sc.Text()
		}
		close(answers)
	}()
	ask = func(id int, method string) {
		t.Helper()
		fmt.Fprintf(inW, `{"jsonrpc":"2.0","id":%d,"method":%q,"params":{}}`+"\n", id, method)
		select {
		case <-answers:
		case <-time.After(5 * time.Second):
			t.Fatalf("no answer to %s", method)
		}
	}
	ask(1, "initialize")
	fmt.Fprintln(inW, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return ask, func() {
		_ = inW.Close()
		select {
		case <-served:
		case <-time.After(5 * time.Second):
			t.Fatal("the server did not stop")
		}
	}
}

// An idle agent's server, per day: the looks at the tool list's inputs (six
// browser manifests read and parsed on macOS), the stats of its own binary, and the wakes of its request reader. Measured with
// every interval scaled down by the same factor, and counted back up to a
// real day at the defaults.
func TestAnIdleServerLooksRarely(t *testing.T) {
	const scale = 1000
	oldLook, oldWait, oldHere, oldStat := toolsWatchInterval, mcpIdleWait, toolsHere, mcpStatSelf
	t.Cleanup(func() {
		toolsWatchInterval, mcpIdleWait, toolsHere, mcpStatSelf = oldLook, oldWait, oldHere, oldStat
	})
	toolsWatchInterval, mcpIdleWait = oldLook/scale, oldWait/scale
	var looks, stats atomic.Int64
	toolsHere = func() bool { looks.Add(1); return false }
	mcpStatSelf = func(p string) (os.FileInfo, error) { stats.Add(1); return os.Stat(p) }

	_, stop := idleServer(t)
	looks.Store(0)
	stats.Store(0)
	lapses := mcpIdleLapses.Load()
	start := time.Now()
	time.Sleep(1200 * time.Millisecond)
	idle := time.Since(start) * scale // the idle time this stands for
	gotLooks, gotStats, gotWakes := looks.Load(), stats.Load(), mcpIdleLapses.Load()-lapses
	stop()

	perDay := func(n int64) int64 { return n * int64(24*time.Hour) / int64(idle) }
	// At most one look every 20 s of idle time, and the reader asleep.
	const budget = int64(24 * time.Hour / (20 * time.Second))
	t.Logf("idle day: %d tool list looks, %d binary stats, %d reader wakes", perDay(gotLooks), perDay(gotStats), perDay(gotWakes))
	if perDay(gotLooks) > budget {
		t.Errorf("tool list looks: %d a day idle, budget %d", perDay(gotLooks), budget)
	}
	if perDay(gotStats) > budget {
		t.Errorf("binary stats: %d a day idle, budget %d", perDay(gotStats), budget)
	}
	if gotWakes != 0 {
		t.Errorf("the request reader woke %d times (%d a day) with nothing to do", gotWakes, perDay(gotWakes))
	}
}

// swapRig stands a second file in for a newly installed binary: the binary
// watch sees the first until swap is called. It counts the swaps the server
// makes (with none made) and gives the server ticks only when the test says.
func swapRig(t *testing.T) (swap func(), execs *atomic.Int32, ticks chan time.Time) {
	t.Helper()
	dir := t.TempDir()
	before, after := dir+"/before", dir+"/after"
	if err := os.WriteFile(before, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(after, []byte("the new build"), 0o600); err != nil {
		t.Fatal(err)
	}
	var swapped atomic.Bool
	execs = &atomic.Int32{}
	ticks = make(chan time.Time)
	oldStat, oldExec, oldTicks := mcpStatSelf, mcpExec, mcpToolsTicks
	t.Cleanup(func() { mcpStatSelf, mcpExec, mcpToolsTicks = oldStat, oldExec, oldTicks })
	mcpStatSelf = func(string) (os.FileInfo, error) {
		if swapped.Load() {
			return os.Stat(after)
		}
		return os.Stat(before)
	}
	mcpExec = func(string, []string, []string) { execs.Add(1) }
	mcpToolsTicks = func() (<-chan time.Time, func()) { return ticks, func() {} }
	return func() { swapped.Store(true) }, execs, ticks
}

func waitSwaps(t *testing.T, execs *atomic.Int32, what string) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if execs.Load() > 0 {
			return
		}
	}
	t.Fatal(what)
}

// A binary installed while the agent works is found on its next request,
// without waiting for the idle tick, and swapped onto once that request is
// answered.
func TestASwapIsFoundOnTheNextRequest(t *testing.T) {
	swap, execs, _ := swapRig(t)
	old := mcpBusyLook
	mcpBusyLook = 0
	t.Cleanup(func() { mcpBusyLook = old })
	ask, stop := idleServer(t)
	defer stop()
	swap()
	ask(2, "ping")
	waitSwaps(t, execs, "a request did not find the new binary")
}

// A binary installed while the agent sits idle is found on the idle tick,
// and the reader, asleep with no deadline, is woken to swap at once.
func TestAnIdleServerSwapsOnItsTick(t *testing.T) {
	swap, execs, ticks := swapRig(t)
	_, stop := idleServer(t)
	defer stop()
	swap()
	select {
	case ticks <- time.Time{}:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch is not taking ticks")
	}
	waitSwaps(t, execs, "an idle server did not swap after its tick found the new binary")
}
