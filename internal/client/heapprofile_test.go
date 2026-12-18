// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Without REMINAL_HEAP_PROFILE nothing runs and nothing is written.
func TestHeapProfilesAreOffUnlessAsked(t *testing.T) {
	t.Setenv("REMINAL_HEAP_PROFILE", "")
	done := make(chan struct{})
	go func() { serveHeapProfiles(make(chan struct{})); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the heap profile writer runs with no path asked for")
	}
}

// Asked for, the daemon writes a gzip'd pprof profile at the path every
// interval and once more as it stops, with a statistics line each time.
func TestHeapProfilesAreWrittenWhenAsked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "heap.pprof")
	t.Setenv("REMINAL_HEAP_PROFILE", path)
	t.Setenv("REMINAL_HEAP_PROFILE_EVERY", "50ms")
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { serveHeapProfiles(stop); close(done) }()
	stats := path + ".memstats.jsonl"
	deadline := time.Now().Add(10 * time.Second)
	for {
		b, _ := os.ReadFile(stats)
		if bytes.Count(b, []byte("\n")) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no profile written twice within 10s: %q", b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	close(stop)
	<-done
	b, err := os.ReadFile(path)
	if err != nil || len(b) < 2 || b[0] != 0x1f || b[1] != 0x8b {
		t.Fatalf("the profile is not a gzip'd pprof profile: %v, % x", err, b[:min(len(b), 4)])
	}
	if st, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("the profile is not private: %v", st.Mode())
	}
	b, err = os.ReadFile(stats)
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := bytes.Cut(b, []byte("\n"))
	var s heapStats
	if err := json.Unmarshal(first, &s); err != nil || s.HeapAlloc == 0 || s.At == "" {
		t.Fatalf("the statistics line does not read: %v %+v", err, s)
	}
}
