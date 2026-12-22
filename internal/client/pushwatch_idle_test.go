// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// pushWatchRig runs the daemon's alert watcher with a fast tick, counting its
// reads of push.json.
func pushWatchRig(t *testing.T) (reads *atomic.Int64, stop func()) {
	t.Helper()
	oldTick, oldRead := pushTick, pushSubsRead
	pushTick = 5 * time.Millisecond
	reads = &atomic.Int64{}
	pushSubsRead = func() ([]pushEntry, error) { reads.Add(1); return loadPushSubs() }
	done, quit := make(chan struct{}), make(chan struct{})
	go func() { runPushWatcher(quit); close(done) }()
	return reads, func() {
		close(quit)
		<-done
		pushTick, pushSubsRead = oldTick, oldRead
	}
}

// writePushFile writes push.json as another process would: whole, by rename,
// with no word to this one.
func writePushFile(t *testing.T, home string, endpoints ...string) {
	t.Helper()
	f := pushFile{Version: 1}
	for _, ep := range endpoints {
		f.Subs = append(f.Subs, pushEntry{Sub: pushSub{Endpoint: ep}, Rules: pushRules{Charger: true}})
	}
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".reminal")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "push.json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "push.json")); err != nil {
		t.Fatal(err)
	}
}

// With a phone subscribed, the watcher samples every tick, but push.json is
// read again only when it changed.
func TestPushWatcherReadsSubsOnlyWhenChanged(t *testing.T) {
	home := isolateHome(t)
	writePushFile(t, home, "https://push.example/a")
	reads, stop := pushWatchRig(t)
	defer stop()

	waitFor(t, 5*time.Second, "the watcher never read push.json", func() bool { return reads.Load() >= 1 })
	time.Sleep(300 * time.Millisecond) // sixty ticks
	if n := reads.Load(); n != 1 {
		t.Errorf("push.json read %d times while unchanged, want 1", n)
	}
	writePushFile(t, home, "https://push.example/a", "https://push.example/b")
	waitFor(t, 5*time.Second, "a changed push.json was never read", func() bool { return reads.Load() >= 2 })
}

// With no phone subscribed, the watcher has nothing to do and does not read
// push.json on a timer; a phone subscribing through this process wakes it.
func TestPushWatcherIdleWithNoSubscribers(t *testing.T) {
	isolateHome(t)
	reads, stop := pushWatchRig(t)
	defer stop()

	time.Sleep(300 * time.Millisecond) // sixty ticks
	if n := reads.Load(); n != 0 {
		t.Errorf("push.json read %d times with no phone subscribed, want 0", n)
	}
	if err := upsertPushSub("", pushSub{Endpoint: "https://push.example/a"}, pushRules{Charger: true}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "a phone subscribing here never woke the watcher", func() bool { return reads.Load() >= 1 })
}

// A phone subscribed through another process (a session answering for the
// machine) is found by the idle look's stat, with no word to this one.
func TestPushWatcherFindsAnotherProcessesSubscriber(t *testing.T) {
	home := isolateHome(t)
	old := pushIdleLook
	pushIdleLook = 20 * time.Millisecond
	t.Cleanup(func() { pushIdleLook = old })
	reads, stop := pushWatchRig(t)
	defer stop()

	time.Sleep(100 * time.Millisecond)
	if n := reads.Load(); n != 0 {
		t.Fatalf("push.json read %d times before it existed", n)
	}
	writePushFile(t, home, "https://push.example/a")
	waitFor(t, 5*time.Second, "another process's subscriber was never read", func() bool { return reads.Load() >= 1 })
	time.Sleep(100 * time.Millisecond) // five idle looks and twenty ticks
	if n := reads.Load(); n != 1 {
		t.Errorf("push.json read %d times while unchanged, want 1", n)
	}
}
