// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"reminal/internal/helper"
	"reminal/internal/helper/softpasskey"
)

// The owner's revoke through a real relay: with this device's passkey it
// unpins another device, is answered and told, then reaches the helper
// again on a fresh handshake (the channel key changed).
func TestHelperRevokeEndToEnd(t *testing.T) {
	isolateHome(t)
	startTestRelay(t)
	me := myDevicePub(t)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	id, _, h := startTestHelper(t, me, other)
	var mu sync.Mutex
	var saved [][]ed25519.PublicKey
	h.SaveOwners = func(left []ed25519.PublicKey) error {
		mu.Lock()
		saved = append(saved, left)
		mu.Unlock()
		return nil
	}
	helperPub, _ := helper.ParseID(id)
	device, _ := HelperDevice()
	auth, _ := softpasskey.New(helperRP.ID, helperRP.Origin)
	var notices []string
	c := dialUp(t, id, func(n string) { notices = append(notices, n) })

	code, _ := h.Pairs.Open(helper.ID(me), time.Now())
	nonce, _ := helper.NewNonce()
	unix := time.Now().Unix()
	rc := helper.RegistrationChallenge(helperPub, helper.CmdPair, "", nonce, unix, me)
	pargs, _ := json.Marshal(map[string]any{"code": code, "passkey": auth.Create(rc)})
	if r, err := c.Send(helper.SignAt(device, helperPub, helper.CmdPair, string(pargs), "", nonce, unix), ""); err != nil || !r.OK {
		t.Fatalf("pair: %+v %v", r, err)
	}

	args, err := HelperRevokeArgs(helper.ID(other))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := SignHelperAct(id, helper.CmdRevoke, args, "")
	ch, _ := a.Challenge()
	b, _ := json.Marshal(auth.Get(ch))
	var as helper.Assertion
	_ = json.Unmarshal(b, &as)
	a.Presence = &as
	rep, err := c.Send(a, "")
	if err != nil || !rep.OK {
		t.Fatalf("revoke: %+v, %v", rep, err)
	}
	mu.Lock()
	n := len(saved)
	mu.Unlock()
	if n != 1 || h.Gate.IsOwner(other) {
		t.Fatalf("saved %d times; still pinned %v", n, h.Gate.IsOwner(other))
	}
	// A fresh handshake still reaches it, under the new channel key.
	again := dialUp(t, id, nil)
	hello, _ := SignHelperAct(id, helper.CmdHello, "", "")
	if r, err := again.Send(hello, ""); err != nil || !r.OK {
		t.Fatalf("hello after the revoke: %+v %v", r, err)
	}
}
