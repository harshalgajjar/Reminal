// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"reminal/internal/atrest"
	"reminal/internal/session"
)

// TestAForwardResealsItsPINWhenTheKeystoreOpens covers the PIN that could not
// be sealed when the forward first recorded itself (the keystore was locked):
// the record goes to disk without the PIN, and the next reconnect tick writes
// it in once the keystore is available — rather than leaving the owner's open
// link landing on the gate with no PIN to show for the forward's whole life.
func TestAForwardResealsItsPINWhenTheKeystoreOpens(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	atrest.ResetCacheForTest()

	tn := &Tunnel{sessionID: "FWDSEAL1", port: 7001, pin: "424242", startedAt: time.Now(), version: "9.9.9"}

	// Keystore locked when the forward first records itself.
	atrest.UnavailableForTest(true)
	if err := tn.recordForward(); err != nil {
		t.Fatalf("recordForward while locked should still write the record: %v", err)
	}
	if !tn.pinUnsealed.Load() {
		t.Fatal("a PIN that could not be sealed should be marked for a later reseal")
	}
	rec, err := session.ReadActiveByID("FWDSEAL1")
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if rec.PIN != "" {
		t.Fatalf("record should carry no PIN while the keystore was locked; got %q", rec.PIN)
	}

	// Keystore opens; the reconnect loop's tick reseals the record with its PIN.
	atrest.UnavailableForTest(false)
	tn.resealIfNeeded()
	if tn.pinUnsealed.Load() {
		t.Fatal("reseal should have cleared the flag once the keystore opened")
	}
	rec2, err := session.ReadActiveByID("FWDSEAL1")
	if err != nil {
		t.Fatalf("read back after reseal: %v", err)
	}
	if rec2.PIN != "424242" {
		t.Fatalf("after reseal the record should carry the PIN; got %q", rec2.PIN)
	}
}

// TestAForwardThatCannotRecordItselfDoesNotServe covers a record that cannot be
// written at all: the forward must fail rather than serve invisibly — nothing
// could list it, de-duplicate it, or `reminal stop <port>` it, and it would
// outlive all of them, served only until killed by pid.
func TestAForwardThatCannotRecordItselfDoesNotServe(t *testing.T) {
	// HOME is a regular file, so ~/.reminal cannot be created.
	notHome := filepath.Join(t.TempDir(), "iam-a-file")
	if err := os.WriteFile(notHome, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", notHome)
	t.Setenv("USERPROFILE", notHome)
	atrest.ResetCacheForTest()

	tn := &Tunnel{sessionID: "FWDNODIR", port: 7002, pin: "111111", startedAt: time.Now()}
	if err := tn.recordForward(); err == nil {
		t.Fatal("recordForward should return an error when the record cannot be written")
	}
}
