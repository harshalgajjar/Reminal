// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"reminal/internal/helper/softpasskey"
)

// allowFrom is an agent_allow for an hour, signed by dev, with a's passkey.
func (th *testHost) allowFrom(t *testing.T, dev ed25519.PrivateKey, a *softpasskey.Authenticator) Act {
	t.Helper()
	act, err := Sign(dev, th.k.helperPub, CmdAgentAllow, fmt.Sprintf(`{"until":%d}`, th.now.Add(time.Hour).Unix()), "", th.now)
	if err != nil {
		t.Fatal(err)
	}
	present(t, &act, a)
	return act
}

// An allow is the allowing device's: another pinned device's key, which
// needs no passkey for an agent's act, cannot act as an agent under it.
func TestAgentAllowIsTheAllowingDevicesOnly(t *testing.T) {
	th := newTestHost(t)
	th.pair(t)
	agent := AgentActor("claude")
	if rep := th.Handle(th.allowFrom(t, th.k.owner, th.auth), ""); !rep.OK {
		t.Fatalf("owner's allow: %+v", rep)
	}
	other, _ := Sign(th.k.stranger, th.k.helperPub, CmdKey, `{"vk":13}`, agent, th.now)
	if rep := th.Handle(other, ""); rep.OK || !strings.Contains(rep.Error, "another device") {
		t.Fatalf("an agent act signed by another pinned device: %+v", rep)
	}
	if done := th.exec.commands(); len(done) != 0 {
		t.Fatalf("done on the machine: %v", done)
	}
	if rep := th.Handle(th.k.act(t, CmdKey, `{"vk":13}`, agent, th.now), ""); !rep.OK {
		t.Fatalf("the allowing device's agent: %+v", rep)
	}
}

// Revoking the device that allowed agents ends its allow, and every owner
// is told.
func TestRevokingTheAllowingDeviceEndsTheAllow(t *testing.T) {
	th, _, sent := revokeHost(t)
	code, _ := th.Pairs.Open(ID(th.k.secondPub()), th.now)
	second := softAuth(t)
	if rep := th.Handle(th.pairAct(t, th.k.stranger, second, code), ""); !rep.OK {
		t.Fatalf("second pair: %+v", rep)
	}
	if rep := th.Handle(th.allowFrom(t, th.k.stranger, second), ""); !rep.OK {
		t.Fatalf("second device's allow: %+v", rep)
	}
	if rep := th.Handle(th.revokeAct(t, th.k.secondPub()), ""); !rep.OK {
		t.Fatalf("revoke: %+v", rep)
	}
	if u := th.Gate.AgentsUntil(th.now); !u.IsZero() {
		t.Fatalf("agents still allowed until %v after the allowing device was revoked", u)
	}
	told := false
	for _, r := range *sent {
		if r.Event != nil && r.Event.Kind == EvAgentsOff {
			told = true
		}
	}
	if !told || !strings.Contains(th.notices(), "Agents can no longer use full control of box") {
		t.Fatalf("not told (event %v):\n%s", told, th.notices())
	}
	if rep := th.Handle(th.k.act(t, CmdKey, `{"vk":13}`, AgentActor("claude"), th.now), ""); rep.OK {
		t.Fatal("an agent act taken after the allow ended")
	}
}

// Starting full control needs the passkey's PIN or biometrics, as allowing
// agents does: a touch alone starts nothing.
func TestStartNeedsUserVerification(t *testing.T) {
	th := newTestHost(t)
	th.pair(t)
	th.auth.UV = false
	if rep := th.Handle(th.startAct(t), ""); rep.OK || rep.Started != nil || !strings.Contains(rep.Error, "PIN or biometrics") {
		t.Fatalf("start with a touch only: %+v", rep)
	}
	th.auth.UV = true
	if rep := th.Handle(th.startAct(t), ""); !rep.OK || rep.Started == nil {
		t.Fatalf("start with UV: %+v", rep)
	}
}

// A nonce forgotten once its act was out of the window stays refused when
// the wall clock is then set back into that window.
func TestReplayRefusedAfterTheClockIsSetBack(t *testing.T) {
	th := newTestHost(t)
	g := NewGate(th.k.helperPub, []ed25519.PublicKey{th.k.owner.Public().(ed25519.PublicKey)}, t0.Add(-time.Second))
	var mono time.Duration
	g.mono = func() time.Duration { return mono }
	first := th.k.act(t, CmdHello, "", "", t0)
	if _, err := g.Take(first, t0); err != nil {
		t.Fatal(err)
	}
	mono = 40 * time.Second
	later := th.k.act(t, CmdHello, "", "", t0.Add(40*time.Second))
	if _, err := g.Take(later, t0.Add(40*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Take(first, t0.Add(5*time.Second)); err == nil {
		t.Fatal("a forgotten act taken again after the clock was set back")
	}
}

// The program's .new copy never keeps the permissions of a file already
// there (the bytes go into a file made anew, with the folder's).
func TestCreateFreshDoesNotKeepAnOldFilesPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits; on Windows a file made anew takes the folder's inherited ACL")
	}
	path := filepath.Join(t.TempDir(), "reminal-helper.exe.new")
	if err := os.WriteFile(path, []byte("planted"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	f, err := createFresh(path)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("new")
	f.Close()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the new copy kept the old file's mode %v", st.Mode().Perm())
	}
	if b, _ := os.ReadFile(path); string(b) != "new" {
		t.Fatalf("content %q", b)
	}
}
