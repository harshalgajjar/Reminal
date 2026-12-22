// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package atrest

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

// minutePasses moves this process's last keystore lookup, and the one
// recorded for every process, one minute into the past, as if a minute went
// by.
func minutePasses(dir string) {
	minutePassesHere(dir)
	minutePassesInRecord(dir)
}

func minutePassesHere(dir string) {
	keyMu.Lock()
	defer keyMu.Unlock()
	if !lastConfirm[dir].IsZero() {
		lastConfirm[dir] = lastConfirm[dir].Add(-time.Minute)
	}
}

func minutePassesInRecord(dir string) {
	keyMu.Lock()
	defer keyMu.Unlock()
	b, err := os.ReadFile(filepath.Join(dir, confirmFile))
	if err != nil {
		return
	}
	f := strings.Fields(string(b))
	if len(f) != 3 {
		return
	}
	ns, _ := strconv.ParseInt(f[1], 10, 64)
	f[1] = strconv.FormatInt(ns-int64(time.Minute), 10)
	_ = os.WriteFile(filepath.Join(dir, confirmFile), []byte(strings.Join(f, " ")+"\n"), 0o600)
}

// confirmationsLapse makes the next save ask the keystore, in this process
// and any other.
func confirmationsLapse(dir string) {
	keyMu.Lock()
	lastConfirm[dir] = time.Time{}
	delete(confirmedStamp, dir)
	keyMu.Unlock()
	_ = os.Remove(filepath.Join(dir, confirmFile))
}

// process is one reminal process's own confirmation state; the keys it
// holds are shared here, as every process holds the same current key.
type process struct {
	last  map[string]time.Time
	stamp map[string]string
}

// as runs fn as process p.
func (p *process) as(fn func()) {
	keyMu.Lock()
	if p.last == nil {
		p.last, p.stamp = map[string]time.Time{}, map[string]string{}
	}
	lastConfirm, confirmedStamp = p.last, p.stamp
	keyMu.Unlock()
	fn()
}

// The budget for a whole machine: 75 processes that each save every minute
// while the keychain file is written every minute (as on the Mac this was
// measured on, about 1.3 writes a minute) ask the keychain once per write
// between them, not once per process.
func TestKeystoreLookupBudgetAcrossProcesses(t *testing.T) {
	dir := isolate(t)
	f := &fakeStore{}
	c := useStamped(f)
	if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil {
		t.Fatal(err)
	}
	procs := make([]process, 75)
	const minutes = 30
	start := c.count()
	for i := 0; i < minutes; i++ {
		c.touch(strconv.Itoa(100 + i)) // some app wrote the keychain
		for p := range procs {
			procs[p].as(func() {
				if _, err := Seal("restore", "ABCD2345", []byte("y")); err != nil {
					t.Fatal(err)
				}
			})
		}
		for p := range procs {
			procs[p].as(func() { minutePassesHere(dir) })
		}
		minutePassesInRecord(dir)
	}
	if got := c.count() - start; got > minutes {
		t.Fatalf("%d keychain lookups by %d processes in %d minutes with a write each minute, want at most %d (one per write)",
			got, len(procs), minutes, minutes)
	}
	// A deleted entry is put back by the first process to save after it.
	f.mu.Lock()
	f.key = nil
	f.mu.Unlock()
	c.touch("deleted")
	procs[40].as(func() {
		if _, err := Seal("restore", "ABCD2345", []byte("z")); err != nil {
			t.Fatal(err)
		}
	})
	f.mu.Lock()
	healed := f.key != nil
	f.mu.Unlock()
	if !healed {
		t.Fatal("deleted entry not written back by the next process to save")
	}
}

// While another process is asking, a save does not ask too; a failed open
// asks anyway.
func TestKeystoreLookupWaitsForTheProcessAsking(t *testing.T) {
	dir := isolate(t)
	f := &fakeStore{}
	c := useStamped(f)
	blob, err := Seal("restore", "ABCD2345", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := lockFile(dir, confirmLock, 0) // another process holds it
	if err != nil {
		t.Fatal(err)
	}
	before := c.count()
	if _, err := Seal("restore", "ABCD2345", []byte("y")); err != nil {
		t.Fatal(err)
	}
	if c.count() != before {
		t.Fatal("asked while another process was asking")
	}
	bad := append([]byte(nil), blob...)
	bad[len(bad)-1] ^= 1
	if _, err := Open("restore", "ABCD2345", bad); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	if c.count() != before+1 {
		t.Fatal("a failed open did not ask")
	}
	unlock()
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

// A deletion that does not move the keystore's stamp (an entry kept in
// another keychain) is still found and written back within the backstop:
// five minutes, as a heal needs a process that still holds the key.
func TestKeystoreBackstopHealsAnUnstampedDeletionWithinFiveMinutes(t *testing.T) {
	if confirmBackstop != 5*time.Minute {
		t.Fatalf("confirmBackstop %v, want 5m", confirmBackstop)
	}
	dir := isolate(t)
	f := &fakeStore{}
	useStamped(f)
	if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil {
		t.Fatal(err)
	}
	minutePasses(dir)
	if _, err := Seal("restore", "ABCD2345", []byte("x")); err != nil { // records the stamp
		t.Fatal(err)
	}
	f.mu.Lock()
	f.key = nil // deleted, and the stamp stays put
	f.mu.Unlock()
	for i := 1; i <= 5; i++ {
		minutePasses(dir)
		if _, err := Seal("restore", "ABCD2345", []byte("y")); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		healed := f.key != nil
		f.mu.Unlock()
		if healed {
			return
		}
	}
	t.Fatal("a deletion that left the stamp put was not written back within 5 minutes")
}
