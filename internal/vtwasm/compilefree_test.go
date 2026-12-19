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
// Measured in a process of its own, where the first terminal is the compile:
// once the hand-back has run, the heap in use is held against what a
// collection made then leaves (the floor), not against a fixed size, so a
// runner whose live heap is larger, or one too loaded to run the hand-back
// at once, measures the same thing. Without the hand-back some 14 MB of it
// is garbage; with it, a few hundred KB at most.
func TestCompilingHandsItsGarbageBack(t *testing.T) {
	if os.Getenv("REMINAL_TEST_COMPILE_FREE") != "" {
		handedBack := make(chan struct{})
		free := freeOSMemory
		freeOSMemory = func() { free(); close(handedBack) }
		v, err := New(80, 24, 1000)
		if err != nil {
			fmt.Println("error", err)
			return
		}
		defer v.Close()
		select {
		case <-handedBack:
		case <-time.After(30 * time.Second):
			fmt.Println("never handed back")
			return
		}
		var m, floor runtime.MemStats
		runtime.ReadMemStats(&m)
		runtime.GC()
		runtime.ReadMemStats(&floor)
		fmt.Printf("heap-inuse %d floor %d\n", m.HeapInuse, floor.HeapInuse)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCompilingHandsItsGarbageBack$", "-test.count=1")
	cmd.Env = append(os.Environ(), "REMINAL_TEST_COMPILE_FREE=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	m := regexp.MustCompile(`heap-inuse (\d+) floor (\d+)`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("child measured nothing: the module's garbage is kept\n%s", out)
	}
	inuse, _ := strconv.ParseInt(string(m[1]), 10, 64)
	floor, _ := strconv.ParseInt(string(m[2]), 10, 64)
	kept := inuse - floor
	t.Logf("heap in use once the module compiled: %.1f MB, %.1f MB of it garbage", float64(inuse)/1e6, float64(kept)/1e6)
	if kept >= 2<<20 {
		t.Errorf("heap in use once the module compiled: %.1f MB, %.1f MB of it garbage, want under %.1f MB: its garbage is kept", float64(inuse)/1e6, float64(kept)/1e6, float64(2<<20)/1e6)
	}
}
