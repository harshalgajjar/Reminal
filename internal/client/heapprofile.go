// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"os"
	"runtime"
	"runtime/pprof"
	"strings"
	"time"
)

// A debugging aid for measuring the daemon's memory, off unless asked for:
// with REMINAL_HEAP_PROFILE=<path> the daemon writes its heap profile
// (runtime/pprof, `go tool pprof <binary> <path>`) to path every
// REMINAL_HEAP_PROFILE_EVERY (a Go duration, default 5m) and once more as it
// stops, and appends a line of its memory statistics to <path>.memstats.jsonl
// each time. Nothing is written, and nothing runs, without the variable.

const heapProfileEvery = 5 * time.Minute

// heapProfileConfig is where REMINAL_HEAP_PROFILE asks the profile written,
// and how often; "" when it does not.
func heapProfileConfig() (string, time.Duration) {
	path := strings.TrimSpace(os.Getenv("REMINAL_HEAP_PROFILE"))
	every := heapProfileEvery
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv("REMINAL_HEAP_PROFILE_EVERY"))); err == nil && d > 0 {
		every = d
	}
	return path, every
}

// serveHeapProfiles writes the profile when asked for (heapProfileConfig)
// until stop, and once more then. Returns at once when not asked for.
func serveHeapProfiles(stop <-chan struct{}) {
	path, every := heapProfileConfig()
	if path == "" {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			writeHeapProfile(path)
			return
		case <-t.C:
			writeHeapProfile(path)
		}
	}
}

// heapStats is the line appended to <path>.memstats.jsonl.
type heapStats struct {
	At           string `json:"at"`
	HeapAlloc    uint64 `json:"heap_alloc"`
	HeapInuse    uint64 `json:"heap_inuse"`
	HeapIdle     uint64 `json:"heap_idle"`
	HeapReleased uint64 `json:"heap_released"`
	HeapSys      uint64 `json:"heap_sys"`
	Sys          uint64 `json:"sys"`
	NumGC        uint32 `json:"num_gc"`
	Goroutines   int    `json:"goroutines"`
}

// writeHeapProfile writes the profile beside path and moves it into place, so
// a reader never sees half of one, then appends the statistics line.
func writeHeapProfile(path string) {
	runtime.GC() // the profile is as of the last collection: make that now
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return
	}
	err = pprof.WriteHeapProfile(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil || os.Rename(tmp, path) != nil {
		_ = os.Remove(tmp)
		return
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	line, _ := json.Marshal(heapStats{
		At: time.Now().UTC().Format(time.RFC3339), HeapAlloc: m.HeapAlloc, HeapInuse: m.HeapInuse,
		HeapIdle: m.HeapIdle, HeapReleased: m.HeapReleased, HeapSys: m.HeapSys, Sys: m.Sys,
		NumGC: m.NumGC, Goroutines: runtime.NumGoroutine(),
	})
	sf, err := os.OpenFile(path+".memstats.jsonl", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = sf.Write(append(line, '\n'))
	_ = sf.Close()
}
