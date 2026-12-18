// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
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
