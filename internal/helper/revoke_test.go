// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// revokeHost is a test host pinning the owner and a second device
// ("stranger" in keys), with the owner's passkey paired, saving what a
// revoke leaves in saved.
func revokeHost(t *testing.T) (*testHost, *[][]ed25519.PublicKey, *[]Reply) {
	t.Helper()
	th, _, sent := bannerHost(t)
	th.pair(t)
	var saved [][]ed25519.PublicKey
	th.SaveOwners = func(left []ed25519.PublicKey) error {
		saved = append(saved, left)
		return nil
	}
	return th, &saved, sent
}

func revokeArgs(pub ed25519.PublicKey) string { return `{"device":"` + ID(pub) + `"}` }

func (k keys) secondPub() ed25519.PublicKey { return k.stranger.Public().(ed25519.PublicKey) }

// revokeAct is the owner's revoke of pub, with the owner's passkey.
func (th *testHost) revokeAct(t *testing.T, pub ed25519.PublicKey) Act {
	t.Helper()
	a := th.k.act(t, CmdRevoke, revokeArgs(pub), "", th.now)
	present(t, &a, th.auth)
	return a
}

func TestRevokeUnpinsTheDeviceForGood(t *testing.T) {
	th, saved, sent := revokeHost(t)
	k := th.k
	second, _ := Sign(k.stranger, k.helperPub, CmdHello, "", "", th.now)
	if rep := th.Handle(second, ""); !rep.OK {
		t.Fatalf("second device before: %+v", rep)
	}
	inFlight, _ := Sign(k.stranger, k.helperPub, CmdHello, "", "", th.now) // signed before, sent after
	if rep := th.Handle(th.revokeAct(t, k.secondPub()), ""); !rep.OK {
		t.Fatalf("revoke: %+v", rep)
	}
	if len(*saved) != 1 || len((*saved)[0]) != 1 || !(*saved)[0][0].Equal(k.owner.Public().(ed25519.PublicKey)) {
		t.Fatalf("saved = %v", *saved)
	}
	if rep := th.Handle(inFlight, ""); rep.OK || rep.Error != ErrNotOwner.Error() {
		t.Fatalf("the revoked device's act: %+v", rep)
	}
	if th.Gate.IsOwner(k.secondPub()) {
		t.Fatal("still pinned")
	}
	var ev *Event
	for _, r := range *sent {
		if r.Event != nil && r.Event.Kind == EvRevoked {
			ev = r.Event
		}
	}
	if ev == nil || ev.Target != Fingerprint(k.secondPub()) || ev.Device != ownerFP(k) {
		t.Fatalf("revoked event = %+v", ev)
	}
	th.mu.Lock()
	rekey := th.rekey
	th.mu.Unlock()
	if !rekey {
		t.Fatal("no new channel key after a revoke")
	}
}

// A revoke takes the device's passkeys and its sessions with it.
func TestRevokeEndsTheDevicesSessionsAndPasskeys(t *testing.T) {
	th, _, _ := revokeHost(t)
	// The second device pairs and starts a session.
	code, _ := th.Pairs.Open(ID(th.k.secondPub()), th.now)
	second := softAuth(t)
	if rep := th.Handle(th.pairAct(t, th.k.stranger, second, code), ""); !rep.OK {
		t.Fatalf("second pair: %+v", rep)
	}
	if len(th.Passkeys.ForDevice(ID(th.k.secondPub()))) != 1 {
		t.Fatal("no passkey for the second device")
	}
	if rep := th.Handle(th.revokeAct(t, th.k.secondPub()), ""); !rep.OK {
		t.Fatalf("revoke: %+v", rep)
	}
	if len(th.Passkeys.ForDevice(ID(th.k.secondPub()))) != 0 {
		t.Fatal("the revoked device's passkey is kept")
	}
}

func TestRevokeNeedsTheOwnersPasskey(t *testing.T) {
	th, saved, _ := revokeHost(t)
	bare := th.k.act(t, CmdRevoke, revokeArgs(th.k.secondPub()), "", th.now)
	if rep := th.Handle(bare, ""); rep.Error != ErrPresence.Error() {
		t.Fatalf("revoke without the passkey: %+v", rep)
	}
	if len(*saved) != 0 || !th.Gate.IsOwner(th.k.secondPub()) {
		t.Fatal("a refused revoke changed the pins")
	}
}

func TestRevokeRefusesTheLastDevice(t *testing.T) {
	th, _, _ := revokeHost(t)
	if rep := th.Handle(th.revokeAct(t, th.k.secondPub()), ""); !rep.OK {
		t.Fatal(rep)
	}
	if rep := th.Handle(th.revokeAct(t, th.k.owner.Public().(ed25519.PublicKey)), ""); rep.Error != ErrLastOwner.Error() {
		t.Fatalf("revoking the last device: %+v", rep)
	}
}

func TestRevokeIsNeverAnAgents(t *testing.T) {
	th, _, _ := revokeHost(t)
	th.Gate.AllowAgents(th.now.Add(60e9), ownerKeyID(th.k))
	a := th.k.act(t, CmdRevoke, revokeArgs(th.k.secondPub()), AgentActor("claude"), th.now)
	present(t, &a, th.auth)
	if rep := th.Handle(a, ""); rep.Error != ErrOwnerOnly.Error() {
		t.Fatalf("an agent's revoke: %+v", rep)
	}
}

func TestRevokeRefusesWhatItCannotDo(t *testing.T) {
	th, _, _ := revokeHost(t)
	other := newKeys(t)
	if rep := th.Handle(th.revokeAct(t, other.owner.Public().(ed25519.PublicKey)), ""); rep.Error != ErrNotPinned.Error() {
		t.Fatalf("revoking an unpinned device: %+v", rep)
	}
	for _, args := range []string{`{}`, `{"device":"rmnl_x"}`, `{"device":"` + ID(th.k.secondPub()) + `","x":1}`} {
		a := th.k.act(t, CmdRevoke, args, "", th.now)
		present(t, &a, th.auth)
		if rep := th.Handle(a, ""); rep.OK || !strings.HasPrefix(rep.Error, ErrCommand.Error()) {
			t.Errorf("revoke %s: %+v", args, rep)
		}
	}
	th.SaveOwners = func([]ed25519.PublicKey) error { return errors.New("disk full") }
	if rep := th.Handle(th.revokeAct(t, th.k.secondPub()), ""); rep.OK || rep.Error != "disk full" {
		t.Fatalf("a save that fails: %+v", rep)
	}
	if !th.Gate.IsOwner(th.k.secondPub()) {
		t.Fatal("unpinned though the save failed")
	}
	th.SaveOwners = nil
	if rep := th.Handle(th.revokeAct(t, th.k.secondPub()), ""); rep.OK {
		t.Fatal("revoke taken with nothing to store it")
	}
}

func testConfig(t *testing.T, k keys) Config {
	t.Helper()
	one, two := ID(k.owner.Public().(ed25519.PublicKey)), ID(k.secondPub())
	before := uint32(0)
	return Config{
		Version: ConfigVersion, Owners: []string{one, two}, Relay: "wss://relay.example/ws",
		Origin: "https://relay.example", RPID: "relay.example",
		Labels: map[string]string{one: "Laptop", two: "Old phone"}, SAS: true, SASBefore: &before,
	}
}

func TestSaveOwnersKeepsTheRestOfTheConfig(t *testing.T) {
	k := newKeys(t)
	path := filepath.Join(t.TempDir(), "helper.json")
	cfg := testConfig(t, k)
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	if err := SaveOwners(path, []ed25519.PublicKey{k.owner.Public().(ed25519.PublicKey)}); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	one := ID(k.owner.Public().(ed25519.PublicKey))
	if len(got.Owners) != 1 || got.Owners[0] != one || len(got.Labels) != 1 || got.Labels[one] != "Laptop" {
		t.Fatalf("owners %v labels %v", got.Owners, got.Labels)
	}
	if got.Relay != cfg.Relay || got.Origin != cfg.Origin || !got.SAS || got.SASBefore == nil || *got.SASBefore != 0 {
		t.Fatalf("the rest changed: %+v", got)
	}
	if l := got.DeviceLabels()[Fingerprint(k.owner.Public().(ed25519.PublicKey))]; l != "Laptop" {
		t.Fatalf("DeviceLabels = %v", got.DeviceLabels())
	}
}

func TestSaveConfigIsAllOrNothing(t *testing.T) {
	k := newKeys(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "helper.json")
	cfg := testConfig(t, k)
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(path)
	renameFile = func(string, string) error { return errors.New("power cut") }
	t.Cleanup(func() { renameFile = os.Rename })
	if err := SaveOwners(path, []ed25519.PublicKey{k.owner.Public().(ed25519.PublicKey)}); err == nil {
		t.Fatal("save reported done")
	}
	if now, _ := os.ReadFile(path); !bytes.Equal(now, old) {
		t.Fatalf("the config changed on a failed save:\n%s", now)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("files left: %v", ents)
	}
	renameFile = os.Rename
	bad := cfg
	bad.Owners = nil
	if err := SaveConfig(path, bad); err == nil {
		t.Fatal("a config with no owners was written")
	}
	var c Config
	if err := json.Unmarshal(old, &c); err != nil || c.Check() != nil {
		t.Fatalf("written config: %v %v", err, c.Check())
	}
}

// Labels come from the install command line, cleaned for drawing.
func TestInstallLabels(t *testing.T) {
	k := newKeys(t)
	id := ID(k.owner.Public().(ed25519.PublicKey))
	o := InstallOptions{Owners: []string{id}, Labels: map[string]string{id: "Work‮ laptop"}, Relay: "wss://r.example/ws"}
	if l := o.Config().DeviceLabels()[Fingerprint(k.owner.Public().(ed25519.PublicKey))]; l != "Work laptop" {
		t.Fatalf("label = %q", l)
	}
}

func TestParseRequestRevoke(t *testing.T) {
	k := newKeys(t)
	pub := k.owner.Public().(ed25519.PublicKey)
	r, err := ParseRequest(CmdRevoke, `{"device":" `+ID(pub)+`"}`)
	if err != nil || r.Target != ID(pub) {
		t.Fatalf("got %+v, %v", r, err)
	}
	if !knownCommand(CmdRevoke) || !ownerOnly[CmdRevoke] || !needsPresence[CmdRevoke] {
		t.Fatal("revoke is not in the list as owner-only, with a passkey")
	}
}
