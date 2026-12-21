// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build unix

package client

import (
	"fmt"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func cpuNow(t *testing.T) time.Duration {
	t.Helper()
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		t.Fatal(err)
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// The CPU a session's host spends on its agent's folder of conversations
// at each save, once they were read: next to none. A folder of a busy
// project (five conversations of about 6 MB, written to since the first
// line sent) was read whole at every save.
func TestReadingAFoldersConversationsAtEachSaveCostsNextToNoCPU(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		appendClaudeRecords(t, filepath.Join(dir, fmt.Sprintf("0b5d017e-9a77-4936-9489-07ec367bedc%d.jsonl", i)), t0, 3000, 2000)
	}
	t.Cleanup(func() {
		jsonlTails.Lock()
		clear(jsonlTails.m)
		jsonlTails.Unlock()
	})
	since := t0
	start := cpuNow(t)
	if got := jsonlStore([]string{dir}, "/w", since, claudeRecord); len(got) != 5 {
		t.Fatalf("read %d of the 5 conversations", len(got))
	}
	first := cpuNow(t) - start
	const saves = 20
	start = cpuNow(t)
	for i := 0; i < saves; i++ {
		jsonlStore([]string{dir}, "/w", since, claudeRecord)
	}
	rest := cpuNow(t) - start
	t.Logf("the first read: %s of CPU; %d saves after it: %s", first, saves, rest)
	// Budget: all the saves after the first together under half of what the
	// first took (read whole each time, they took about saves times it).
	if rest > first/2 {
		t.Errorf("%d saves with nothing added took %s of CPU, the first read %s: want under %s", saves, rest, first, first/2)
	}
}
