// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// heapNow is the heap in use after a full collection, in bytes.
func heapNow() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// shellScreen is a shell's screen as the attention probe reads it: no agent
// in front, so every CLI's notices are asked of it.
func shellScreen() string {
	var b strings.Builder
	b.WriteString("user@host:~/src/project$ seq 1 200000\n")
	for i := 199960; i <= 200000; i++ {
		fmt.Fprintf(&b, "%d\n", i)
	}
	b.WriteString("user@host:~/src/project$ ls\nMakefile  README.md  cmd  go.mod  go.sum  internal\nuser@host:~/src/project$ ")
	return b.String()
}

// The CLIs' notice patterns take memory only once they are needed: a fresh
// session host, and one whose shell has had a screen of ordinary output read
// for notices, holds none of them compiled. Compiled when the package was
// loaded, they were some 10 MB of every session host's heap. Measured in a
// process of its own (this test's binary, this test alone), whose heap is
// only what loading the package left.
func TestHarnessNoticesTakeNoMemoryUntilNeeded(t *testing.T) {
	if os.Getenv("REMINAL_TEST_HEAP_AT_START") != "" {
		start := heapNow()
		tail := shellScreen()
		for _, prog := range []string{"", "bash"} {
			harnessProblemRowIn(tail, prog)
			harnessLimitNoticesIn(tail, prog, time.Now())
			harnessKeyRefusedIn(tail)
		}
		fmt.Printf("heap-at-start %d after-shell %d\n", start, heapNow())
		return
	}
	if testing.Short() {
		t.Skip("runs the test binary again")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHarnessNoticesTakeNoMemoryUntilNeeded$", "-test.count=1")
	cmd.Env = append(os.Environ(), "REMINAL_TEST_HEAP_AT_START=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	m := regexp.MustCompile(`heap-at-start (\d+) after-shell (\d+)`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("child said nothing measured:\n%s", out)
	}
	start, _ := strconv.ParseUint(string(m[1]), 10, 64)
	shell, _ := strconv.ParseUint(string(m[2]), 10, 64)
	t.Logf("heap of a fresh process %.1f MB, after a shell's screen was read %.1f MB", float64(start)/1e6, float64(shell)/1e6)
	const most = 4 << 20
	if start > most {
		t.Errorf("a fresh process holds %.1f MB of heap, want under %.1f MB: the notice patterns are compiled before any is needed", float64(start)/1e6, float64(most)/1e6)
	}
	if shell > most {
		t.Errorf("after a shell's screen was read for notices the heap is %.1f MB, want under %.1f MB: patterns no row could match were compiled", float64(shell)/1e6, float64(most)/1e6)
	}
}
