// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

// A quiet session rewrote its restore record every restoreSaveEvery though
// nothing in it but SavedAt had changed: a seal, a lock, a write with fsync
// and rename, a read back and a decrypt, per session, every 15 s, and the
// restore folder's timestamp moved each time. The timed save now writes
// only what a restore would bring back differently, plus a slow backstop;
// what waits for a save (sleep, the restore-save control) still writes.

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"reminal/internal/session"
)

// restoreRecordFile is the session's sealed record, stat'ed: every write is
// a new file renamed over the old one, so a new file means a write.
func restoreRecordFile(t *testing.T, id string) os.FileInfo {
	t.Helper()
	sb, err := session.RestoreScrollbackPath(id)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(filepath.Dir(sb), id+".sealed"))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// restoreWritesOver runs n timed saves and counts the record's writes.
func restoreWritesOver(t *testing.T, a *Agent, n int) int {
	t.Helper()
	writes := 0
	last := restoreRecordFile(t, a.sessionID)
	for i := 0; i < n; i++ {
		a.saveRestoreTick()
		st := restoreRecordFile(t, a.sessionID)
		if !os.SameFile(last, st) {
			writes++
		}
		last = st
	}
	return writes
}

func TestAnUnchangedSessionIsNotRewrittenEveryTick(t *testing.T) {
	isolateHome(t)
	const id = "SAVEQ001"
	a := quietShell(t, `printf '$ '`)
	a.sessionID, a.pin = id, "123456"
	a.saveRestoreTick() // the first save writes it
	if got := restoreWritesOver(t, a, 10); got > 1 {
		t.Errorf("10 ticks of an unchanged session wrote its record %d times, want at most 1", got)
	}

	// Something a restore brings back changes: written on the next tick.
	a.metaMu.Lock()
	a.name = "renamed"
	a.metaMu.Unlock()
	if got := restoreWritesOver(t, a, 1); got != 1 {
		t.Errorf("a renamed session: %d writes on the next tick, want 1", got)
	}
	if r, err := session.ReadRestore(id); err != nil || r.Name != "renamed" {
		t.Errorf("record after the rename: %+v, %v; want name %q", r, err, "renamed")
	}
}

// What waits for a save (sleep, the restore-save control) gets one, and a
// newer SavedAt, every time.
func TestAnAskedForSaveIsWrittenEvenUnchanged(t *testing.T) {
	isolateHome(t)
	const id = "SAVEQ002"
	a := quietShell(t, `printf '$ '`)
	a.sessionID, a.pin = id, "123456"
	a.saveRestoreTick()
	for i := 0; i < 3; i++ {
		before := time.Now()
		last := restoreRecordFile(t, id)
		a.saveRestore()
		if os.SameFile(last, restoreRecordFile(t, id)) {
			t.Fatalf("save %d: an asked-for save wrote nothing", i)
		}
		if r, err := session.ReadRestore(id); err != nil || r.SavedAt.Before(before) {
			t.Fatalf("save %d: record %+v, %v; want saved at or after %v", i, r, err, before)
		}
	}
}

// The record removed or replaced by something else is written again on the
// next tick, and an unchanged one at least every restoreForceEvery.
func TestATimedSaveRewritesAMissingRecordAndAfterTheBackstop(t *testing.T) {
	isolateHome(t)
	const id = "SAVEQ003"
	a := quietShell(t, `printf '$ '`)
	a.sessionID, a.pin = id, "123456"
	a.saveRestoreTick()
	sb, err := session.RestoreScrollbackPath(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(sb), id+".sealed")); err != nil {
		t.Fatal(err)
	}
	a.saveRestoreTick()
	if _, err := session.ReadRestore(id); err != nil {
		t.Fatalf("a removed record was not written again on the next tick: %v", err)
	}

	a.restoreMu.Lock()
	a.restoreWrittenAt = time.Now().Add(-restoreForceEvery - time.Second)
	a.restoreMu.Unlock()
	if got := restoreWritesOver(t, a, 1); got != 1 {
		t.Errorf("an unchanged record past the backstop: %d writes, want 1", got)
	}
}
