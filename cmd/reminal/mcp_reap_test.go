// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build linux || darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"syscall"
	"testing"
	"time"
)

// reapHelperEnv runs TestMCPSwapReapHelper as the server being swapped.
const reapHelperEnv = "REMINAL_TEST_REAP_HELPER"

// A swap onto a new binary must not leave behind, as zombies, the commands the
// old image had started and not yet waited for. The helper starts three, swaps
// with maybeReexec, and in the new image counts the children that exited and
// were never reaped.
func TestMCPSwapReapsInheritedChildren(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestMCPSwapReapHelper$", "-test.v")
	cmd.Env = append(os.Environ(), reapHelperEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("helper: %v\n%s", err, out)
	}
	m := regexp.MustCompile(`zombies=(\d+)`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("helper printed no count:\n%s", out)
	}
	if string(m[1]) != "0" {
		t.Fatalf("children the old image started were left as zombies after the swap: %s", m[1])
	}
}

func TestMCPSwapReapHelper(t *testing.T) {
	if os.Getenv(reapHelperEnv) == "" {
		t.Skip("run by TestMCPSwapReapsInheritedChildren")
	}
	if os.Getenv(reloadedEnv) == "" {
		// The old image: commands still running when the swap comes, as a
		// keychain lookup on a background goroutine would be.
		for i := 0; i < 3; i++ {
			if err := exec.Command("sleep", "0.2").Start(); err != nil {
				t.Fatal(err)
			}
		}
		binarySwapped.Store(true)
		maybeReexec()
		t.Fatal("exec failed")
	}
	// The new image: once the children have exited, any not reaped yet is a
	// zombie, and nothing in this image would ever reap it.
	time.Sleep(time.Second)
	n := 0
	for {
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
		if err != nil || pid <= 0 {
			break
		}
		n++
	}
	fmt.Printf("zombies=%d\n", n)
}
