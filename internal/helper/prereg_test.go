// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"reminal/internal/crypto"
	"reminal/internal/helper/softpasskey"
)

// preregPairAct is the pair act of a passkey the page made before the
// helper existed (Set up full control): its attestation signed
// HelperPreregChallenge of the device and the page's nonce and time, which
// the act's args carry.
func (th *testHost) preregPairAct(t *testing.T, reg softpasskey.Registration, code string, pnonce []byte, punix int64) Act {
	t.Helper()
	nonce, _ := NewNonce()
	args, _ := json.Marshal(map[string]any{"code": code, "passkey": reg,
		"prereg": map[string]any{"nonce": base64.StdEncoding.EncodeToString(pnonce), "unix": punix}})
	return SignAt(th.k.owner, th.k.helperPub, CmdPair, string(args), "", nonce, th.now.Unix())
}

// A passkey made first registers with a window opened for it, its prereg
// nonce and time in the act: another passkey of the same device with the
// same code is refused (another holder of the device key that read the
// code), and so is one whose prereg is too old or does not match what its
// attestation signed.
func TestPairAPasskeyMadeBeforeTheHelper(t *testing.T) {
	th := newTestHost(t)
	dev := th.k.owner.Public().(ed25519.PublicKey)
	pnonce := []byte("page-nonce-16byt")
	punix := th.now.Add(-5 * time.Minute).Unix()
	mine := th.auth.Create(crypto.HelperPreregChallenge(dev, pnonce, punix))
	code, err := th.Pairs.OpenFor(ownerKeyID(th.k), mine.CredID, th.now)
	if err != nil {
		t.Fatal(err)
	}

	// Another holder of the device key, with the code read off the channel
	// and a passkey of its own: a wrong try, nothing registered.
	other := softAuth(t)
	theirs := other.Create(crypto.HelperPreregChallenge(dev, pnonce, punix))
	if rep := th.Handle(th.preregPairAct(t, theirs, code, pnonce, punix), ""); rep.OK {
		t.Fatalf("another passkey paired with the page's code: %+v", rep)
	}
	// The page's passkey, but its prereg not what it signed.
	if rep := th.Handle(th.preregPairAct(t, mine, code, []byte("other-nonce-16by"), punix), ""); rep.OK {
		t.Fatalf("a prereg its attestation did not sign: %+v", rep)
	}
	if rep := th.Handle(th.preregPairAct(t, mine, code, pnonce, punix), ""); !rep.OK {
		t.Fatalf("the page's passkey with its code: %+v", rep)
	}
	if got := th.Passkeys.ForDevice(ownerKeyID(th.k)); len(got) != 1 || got[0].CredID != mine.CredID {
		t.Fatalf("passkeys %+v, want the page's alone", got)
	}
}

// A prereg older than PreregMaxAge (or from the future) is refused.
func TestPairPreregTooOld(t *testing.T) {
	th := newTestHost(t)
	dev := th.k.owner.Public().(ed25519.PublicKey)
	pnonce := []byte("page-nonce-16byt")
	for name, at := range map[string]time.Time{
		"too old":    th.now.Add(-PreregMaxAge - time.Minute),
		"the future": th.now.Add(5 * time.Minute),
	} {
		reg := th.auth.Create(crypto.HelperPreregChallenge(dev, pnonce, at.Unix()))
		code, _ := th.Pairs.OpenFor(ownerKeyID(th.k), reg.CredID, th.now)
		if rep := th.Handle(th.preregPairAct(t, reg, code, pnonce, at.Unix()), ""); rep.OK {
			t.Errorf("%s: paired", name)
		}
	}
}
