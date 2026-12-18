// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// Compiling the module churns through some 15 MB of the Go heap that is
// garbage once it is done; a process that compiled it and then sat idle kept
// that heap in use until its next collection, which an idle session host may
// not reach for minutes. It is handed back once the module is compiled.
// Measured in a process of its own, where the first terminal is the compile.
func TestCompilingHandsItsGarbageBack(t *testing.T) {
	if os.Getenv("REMINAL_TEST_COMPILE_FREE") != "" {
		v, err := New(80, 24, 1000)
		if err != nil {
			fmt.Println("error", err)
			return
		}
		defer v.Close()
		var m runtime.MemStats
		deadline := time.Now().Add(3 * time.Second)
		for {
			runtime.ReadMemStats(&m)
			if m.HeapInuse < 12<<20 || time.Now().After(deadline) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		fmt.Printf("heap-inuse %d\n", m.HeapInuse)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCompilingHandsItsGarbageBack$", "-test.count=1")
	cmd.Env = append(os.Environ(), "REMINAL_TEST_COMPILE_FREE=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	m := regexp.MustCompile(`heap-inuse (\d+)`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("child measured nothing:\n%s", out)
	}
	n, _ := strconv.ParseUint(string(m[1]), 10, 64)
	t.Logf("heap in use 3 s after the module compiled: %.1f MB", float64(n)/1e6)
	if n >= 12<<20 {
		t.Errorf("heap in use after the module compiled: %.1f MB, want under %.1f MB: its garbage is kept", float64(n)/1e6, float64(12<<20)/1e6)
	}
}
