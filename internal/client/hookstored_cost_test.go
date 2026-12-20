// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Every 15 seconds, each session with Claude Code in front asks whether the
// conversation its hook named has anything the person said in it
// (hookStored, from saveRestore). It was answered by reading every
// conversation in the folder written to in the month before the agent
// started, each back to its start: on a machine whose folder held 8 GB of
// conversations, every idle session spent 15-47% of a CPU parsing them, all
// day. Only the one conversation is to be read, and only until the person's
// first words; and once it has some it always will, so not again.
func TestAnIdleSessionsConversationCheckCostsNothingNew(t *testing.T) {
	home := isolateHome(t)
	config := filepath.Join(home, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	dir := filepath.Join(config, "projects", claudeStoreKey("/w"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	rec := func(kind string, at time.Time, text string) string {
		if kind == "user" {
			return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"role":"user","content":%q}}`, at.Format(time.RFC3339Nano), text)
		}
		return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":%q}]}}`, at.Format(time.RFC3339Nano), text)
	}
	write := func(id string, lines []string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A long conversation of another session in the same folder.
	var big []string
	for i := 0; i < 20000; i++ {
		big = append(big, rec("user", t0.Add(time.Duration(i)*time.Millisecond), fmt.Sprintf("another session's line %d", i)))
	}
	write("bbbbbbbb-0000-4000-8000-000000000000", big)
	// This session's: the person's words first, then a long answer.
	own := func(n int) string {
		id := fmt.Sprintf("aaaaaaaa-0000-4000-8000-%012d", n)
		lines := []string{rec("user", t0, "hello")}
		for i := 0; i < 2000; i++ {
			lines = append(lines, rec("assistant", t0.Add(time.Second), fmt.Sprintf("answer line %d", i)))
		}
		write(id, lines)
		return id
	}
	mallocs := func(f func()) uint64 {
		var a, b runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&a)
		f()
		runtime.ReadMemStats(&b)
		return b.Mallocs - a.Mallocs
	}
	const most = 2000 // a few records' worth; reading the folder is hundreds of thousands
	for n := 1; n <= 3; n++ {
		id := own(n)
		var stored bool
		if got := mallocs(func() { stored = hookStored("claude", id, "/w", t0) }); got > most {
			t.Errorf("first look at conversation %d: %d allocations, want at most %d: it read more than its own conversation's start", n, got, most)
		}
		if !stored {
			t.Fatalf("conversation %d, with the person's words in it, is not found stored", n)
		}
		if got := testing.AllocsPerRun(5, func() { hookStored("claude", id, "/w", t0) }); got > 50 {
			t.Errorf("each later look at conversation %d: %.0f allocations, want next to none: it is read again every 15 s", n, got)
		}
	}
	// One with nothing of the person's in it is still not stored.
	empty := "cccccccc-0000-4000-8000-000000000000"
	write(empty, []string{rec("assistant", t0, "setting up")})
	if hookStored("claude", empty, "/w", t0) {
		t.Error("a conversation with nothing the person said counts as stored")
	}
	// Nor is one that is not there.
	if hookStored("claude", "dddddddd-0000-4000-8000-000000000000", "/w", t0) {
		t.Error("a conversation never written counts as stored")
	}
}
