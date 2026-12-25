// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"reminal/internal/crypto"
	"reminal/internal/helper"
)

// The page signs full-control acts itself (web/fullcontrol.js, buildAct).
// This is the act it makes from fixed inputs, as scripts/fullcontrol.test.mjs
// holds it byte for byte: made here the way the helper's own signer makes
// one, and taken by the helper's gate. A change to either side's transcript
// breaks one of the two.
const pageActVector = `{"helper":"rmnl_kpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpI","cmd":"pointer","args":"{\"x\":10,\"y\":20,\"act\":\"move\"}","nonce":"AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=","unix":1800000000,"device_pub":"ebVWLo/mVPlAeLES6KmLp5AfhTrmlb7X4OORC60ElmQ=","sig":"IiEinwUwan76IBNXPbt2jrCALHm2Pk526OqWfiC5OQTuTUixuriCaqq7+xdW6AGpmxTmmxbfooIIUOmcEWxLDQ=="}`

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func pageVectorKeys() (device ed25519.PrivateKey, helperPub ed25519.PublicKey) {
	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	device = ed25519.NewKeyFromSeed(seed)
	hp := make([]byte, 32)
	for i := range hp {
		hp[i] = 0x92
	}
	return device, ed25519.PublicKey(hp)
}

func TestPageActVector(t *testing.T) {
	device, helperPub := pageVectorKeys()
	nonce := make([]byte, 32)
	for i := range nonce {
		nonce[i] = byte(i)
	}
	const args = `{"x":10,"y":20,"act":"move"}`
	unix := int64(1_800_000_000)
	a := helper.Act{
		Helper:  helper.ID(helperPub),
		Command: helper.CmdPointer,
		Args:    args,
		Nonce:   b64(nonce),
		Unix:    unix,
	}
	a.DevicePub = b64(device.Public().(ed25519.PublicKey))
	a.Sig = b64(crypto.SignOwner(device, crypto.HelperActTranscript(helperPub, a.Command, []byte(args), "", nonce, unix)))
	got, _ := json.Marshal(a)
	if string(got) != pageActVector {
		t.Fatalf("the page's act is not the helper's:\npage %s\ngo   %s", pageActVector, got)
	}
	var page helper.Act
	if err := json.Unmarshal([]byte(pageActVector), &page); err != nil {
		t.Fatal(err)
	}
	g := helper.NewGate(helperPub, []ed25519.PublicKey{device.Public().(ed25519.PublicKey)}, time.Unix(unix-10, 0))
	if _, err := g.Take(page, time.Unix(unix, 0)); err != nil {
		t.Fatalf("the helper's gate refused the page's act: %v", err)
	}
}
