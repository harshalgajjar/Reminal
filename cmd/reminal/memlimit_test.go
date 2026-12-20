// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"testing"
	"time"
)

// memoryLimitOf runs this test binary again with GOMEMLIMIT as given ("":
// not set) and says the memory limit its process started with.
func memoryLimitOf(t *testing.T, gomemlimit string) int64 {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestAProcessHasASoftMemoryLimit$", "-test.count=1")
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GOMEMLIMIT=") {
			env = append(env, kv)
		}
	}
	env = append(env, "REMINAL_TEST_MEMLIMIT=1")
	if gomemlimit != "" {
		env = append(env, "GOMEMLIMIT="+gomemlimit)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	m := regexp.MustCompile(`memory-limit (\d+)`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("child said no limit:\n%s", out)
	}
	n, _ := strconv.ParseInt(string(m[1]), 10, 64)
	return n
}

// A reminal process holds its heap near what it uses: the Go runtime's
// default (GOGC 100) let an idle session host's heap sit at half again what
// was live. A soft memory limit makes it collect sooner; one the person set
// (GOMEMLIMIT) is theirs, and kept.
func TestAProcessHasASoftMemoryLimit(t *testing.T) {
	if os.Getenv("REMINAL_TEST_MEMLIMIT") != "" {
		fmt.Printf("memory-limit %d\n", debug.SetMemoryLimit(-1))
		return
	}
	if got := memoryLimitOf(t, ""); got == math.MaxInt64 || got < 16<<20 || got > 64<<20 {
		t.Errorf("with no GOMEMLIMIT the limit is %d bytes, want a soft one of 16 to 64 MiB", got)
	}
	if got := memoryLimitOf(t, "123MiB"); got != 123<<20 {
		t.Errorf("with GOMEMLIMIT=123MiB the limit is %d bytes, want the person's own", got)
	}
	if got := memoryLimitOf(t, "off"); got != math.MaxInt64 {
		t.Errorf("with GOMEMLIMIT=off the limit is %d bytes, want none", got)
	}
}

// runMemlimitChild runs this test binary again, with no GOMEMLIMIT, as test
// name with REMINAL_TEST_MEMLIMIT set, so the child's process alone holds
// what it allocates; it returns the child's output.
func runMemlimitChild(t *testing.T, name string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+name+"$", "-test.count=1")
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GOMEMLIMIT=") {
			env = append(env, kv)
		}
	}
	cmd.Env = append(env, "REMINAL_TEST_MEMLIMIT=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	return string(out)
}

// childNumber reads "<key> <n>" from a child's output.
func childNumber(t *testing.T, out, key string) float64 {
	t.Helper()
	m := regexp.MustCompile(regexp.QuoteMeta(key) + ` ([0-9.e+-]+)`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("child said no %s:\n%s", key, out)
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	return n
}

// keptLive holds the child's live heap.
var keptLive [][]byte

// churnSink keeps each churn allocation from being optimized away.
var churnSink []byte

// A process whose live heap is bigger than the default limit (the daemon,
// with many sessions) must not collect near-continuously: the limit follows
// the live heap, so light allocation costs a GC now and then, not hundreds.
func TestALargeLiveHeapDoesNotCollectContinuously(t *testing.T) {
	if os.Getenv("REMINAL_TEST_MEMLIMIT") != "" {
		for i := 0; i < 60; i++ {
			keptLive = append(keptLive, make([]byte, 1<<20))
		}
		runtime.GC()
		time.Sleep(100 * time.Millisecond)
		gcCPU := []metrics.Sample{{Name: "/cpu/classes/gc/total:cpu-seconds"}}
		metrics.Read(gcCPU)
		cpu0 := gcCPU[0].Value.Float64()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		gc0 := ms.NumGC
		start := time.Now()
		for time.Since(start) < 2*time.Second {
			churnSink = make([]byte, 64<<10)
			time.Sleep(2 * time.Millisecond)
		}
		runtime.ReadMemStats(&ms)
		metrics.Read(gcCPU)
		fmt.Printf("gc-cycles %d\ngc-cpu-seconds %.3f\nmemory-limit %d\n",
			ms.NumGC-gc0, gcCPU[0].Value.Float64()-cpu0, debug.SetMemoryLimit(-1))
		runtime.KeepAlive(keptLive)
		return
	}
	out := runMemlimitChild(t, "TestALargeLiveHeapDoesNotCollectContinuously")
	t.Logf("60 MiB live, 64 KiB every 2 ms for 2 s: %s", strings.ReplaceAll(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(out), "PASS")), "\n", ", "))
	if n := childNumber(t, out, "gc-cycles"); n > 20 {
		t.Errorf("%v GC cycles in 2 s of light allocation with 60 MiB live, want at most 20 (the limit sits below the live heap)", n)
	}
}

// A process with a small live heap keeps the default limit: an idle session
// host stays trim, as the limit was set for.
func TestASmallLiveHeapKeepsTheDefaultLimit(t *testing.T) {
	if os.Getenv("REMINAL_TEST_MEMLIMIT") != "" {
		for i := 0; i < 3; i++ {
			runtime.GC()
			time.Sleep(20 * time.Millisecond)
		}
		fmt.Printf("memory-limit %d\n", debug.SetMemoryLimit(-1))
		return
	}
	out := runMemlimitChild(t, "TestASmallLiveHeapKeepsTheDefaultLimit")
	if got := int64(childNumber(t, out, "memory-limit")); got != defaultMemoryLimit {
		t.Errorf("with a small live heap the limit is %d bytes, want the default %d", got, defaultMemoryLimit)
	}
}

// The limit is the default for a small live heap and twice live above it.
func TestMemoryLimitForTheLiveHeap(t *testing.T) {
	for _, c := range []struct {
		live uint64
		want int64
	}{
		{0, defaultMemoryLimit},
		{19 << 20, defaultMemoryLimit},
		{20 << 20, defaultMemoryLimit},
		{20<<20 + 1, 40<<20 + 2},
		{60 << 20, 120 << 20},
	} {
		if got := memoryLimitFor(c.live); got != c.want {
			t.Errorf("memoryLimitFor(%d) = %d, want %d", c.live, got, c.want)
		}
	}
}
