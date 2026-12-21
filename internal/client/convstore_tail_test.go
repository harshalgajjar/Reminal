// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// appendClaudeRecords writes n records of a Claude Code conversation to path
// (appending), every tenth the person's, each about pad bytes, from t0 a
// second apart; and returns the time after the last.
func appendClaudeRecords(t *testing.T, path string, t0 time.Time, n, pad int) time.Time {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	filler := strings.Repeat("x", pad)
	for i := 0; i < n; i++ {
		at := t0.Add(time.Duration(i) * time.Second)
		rec := map[string]any{"type": "assistant", "timestamp": at, "message": map[string]any{"content": []map[string]string{{"type": "text", "text": filler}}}}
		if i%10 == 0 {
			rec = map[string]any{"type": "user", "timestamp": at, "message": map[string]any{"content": "line " + at.Format(time.RFC3339)}}
		}
		b, _ := json.Marshal(rec)
		if _, err := f.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	return t0.Add(time.Duration(n) * time.Second)
}

// A conversation is read on every save of every session whose agent is in
// front (agentConv, every few seconds): a record read once is not read again.
// Read whole each time, back to the first line sent to the agent (hours),
// every conversation of the folder, a busy session's host spent most of a
// CPU parsing them and collecting what that left (a Mac at load 33-51).
// What it says is the same as a reading anew, and a record added since is
// read, once.
func TestAConversationsRecordsAreReadOnceNotAtEverySave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "0b5d017e-9a77-4936-9489-07ec367bedc7.jsonl")
	t0 := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	end := appendClaudeRecords(t, path, t0, 3000, 2000)
	var parsed atomic.Int64
	counting := func(line []byte) (time.Time, string, bool) {
		parsed.Add(1)
		return claudeRecord(line)
	}
	t.Cleanup(func() { jsonlTails.Lock(); delete(jsonlTails.m, path); jsonlTails.Unlock() })

	first := jsonlSaidSince(path, t0, counting)
	if len(first) != 300 {
		t.Fatalf("read %d of the person's 300 lines", len(first))
	}
	once := parsed.Load()
	for i := 0; i < 10; i++ {
		if got := jsonlSaidSince(path, t0, counting); !slices.Equal(got, first) {
			t.Fatalf("save %d read %d lines, the first %d", i, len(got), len(first))
		}
	}
	if again := parsed.Load() - once; again != 0 {
		t.Errorf("10 saves with nothing added read %d records again (%d each), want none", again, again/10)
	}

	// Two records added, one of them the person's: read, those two only.
	appendClaudeRecords(t, path, end, 2, 100)
	before := parsed.Load()
	got := jsonlSaidSince(path, t0, counting)
	if n := parsed.Load() - before; n != 2 {
		t.Errorf("2 records added: read %d records, want 2", n)
	}
	jsonlTails.Lock()
	delete(jsonlTails.m, path)
	jsonlTails.Unlock()
	if anew := jsonlSaidSince(path, t0, claudeRecord); !slices.Equal(got, anew) || len(anew) != 301 {
		t.Errorf("after the addition: %d lines, read anew %d (want 301, the same)", len(got), len(anew))
	}

	// Asked from later (the first line sent let go): what was read, less
	// what came before, nothing read again.
	before = parsed.Load()
	if later := jsonlSaidSince(path, t0.Add(1000*time.Second), counting); len(later) != 201 || parsed.Load() != before {
		t.Errorf("from later: %d lines (want 201), %d records read again (want 0)", len(later), parsed.Load()-before)
	}
}
