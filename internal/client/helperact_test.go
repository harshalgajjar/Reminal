// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"reminal/internal/config"
	"reminal/internal/helper"
	"reminal/internal/helper/softpasskey"
)

type helperFakeExec struct {
	mu  sync.Mutex
	got []string
}

func (f *helperFakeExec) Do(r helper.Request) (helper.Result, error) {
	f.mu.Lock()
	f.got = append(f.got, r.Command)
	f.mu.Unlock()
	res := helper.Result{Desktop: "Winlogon", Session: 1}
	if r.Command == helper.CmdFrame {
		res.Frame, res.Width, res.Height = "U0NSRUVO", 4, 3
	}
	return res, nil
}

var helperRP = helper.RP{ID: "live.example", Origin: "https://live.example"}

// startTestHelper serves a helper, pinning pinned, on the test relay.
func startTestHelper(t *testing.T, pinned ...ed25519.PublicKey) (string, *helperFakeExec, *helper.Host) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	exec := &helperFakeExec{}
	pks, _ := helper.OpenPasskeys("")
	h := &helper.Host{
		Key:      key,
		Gate:     helper.NewGate(key.Public().(ed25519.PublicKey), pinned, time.Now().Add(-time.Second)),
		Exec:     exec,
		Passkeys: pks,
		Pairs:    helper.OpenPairBook(""),
		RP:       helperRP,
		Relay:    config.RelayWS(),
		Hostname: "box",
	}
	h.Notice(helper.EvAvailable)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { _ = h.Run(stop); close(done) }()
	t.Cleanup(func() { close(stop); <-done })
	return helper.ID(key.Public().(ed25519.PublicKey)), exec, h
}

func myDevicePub(t *testing.T) ed25519.PublicKey {
	t.Helper()
	k, err := loadOrCreateDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	return k.Public().(ed25519.PublicKey)
}

// dialUp retries until the helper has registered on the relay.
func dialUp(t *testing.T, id string, onNotice func(string)) *HelperConn {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := DialHelper(id, onNotice)
		if err == nil {
			t.Cleanup(c.Close)
			return c
		}
		if time.Now().After(deadline) {
			t.Fatalf("helper never answered: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Through a real relay: this device's owner key, the owner handshake on the
// helper's channel, a signed act and its answer; a replay of the same act
// refused; and the notice kept from before this device connected.
func TestHelperActsEndToEnd(t *testing.T) {
	isolateHome(t)
	startTestRelay(t)
	id, exec, _ := startTestHelper(t, myDevicePub(t))
	var notices []string
	c := dialUp(t, id, func(n string) { notices = append(notices, n) })
	a, err := SignHelperAct(id, helper.CmdHello, "", "")
	if err != nil {
		t.Fatal(err)
	}
	r1, err := c.Send(a, "")
	if err != nil || !r1.OK || r1.Desktop != "Winlogon" {
		t.Fatalf("hello: %+v %v", r1, err)
	}
	r2, err := c.Send(a, "")
	if err != nil || r2.OK || r2.Error != helper.ErrReplay.Error() {
		t.Fatalf("replay answered %+v %v", r2, err)
	}
	exec.mu.Lock()
	got := strings.Join(exec.got, ",")
	exec.mu.Unlock()
	if got != "hello" {
		t.Fatalf("executed %q", got)
	}
	if len(notices) != 1 || !strings.HasPrefix(notices[0], "Full control for box is available (the helper started at ") {
		t.Fatalf("notices = %q", notices)
	}
}

// The whole of full control: pair a passkey with the code, start with it
// naming a page key, act and see a frame in the session; and another
// connection with the same device key (an agent on that device) sees the
// session's answers go by but cannot read them, nor act in the session.
func TestHelperSessionEndToEnd(t *testing.T) {
	isolateHome(t)
	startTestRelay(t)
	devPub := myDevicePub(t)
	id, _, h := startTestHelper(t, devPub)
	helperPub, _ := helper.ParseID(id)
	device, _ := HelperDevice()
	auth, _ := softpasskey.New(helperRP.ID, helperRP.Origin)
	c := dialUp(t, id, nil)

	code, _ := h.Pairs.Open(helper.ID(devPub), time.Now())
	nonce, _ := helper.NewNonce()
	unix := time.Now().Unix()
	rc := helper.RegistrationChallenge(helperPub, helper.CmdPair, "", nonce, unix, devPub)
	args, _ := json.Marshal(map[string]any{"code": code, "passkey": auth.Create(rc)})
	if r, err := c.Send(helper.SignAt(device, helperPub, helper.CmdPair, string(args), "", nonce, unix), ""); err != nil || !r.OK {
		t.Fatalf("pair: %+v %v", r, err)
	}

	page, _ := ecdh.X25519().GenerateKey(rand.Reader)
	start, _ := SignHelperAct(id, helper.CmdStart, fmt.Sprintf(`{"session_key":%q}`, base64.StdEncoding.EncodeToString(page.PublicKey().Bytes())), "")
	ch, _ := start.Challenge()
	var as helper.Assertion
	b, _ := json.Marshal(auth.Get(ch))
	_ = json.Unmarshal(b, &as)
	start.Presence = &as
	r, err := c.Send(start, "")
	if err != nil || !r.OK {
		t.Fatalf("start: %+v %v", r, err)
	}
	if err := c.Open(r.Started, page); err != nil {
		t.Fatal(err)
	}
	sid := r.Started.ID

	other := dialUp(t, id, nil) // the same device key, without the page's key
	frame, _ := SignHelperAct(id, helper.CmdFrame, "", "")
	fr, err := c.Send(frame, sid)
	if err != nil || !fr.OK || fr.Frame != "U0NSRUVO" {
		t.Fatalf("frame in the session: %+v %v", fr, err)
	}
	// The other connection cannot act in the session: it has no key to seal
	// with, and an act sent outside it is refused.
	key, _ := SignHelperAct(id, helper.CmdKey, `{"vk":13}`, "")
	if rr, err := other.Send(key, ""); err != nil || rr.Error != helper.ErrNoSession.Error() {
		t.Fatalf("a key outside the session: %+v %v", rr, err)
	}
	if _, err := other.Send(key, sid); err == nil {
		t.Fatal("sent in a session it does not hold")
	}
	// Ended, the session's next act is answered at once with that.
	end, _ := SignHelperAct(id, helper.CmdEnd, "", "")
	if r, err := c.Send(end, sid); err != nil || !r.OK {
		t.Fatalf("end: %+v %v", r, err)
	}
	again, _ := SignHelperAct(id, helper.CmdFrame, "", "")
	if _, err := c.Send(again, sid); err != helper.ErrSessionEnded {
		t.Fatalf("an act in the ended session: %v", err)
	}
}

func TestHelperIgnoresAnUnpinnedDevice(t *testing.T) {
	isolateHome(t)
	startTestRelay(t)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	id, exec, _ := startTestHelper(t, other)
	time.Sleep(300 * time.Millisecond) // registered
	if _, err := HelperAct(id, helper.CmdHello, "", "", nil); err == nil {
		t.Fatal("an unpinned device was answered")
	}
	exec.mu.Lock()
	defer exec.mu.Unlock()
	if len(exec.got) != 0 {
		t.Fatalf("executed %v", exec.got)
	}
}

func TestHelperChannelURLMatchesConfig(t *testing.T) {
	t.Setenv("REMINAL_RELAY", "ws://relay.example/ws")
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	h := &helper.Host{Key: key}
	if got, want := helper.RelayChannelURL(config.RelayWS(), h.Channel()), config.SessionWS(h.Channel(), "agent"); got != want {
		t.Fatalf("helper dials %q, config builds %q", got, want)
	}
}
