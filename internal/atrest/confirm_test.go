// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package atrest

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// stampedEntry is the fake keystore with a lookup counter (each lookup is a
// fork of the keystore helper on a real machine) and a change stamp the
// test moves, as a keychain file's modification time would.
type stampedEntry struct {
	fakeEntry
	c *lookups
}

type lookups struct {
	mu    sync.Mutex
	n     int
	stamp string
}

func (e stampedEntry) get() ([]byte, error) {
	if e.main() {
		e.c.mu.Lock()
		e.c.n++
		e.c.mu.Unlock()
	}
	return e.fakeEntry.get()
}

func (e stampedEntry) changeStamp() string {
	e.c.mu.Lock()
	defer e.c.mu.Unlock()
	return e.c.stamp
}

func (c *lookups) count() int          { c.mu.Lock(); defer c.mu.Unlock(); return c.n }
func (c *lookups) touch(s string)      { c.mu.Lock(); c.stamp = s; c.mu.Unlock() }
func useStamped(f *fakeStore) *lookups { return useCounted(f, true) }

func useCounted(f *fakeStore, stamped bool) *lookups {
	c := &lookups{stamp: "1"}
	if !stamped {
		c.stamp = ""
	}
	useFake(f)
	osStoreFor = func(_ string, acct string) store {
		if stamped {
			return stampedEntry{fakeEntry{f, acct}, c}
		}
		return countedEntry{fakeEntry{f, acct}, c}
	}
	return c
}

// countedEntry counts lookups but cannot say whether the store changed
// (the Linux and Windows stores).
type countedEntry struct {
	fakeEntry
	c *lookups
}

func (e countedEntry) get() ([]byte, error) {
	if e.main() {
		e.c.mu.Lock()
		e.c.n++
		e.c.mu.Unlock()
	}
	return e.fakeEntry.get()
}

// minutePasses moves this process's last keystore lookup one minute into
// the past, as if a minute went by.
func minutePasses(dir string) {
	keyMu.Lock()
	if !lastConfirm[dir].IsZero() {
		lastConfirm[dir] = lastConfirm[dir].Add(-time.Minute)
	}
	keyMu.Unlock()
}

// The budget: a process that saves and reads every minute, with nothing
// changing in the keystore, asks the keystore once at start and then only
// at the backstop, not once a minute (about 75 processes on one Mac each
// forked /usr/bin/security every minute).
func TestKeystoreLookupBudgetWhileIdle(t *testing.T) {
	dir := isolate(t)
	f := &fakeStore{}
	c := useStamped(f)
	blob, err := Seal("restore", "ABCD2345", []byte("x"))
	if err != nil || Backend() != "keychain" {
		t.Fatalf("seal: %v backend %q", err, Backend())
	}
	if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil { // the start-up lookup
		t.Fatal(err)
	}
	start := c.count()
	const minutes = 60
	for i := 0; i < minutes; i++ {
		minutePasses(dir)
		if _, err := Seal("restore", "ABCD2345", []byte("y")); err != nil {
			t.Fatal(err)
		}
		if _, err := Open("restore", "ABCD2345", blob); err != nil {
			t.Fatal(err)
		}
		if i == int(confirmBackstop/time.Minute)-2 && c.count() != start {
			t.Fatalf("%d lookups in %d idle minutes, want 0 before the backstop", c.count()-start, i+1)
		}
	}
	if got, max := c.count()-start, minutes/int(confirmBackstop/time.Minute); got > max {
		t.Fatalf("%d keystore lookups in %d idle minutes, want at most %d", got, minutes, max)
	}
}

// A change in the keystore's files is looked at on the next save: an entry
// deleted there is written back at once, not up to a backstop later.
func TestKeystoreChangeConfirmsAtOnce(t *testing.T) {
	dir := isolate(t)
	f := &fakeStore{}
	c := useStamped(f)
	if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil {
		t.Fatal(err)
	}
	minutePasses(dir)
	if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil { // records the stamp
		t.Fatal(err)
	}
	before, puts := c.count(), f.puts
	f.mu.Lock()
	f.key = nil // the entry is deleted...
	f.mu.Unlock()
	c.touch("2") // ...which writes the keychain file
	if _, err := Seal("restore", "ABCD2345", []byte("y")); err != nil {
		t.Fatal(err)
	}
	if c.count() == before {
		t.Fatal("keystore changed but was not asked on the next save")
	}
	f.mu.Lock()
	healed := f.key != nil
	f.mu.Unlock()
	if !healed || f.puts != puts+1 {
		t.Fatalf("deleted entry not written back at once (healed=%v puts %d -> %d)", healed, puts, f.puts)
	}
}

// A blob sealed with the current key that fails to open sends this process
// to the keystore right away.
func TestFailedOpenConfirmsAtOnce(t *testing.T) {
	dir := isolate(t)
	f := &fakeStore{}
	c := useStamped(f)
	blob, err := Seal("restore", "ABCD2345", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	minutePasses(dir)
	if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil {
		t.Fatal(err)
	}
	before := c.count()
	bad := append([]byte(nil), blob...)
	bad[len(bad)-1] ^= 1
	if _, err := Open("restore", "ABCD2345", bad); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("open of a damaged blob: %v", err)
	}
	if c.count() != before+1 {
		t.Fatalf("%d lookups after a failed open, want 1", c.count()-before)
	}
}

// A store that cannot say whether it changed keeps the one-minute lookup,
// and so does a keychain that could not answer: neither waits a backstop.
func TestUnstampedOrLockedKeystoreKeepsMinute(t *testing.T) {
	t.Run("no change stamp", func(t *testing.T) {
		dir := isolate(t)
		f := &fakeStore{}
		c := useCounted(f, false)
		for i := 0; i < 2; i++ { // the key is made, then looked up once at start
			if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil {
				t.Fatal(err)
			}
		}
		before := c.count()
		if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil {
			t.Fatal(err)
		}
		if c.count() != before {
			t.Fatal("asked twice within the minute")
		}
		minutePasses(dir)
		if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil {
			t.Fatal(err)
		}
		if c.count() != before+1 {
			t.Fatalf("%d lookups a minute later, want 1", c.count()-before)
		}
	})
	t.Run("locked at the lookup", func(t *testing.T) {
		dir := isolate(t)
		f := &fakeStore{}
		c := useStamped(f)
		if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil {
			t.Fatal(err)
		}
		minutePasses(dir)
		f.mu.Lock()
		f.locked = true
		f.mu.Unlock()
		if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		f.locked = false
		f.mu.Unlock()
		keyMu.Lock()
		lockedUntil = time.Time{}
		keyMu.Unlock()
		before := c.count()
		minutePasses(dir)
		if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil {
			t.Fatal(err)
		}
		if c.count() != before+1 {
			t.Fatalf("%d lookups a minute after a locked answer, want 1", c.count()-before)
		}
	})
}

// fileStamp moves when a file it covers is written, and is empty when one
// is missing (no stamp: the one-minute lookup applies).
func TestFileStamp(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "login.keychain-db")
	if s := fileStamp(d, p); s != "" {
		t.Fatalf("stamp %q with the file missing", s)
	}
	if err := os.WriteFile(p, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	s1 := fileStamp(d, p)
	if s1 == "" || fileStamp(d, p) != s1 {
		t.Fatalf("stamp %q not stable", s1)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(p, old, old)
	if fileStamp(d, p) == s1 {
		t.Fatal("stamp did not move with the file's time")
	}
}
