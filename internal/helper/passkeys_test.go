// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// presenceVectorPrefix pins TestPresenceChallengeBytes' challenge (hex),
// the vector given to the page in helper-plan.md.
const presenceVectorPrefix = "dd136e64fc88cb77d53012316eb25ec66cf38bcfee12dd4a446116d80ba19374"

func TestPairingTakesItsCodeOnce(t *testing.T) {
	b := OpenPairBook(filepath.Join(t.TempDir(), "pairing.json"))
	code, err := b.Open("dv_a", t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != pairLen || strings.ContainsAny(code, "01IO") {
		t.Fatalf("code %q", code)
	}
	if !b.IsOpen(t0) {
		t.Fatal("no window open")
	}
	// Typed as shown (with its dash, in lower case): the same code.
	typed := strings.ToLower(code[:4] + "-" + code[4:])
	if err := b.Try("dv_a", typed, "", t0.Add(time.Minute)); err != nil {
		t.Fatalf("right code: %v", err)
	}
	if err := b.Try("dv_a", code, "", t0.Add(time.Minute)); !errors.Is(err, ErrPairExpired) {
		t.Fatalf("the same code again: %v", err)
	}
	if b.IsOpen(t0) {
		t.Fatal("open after use")
	}
}

func TestPairingIsForOneDevice(t *testing.T) {
	b := OpenPairBook("")
	code, _ := b.Open("dv_a", t0)
	if err := b.Try("dv_b", code, "", t0); !errors.Is(err, ErrPairCode) {
		t.Fatalf("another device with the code: %v", err)
	}
	if err := b.Try("dv_a", code, "", t0); err != nil {
		t.Fatalf("its device: %v", err)
	}
}

// A window opened for one passkey registers that one only: another passkey
// of the same device, with the right code, is a wrong try (another holder
// of the device key that read the code cannot pair with it).
func TestPairingForOnePasskey(t *testing.T) {
	b := OpenPairBook("")
	code, _ := b.OpenFor("dv_a", "cred-page", t0)
	if err := b.Try("dv_a", code, "cred-other", t0); !errors.Is(err, ErrPairCode) {
		t.Fatalf("another passkey with the code: %v", err)
	}
	if err := b.Try("dv_a", code, "", t0); !errors.Is(err, ErrPairCode) {
		t.Fatalf("no passkey named with the code: %v", err)
	}
	if err := b.Try("dv_a", code, "cred-page", t0); err != nil {
		t.Fatalf("its passkey: %v", err)
	}
}

func TestPairingWrongCodesDoNotCloseTheWindowUntilTheFifth(t *testing.T) {
	b := OpenPairBook("")
	code, _ := b.Open("dv_a", t0)
	for i := 1; i < PairTries; i++ {
		if err := b.Try("dv_a", "WRONGCOD", "", t0); !errors.Is(err, ErrPairCode) {
			t.Fatalf("wrong try %d: %v", i, err)
		}
	}
	if err := b.Try("dv_a", code, "", t0); err != nil {
		t.Fatalf("the right code after %d wrong: %v", PairTries-1, err)
	}
	code, _ = b.Open("dv_a", t0)
	for i := 0; i < PairTries; i++ {
		_ = b.Try("dv_a", "WRONGCOD", "", t0)
	}
	if err := b.Try("dv_a", code, "", t0); !errors.Is(err, ErrPairExpired) {
		t.Fatalf("the right code after %d wrong: %v", PairTries, err)
	}
}

func TestPairingExpires(t *testing.T) {
	b := OpenPairBook("")
	if err := b.Try("dv_a", "ANYTHING", "", t0); !errors.Is(err, ErrPairExpired) {
		t.Fatalf("no window open: %v", err)
	}
	code, _ := b.Open("dv_a", t0)
	if err := b.Try("dv_a", code, "", t0.Add(PairWindow)); !errors.Is(err, ErrPairExpired) {
		t.Fatalf("after the window: %v", err)
	}
	if ErrPairCode.Error() == ErrPairExpired.Error() {
		t.Fatal("mismatch and expired read the same")
	}
}

func TestPasskeyStoreKeepsCountersAndRefusesDuplicates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "passkeys.json")
	s, err := OpenPasskeys(path)
	if err != nil {
		t.Fatal(err)
	}
	p := Passkey{Device: "dv_a", CredID: "id1", PublicKey: "k", Alg: AlgES256}
	if err := s.Add(p); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Passkey{Device: "dv_b", CredID: "id1"}); err == nil {
		t.Fatal("one credential registered twice")
	}
	if err := s.SetCounter("dv_a", "id1", 7); err != nil {
		t.Fatal(err)
	}
	again, err := OpenPasskeys(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := again.Find("dv_a", "id1"); !ok || got.Counter != 7 {
		t.Fatalf("after reopening: %+v %v", got, ok)
	}
	if _, ok := again.Find("dv_b", "id1"); ok {
		t.Fatal("found under another device")
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenPasskeys(path); err == nil {
		t.Fatal("an unreadable store opened as empty")
	}
}

// An administrator's removal (another process) is seen at once; a
// reinstall with fewer owners drops theirs.
func TestPasskeyStoreRemoveAndKeep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "passkeys.json")
	s, _ := OpenPasskeys(path)
	a := Passkey{Device: "dv_a", CredID: "a1", PublicKey: b64url.EncodeToString([]byte("ka"))}
	_ = s.Add(a)
	_ = s.Add(Passkey{Device: "dv_a", CredID: "a2", PublicKey: b64url.EncodeToString([]byte("kb"))})
	_ = s.Add(Passkey{Device: "dv_b", CredID: "b1", PublicKey: b64url.EncodeToString([]byte("kc"))})
	admin, _ := OpenPasskeys(path) // the administrator's command
	gone, err := admin.Remove(PasskeyName(a))
	if err != nil || len(gone) != 1 || gone[0].CredID != "a1" {
		t.Fatalf("remove by name: %+v %v", gone, err)
	}
	if _, ok := s.Find("dv_a", "a1"); ok {
		t.Fatal("the service still sees a removed passkey")
	}
	if gone, _ := admin.Remove("dv_nobody"); len(gone) != 0 {
		t.Fatal("removed what matched nothing")
	}
	if err := s.Keep([]string{"dv_b"}); err != nil {
		t.Fatal(err)
	}
	if len(s.ForDevice("dv_a")) != 0 || len(s.ForDevice("dv_b")) != 1 {
		t.Fatal("keep did not drop the unpinned device's passkeys")
	}
}
