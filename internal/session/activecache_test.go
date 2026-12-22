// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package session

import (
	"fmt"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

// settleActive puts every record's modification time past activeSettle, as
// a record not written in the last seconds has.
func settleActive(t *testing.T, ids ...string) {
	t.Helper()
	old := time.Now().Add(-time.Minute)
	for _, id := range ids {
		p, err := activePath(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
}

// countOpens counts the records ReadAllActive opens from disk.
func countOpens(t *testing.T) *atomic.Int64 {
	t.Helper()
	var n atomic.Int64
	was := openActive
	t.Cleanup(func() { openActive = was })
	openActive = func(p string) (*Active, error) {
		n.Add(1)
		return readActiveOpened(p)
	}
	return &n
}

// A directory reply lists every session, and a viewer asks for one every
// second: 100 scans of records that did not change open each record once,
// and every scan lists exactly what reading every record does. A record that
// changes is read again on the next scan; one removed leaves the cache.
func TestReadAllActiveOpensUnchangedRecordsOnce(t *testing.T) {
	isolateHome(t)
	var ids []string
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("CACH%04d", i)
		ids = append(ids, id)
		if err := WriteActive(Active{ID: id, PID: os.Getpid(), PIN: "246810", StartedAt: time.Now().Add(time.Duration(i) * time.Second),
			Name: "n" + id, Other: map[string]int{"make": 1}, Scheduled: &Scheduled{Count: 2}}); err != nil {
			t.Fatal(err)
		}
	}
	settleActive(t, ids...)
	golden := readAllActiveUncached(t)
	if len(golden) != 10 {
		t.Fatalf("%d records, want 10", len(golden))
	}
	opens := countOpens(t)
	for i := 0; i < 100; i++ {
		got, err := ReadAllActive()
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, golden) {
			t.Fatalf("scan %d differs from reading every record:\n got %+v\nwant %+v", i, got, golden)
		}
		// What a caller does with its copy reaches no other caller.
		got[0].Other["make"] = 99
		got[0].Scheduled.Count = 99
	}
	if n := opens.Load(); n > 10 {
		t.Fatalf("100 scans of 10 unchanged records opened %d, want at most 10 (one pass)", n)
	}
	t.Logf("100 scans of 10 unchanged records: %d opened", opens.Load())

	// Changed: read again on the next scan, as it is now.
	opens.Store(0)
	if err := WriteActive(Active{ID: ids[3], PID: os.Getpid(), PIN: "246810", StartedAt: time.Now().Add(3 * time.Second), Name: "renamed"}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadAllActive()
	if err != nil {
		t.Fatal(err)
	}
	if n := opens.Load(); n != 1 {
		t.Errorf("a changed record: %d opened, want 1", n)
	}
	if !hasName(got, ids[3], "renamed") {
		t.Errorf("the changed record is not read as it is now: %+v", got)
	}

	// Removed: gone from the list and from the cache.
	if err := ClearActive(ids[5]); err != nil {
		t.Fatal(err)
	}
	got, _ = ReadAllActive()
	if len(got) != 9 || hasName(got, ids[5], "n"+ids[5]) {
		t.Errorf("a removed record is still listed: %d records", len(got))
	}
	dir, _ := activeDir()
	p, _ := activePath(ids[5])
	activeRecs.Lock()
	_, held := activeRecs.dirs[dir][p]
	activeRecs.Unlock()
	if held {
		t.Error("a removed record's file stayed in the cache")
	}
}

// A record written in the last seconds is read on every scan: on a file
// system keeping times to the second, two writes of one size in one second
// give one stamp.
func TestReadAllActiveRereadsUnsettledRecords(t *testing.T) {
	isolateHome(t)
	if err := WriteActive(Active{ID: "FRESH001", PID: os.Getpid(), PIN: "246810", StartedAt: time.Now(), Name: "aaaa"}); err != nil {
		t.Fatal(err)
	}
	opens := countOpens(t)
	for i := 0; i < 3; i++ {
		if _, err := ReadAllActive(); err != nil {
			t.Fatal(err)
		}
	}
	if n := opens.Load(); n != 3 {
		t.Errorf("a record just written opened %d times in 3 scans, want 3", n)
	}
}

// A record whose PIN is not opened now is never kept: its key may open it
// later with the file unchanged.
func TestReadAllActiveKeepsNoRecordWithoutPIN(t *testing.T) {
	isolateHome(t)
	was := PINFromSession
	t.Cleanup(func() { PINFromSession = was })
	PINFromSession = func(int) string { return "135790" }
	if err := WriteActive(Active{ID: "NOPIN001", PID: os.Getpid(), StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	settleActive(t, "NOPIN001")
	opens := countOpens(t)
	for i := 0; i < 3; i++ {
		got, err := ReadAllActive()
		if err != nil || len(got) != 1 || got[0].PIN != "135790" {
			t.Fatalf("scan %d: %+v %v", i, got, err)
		}
	}
	if n := opens.Load(); n != 3 {
		t.Errorf("a record with no PIN opened %d times in 3 scans, want 3", n)
	}
}

func hasName(recs []Active, id, name string) bool {
	for _, a := range recs {
		if a.ID == id && a.Name == name {
			return true
		}
	}
	return false
}

// readAllActiveUncached is ReadAllActive as it reads with no cache, the
// cache left empty after.
func readAllActiveUncached(t *testing.T) []Active {
	t.Helper()
	keepActiveRecs(mustActiveDir(t), nil)
	got, err := ReadAllActive()
	if err != nil {
		t.Fatal(err)
	}
	keepActiveRecs(mustActiveDir(t), nil)
	return got
}

func mustActiveDir(t *testing.T) string {
	t.Helper()
	d, err := activeDir()
	if err != nil {
		t.Fatal(err)
	}
	return d
}
