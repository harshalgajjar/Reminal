// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"reminal/internal/crypto"
	"reminal/internal/protocol"
)

// helperInstallRig is an agent with a box and an enrolled owner, the
// setup and the OS stood in for, and every step it says kept.
type helperInstallRig struct {
	a     *Agent
	owner ed25519.PrivateKey
	ran   int
	sas   bool
	ids   []string // each step's req_id, as said
	// pending is a code a setup at the PC left (read once); took, the
	// times it was looked for.
	pending string
	took    int
	// forOwner: the owner id each take and setup was for (the asking
	// device's, so its code is one that device can pair with).
	forOwner []string
	// seal is the page's key for this rig's requests (seal_pub); cred, the
	// passkey it made first; setupCred, the passkey each setup was for.
	seal      *ecdh.PrivateKey
	cred      string
	setupCred []string
	installed bool     // full control set up here already
	clearCode []string // codes seen in the clear in a step as sent
}

// seenStage is a step as the page reads it: the code unwrapped with the
// request's own key.
type seenStage struct {
	Stage, Code, Error string
}

// rigCred is a credential id as a page makes one (base64url, 16 bytes).
const rigCred = "AAECAwQFBgcICQoLDA0ODw"

// ownerOf is the owner id of the rig's owner device.
func (r *helperInstallRig) ownerOf() string { return ownerID(r.owner.Public().(ed25519.PublicKey)) }

func newHelperInstallRig(t *testing.T, goos string, setup func(ctx context.Context, onPrompt func()) (string, error)) *helperInstallRig {
	t.Helper()
	isolateHome(t)
	key, err := crypto.NewSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	box, err := crypto.NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	seal, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := &helperInstallRig{a: &Agent{sessionID: "MACHINE1", box: box, machine: true}, seal: seal, cred: rigCred}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	if _, _, err := AddOwner(ownerID(pub), "test device"); err != nil {
		t.Skipf("cannot enrol an owner in this environment: %v", err)
	}
	r.owner = priv
	oldOS, oldSetup, oldPending, oldInstalled := helperInstallOS, helperSetup, helperTakePending, helperInstalled
	t.Cleanup(func() {
		helperInstallOS, helperSetup, helperTakePending, helperInstalled = oldOS, oldSetup, oldPending, oldInstalled
	})
	helperInstallOS = goos
	helperInstalled = func() bool { return r.installed }
	helperTakePending = func(owner string) (string, bool) {
		r.took++
		r.forOwner = append(r.forOwner, owner)
		c := r.pending
		r.pending = ""
		return c, c != ""
	}
	helperSetup = func(ctx context.Context, sas bool, pair, cred string, onPrompt func()) (string, error) {
		r.ran++
		r.sas = sas
		r.forOwner = append(r.forOwner, pair)
		r.setupCred = append(r.setupCred, cred)
		return setup(ctx, onPrompt)
	}
	return r
}

// request is the message's Data as the page sends it: a request id, the
// owner proof, the passkey it made first and its key for the code, sealed
// with the channel's box.
func (r *helperInstallRig) request(t *testing.T, p ownerProof) string {
	t.Helper()
	return r.sealed(t, map[string]any{"req_id": "r1", "proof": p})
}

// sealed is fields, with the rig's cred_id and seal_pub, in the channel's box.
func (r *helperInstallRig) sealed(t *testing.T, fields map[string]any) string {
	t.Helper()
	if _, ok := fields["cred_id"]; !ok {
		fields["cred_id"] = r.cred
	}
	if _, ok := fields["seal_pub"]; !ok {
		fields["seal_pub"] = base64.StdEncoding.EncodeToString(r.seal.PublicKey().Bytes())
	}
	b, _ := json.Marshal(fields)
	enc, err := r.a.box.Encrypt(b)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func (r *helperInstallRig) owned(t *testing.T) string {
	return r.request(t, signAction(t, r.owner, "MACHINE1", "helper_install", time.Now().Unix()))
}

// ownedPending is an owner's pending ask: a waiting code only, never a
// setup.
func (r *helperInstallRig) ownedPending(t *testing.T) string {
	t.Helper()
	return r.sealed(t, map[string]any{"req_id": "r1", "pending": true,
		"proof": signAction(t, r.owner, "MACHINE1", "helper_install", time.Now().Unix())})
}

// A setup run at the PC (an elevated `reminal add owner`) leaves its code
// for the page: an owner's ask, pending or a press, is answered with it and
// runs no second setup; a pending ask with none waiting is told none and
// runs nothing; a request not an owner's never takes it.
func TestHelperInstallGivesACodeASetupLeft(t *testing.T) {
	r := newHelperInstallRig(t, "windows", setupAllowed)
	_, guestPriv, _ := ed25519.GenerateKey(rand.Reader)
	r.pending = "P4R-7QZ"
	if got := r.steps(r.request(t, signAction(t, guestPriv, "MACHINE1", "helper_install", time.Now().Unix()))); len(got) != 1 || got[0].Stage != "failed" || got[0].Code != "" {
		t.Fatalf("a guest's ask: steps %+v, want one failed step and no code", got)
	}
	if r.took != 0 || r.pending == "" {
		t.Fatal("a guest's ask took the waiting code")
	}
	if got := r.steps(r.ownedPending(t)); !slices.Equal(got, []seenStage{{Stage: "done", Code: "P4R-7QZ"}}) || r.ran != 0 {
		t.Fatalf("a pending ask with a code waiting: steps %+v (ran %d), want [done P4R-7QZ] and no setup", got, r.ran)
	}
	if got := r.steps(r.ownedPending(t)); !slices.Equal(got, []seenStage{{Stage: "none"}}) || r.ran != 0 {
		t.Fatalf("a pending ask with none waiting: steps %+v (ran %d), want [none] and no setup", got, r.ran)
	}
	r.pending = "Z9K-2WD"
	if got := r.steps(r.owned(t)); !slices.Equal(got, []seenStage{{Stage: "done", Code: "Z9K-2WD"}}) || r.ran != 0 {
		t.Fatalf("a press with a code waiting: steps %+v (ran %d), want [done Z9K-2WD] and no second setup", got, r.ran)
	}
	// A pending ask is never a setup, on any OS.
	o := newHelperInstallRig(t, "linux", setupAllowed)
	if got := stagesOf(o.steps(o.ownedPending(t))); !slices.Equal(got, []string{"none"}) || o.ran != 0 {
		t.Fatalf("a pending ask off Windows: steps %v (ran %d), want [none]", got, o.ran)
	}
}

// steps runs one request and gives each step as the page that asked reads
// it. A done step's code is unwrapped with the request's key; it fails the
// test when the code is anywhere in the step as sent (every viewer of the
// channel hears it).
func (r *helperInstallRig) steps(data string) []seenStage {
	var out []seenStage
	r.ids = nil
	r.a.helperInstall(data, func(s helperInstallStage) {
		r.ids = append(r.ids, s.ReqID)
		seen := seenStage{Stage: s.Stage, Error: s.Error}
		if s.CodeWrap != nil {
			seen.Code = r.unwrap(s.CodeWrap)
			if raw, _ := json.Marshal(s); seen.Code != "" && strings.Contains(string(raw), seen.Code) {
				r.clearCode = append(r.clearCode, seen.Code)
			}
		}
		out = append(out, seen)
	})
	return out
}

// unwrap reads a wrapped code with the rig's seal key ("" when it cannot).
func (r *helperInstallRig) unwrap(w *codeWrap) string {
	eph, err := base64.StdEncoding.DecodeString(w.Eph)
	if err != nil {
		return ""
	}
	peer, err := crypto.PeerPublicKey(eph)
	if err != nil {
		return ""
	}
	shared, err := r.seal.ECDH(peer)
	if err != nil {
		return ""
	}
	exID, err := crypto.ParseExID(w.ExID)
	if err != nil {
		return ""
	}
	wrapped, err := base64.StdEncoding.DecodeString(w.Wrap)
	if err != nil {
		return ""
	}
	padded, err := crypto.UnwrapSessionKey(shared, exID, wrapped)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(padded), "\x00")
}

func stagesOf(ss []seenStage) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.Stage
	}
	return out
}

// setupAllowed is a setup the person at the PC allows: the prompt, then
// the pairing code.
func setupAllowed(_ context.Context, onPrompt func()) (string, error) {
	onPrompt()
	return "K7Q-2MX", nil
}

// The setup runs as the PC's administrator, so the request must come from
// an owner device of this machine, for this action, once.
func TestHelperInstallIsAnOwnersAlone(t *testing.T) {
	r := newHelperInstallRig(t, "windows", setupAllowed)
	_, guestPriv, _ := ed25519.GenerateKey(rand.Reader)
	for name, data := range map[string]string{
		"no data":           "",
		"not sealed":        "{}",
		"no proof":          r.request(t, ownerProof{}),
		"a guest's proof":   r.request(t, signAction(t, guestPriv, "MACHINE1", "helper_install", time.Now().Unix())),
		"another action's":  r.request(t, signAction(t, r.owner, "MACHINE1", "upgrade", time.Now().Unix())),
		"another machine's": r.request(t, signAction(t, r.owner, "MACHINE2", "helper_install", time.Now().Unix())),
	} {
		got := r.steps(data)
		if len(got) != 1 || got[0].Stage != "failed" || got[0].Error == "" || got[0].Code != "" {
			t.Errorf("%s: steps %+v, want one failed step with a reason and no code", name, got)
		}
	}
	if r.ran != 0 {
		t.Fatalf("the setup ran %d time(s) for a request that is not an owner's", r.ran)
	}
	data := r.owned(t)
	if got := stagesOf(r.steps(data)); !slices.Equal(got, []string{"asking", "done"}) {
		t.Fatalf("owner's request: steps %v, want [asking done]", got)
	}
	// Every owner's page on the channel hears each step: each names the
	// request it answers.
	if !slices.Equal(r.ids, []string{"r1", "r1"}) {
		t.Errorf("steps' req_id %q, want each the request's (r1)", r.ids)
	}
	if got := stagesOf(r.steps(data)); !slices.Equal(got, []string{"failed"}) || r.ran != 1 {
		t.Fatalf("a replayed proof: steps %v (ran %d), want [failed] and no second run", got, r.ran)
	}
}

// Each way the setup can end, as the card is told it: set up (with the
// pairing code, Ctrl+Alt+Del asked for), No at the prompt, a build that
// can't, and any other failure with its reason.
func TestHelperInstallSaysHowTheSetupEnded(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(context.Context, func()) (string, error)
		want  []seenStage
	}{
		{"installed", setupAllowed, []seenStage{{Stage: "asking"}, {Stage: "done", Code: "K7Q-2MX"}}},
		{"declined", func(_ context.Context, p func()) (string, error) { p(); return "", ErrHelperSetupDeclined },
			[]seenStage{{Stage: "asking"}, {Stage: "declined"}}},
		{"not Windows", func(context.Context, func()) (string, error) { return "", ErrHelperWindowsOnly },
			[]seenStage{{Stage: "unsupported"}}},
		{"a setup run by hand already", func(context.Context, func()) (string, error) { return "", ErrHelperSetupBusy },
			[]seenStage{{Stage: "busy"}}},
		{"failed", func(_ context.Context, p func()) (string, error) {
			p()
			return "", errors.New("no network on this computer")
		},
			[]seenStage{{Stage: "asking"}, {Stage: "failed", Error: "no network on this computer"}}},
		{"failed before the prompt", func(context.Context, func()) (string, error) { return "", errors.New("the download did not verify") },
			[]seenStage{{Stage: "failed", Error: "the download did not verify"}}},
	} {
		r := newHelperInstallRig(t, "windows", c.setup)
		if got := r.steps(r.owned(t)); !slices.Equal(got, c.want) {
			t.Errorf("%s: steps %+v, want %+v", c.name, got, c.want)
		}
		if !r.sas {
			t.Errorf("%s: the setup was not asked for Ctrl+Alt+Del", c.name)
		}
	}
}

// The code is the asking device's: a waiting one is looked for under its
// owner id, and a setup makes its code for it (a machine with several
// owners would otherwise pair the first of them).
func TestHelperInstallCodeIsTheAskingDevices(t *testing.T) {
	r := newHelperInstallRig(t, "windows", setupAllowed)
	r.steps(r.owned(t))
	want := r.ownerOf()
	if !slices.Equal(r.forOwner, []string{want, want}) {
		t.Fatalf("looked for and set up for %q, want the asking device %q both times", r.forOwner, want)
	}
	// And for the passkey that page made first: the code registers that one.
	if !slices.Equal(r.setupCred, []string{rigCred}) {
		t.Fatalf("set up for passkey %q, want the page's %q", r.setupCred, rigCred)
	}
}

// The page makes its passkey first and gives a key for the code: a request
// without either (an older page) is refused before anything is looked up
// or run, and a waiting code stays waiting.
func TestHelperInstallNeedsThePasskeyFirstAndAKey(t *testing.T) {
	r := newHelperInstallRig(t, "windows", setupAllowed)
	r.pending = "P4R-7QZ"
	proof := func() ownerProof { return signAction(t, r.owner, "MACHINE1", "helper_install", time.Now().Unix()) }
	for name, f := range map[string]map[string]any{
		"no passkey":         {"cred_id": ""},
		"a passkey id bad":   {"cred_id": "not base64url!"},
		"a passkey id short": {"cred_id": "AAEC"},
		"no key":             {"seal_pub": ""},
		"a key not X25519":   {"seal_pub": base64.StdEncoding.EncodeToString([]byte("short"))},
	} {
		f["req_id"], f["proof"] = "r1", proof()
		got := r.steps(r.sealed(t, f))
		if len(got) != 1 || got[0].Stage != "failed" || !strings.Contains(got[0].Error, "update this page") {
			t.Errorf("%s: steps %+v, want one failed step saying to update the page", name, got)
		}
	}
	if r.ran != 0 || r.took != 0 || r.pending == "" {
		t.Fatalf("an older page's request ran %d setups, took %d codes", r.ran, r.took)
	}
}

// The code goes back wrapped for the asking request's key alone, never in
// the clear in a step (every viewer of the channel hears each step).
func TestHelperInstallCodeIsWrappedForTheRequest(t *testing.T) {
	r := newHelperInstallRig(t, "windows", setupAllowed)
	got := r.steps(r.owned(t))
	if !slices.Equal(got, []seenStage{{Stage: "asking"}, {Stage: "done", Code: "K7Q-2MX"}}) {
		t.Fatalf("steps %+v, want asking then done with the code read by the request's key", got)
	}
	r.pending = "P4R-7QZ"
	if got := r.steps(r.ownedPending(t)); !slices.Equal(got, []seenStage{{Stage: "done", Code: "P4R-7QZ"}}) {
		t.Fatalf("a left code: steps %+v", got)
	}
	if len(r.clearCode) != 0 {
		t.Fatalf("codes in the clear in a step: %q", r.clearCode)
	}
	// Another key (another listener) reads nothing.
	other, _ := ecdh.X25519().GenerateKey(rand.Reader)
	r.pending = "Z9K-2WD"
	var w *codeWrap
	r.a.helperInstall(r.ownedPending(t), func(s helperInstallStage) { w = s.CodeWrap })
	if w == nil {
		t.Fatal("no wrapped code")
	}
	r.seal = other
	if c := r.unwrap(w); c != "" {
		t.Fatalf("another key read the code: %q", c)
	}
}

// Full control set up here already: no second setup, and the card is told
// so (its code is made at the computer). A code left for this device is
// still given.
func TestHelperInstallNoSetupWhenInstalled(t *testing.T) {
	r := newHelperInstallRig(t, "windows", setupAllowed)
	r.installed = true
	if got := r.steps(r.owned(t)); !slices.Equal(got, []seenStage{{Stage: "installed"}}) || r.ran != 0 {
		t.Fatalf("steps %+v (ran %d), want [installed] and no setup", got, r.ran)
	}
	r.pending = "P4R-7QZ"
	if got := r.steps(r.owned(t)); !slices.Equal(got, []seenStage{{Stage: "done", Code: "P4R-7QZ"}}) || r.ran != 0 {
		t.Fatalf("with a code left: steps %+v (ran %d)", got, r.ran)
	}
}

// Only Windows has the helper: elsewhere the card is told so, and nothing
// runs.
func TestHelperInstallElsewhereIsUnsupported(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		r := newHelperInstallRig(t, goos, setupAllowed)
		if got := stagesOf(r.steps(r.owned(t))); !slices.Equal(got, []string{"unsupported"}) || r.ran != 0 {
			t.Errorf("%s: steps %v (ran %d), want [unsupported] and no run", goos, got, r.ran)
		}
	}
}

// One setup at a time on a machine: a second press while one waits at the
// prompt is told busy and starts nothing.
func TestHelperInstallOneAtATime(t *testing.T) {
	release, started := make(chan struct{}), make(chan struct{})
	r := newHelperInstallRig(t, "windows", func(_ context.Context, p func()) (string, error) {
		p()
		close(started)
		<-release
		return "K7Q-2MX", nil
	})
	first := r.owned(t)
	done := make(chan []seenStage)
	go func() { done <- r.steps(first) }()
	<-started
	got := stagesOf(r.steps(r.owned(t)))
	close(release)
	if !slices.Equal(got, []string{"busy"}) {
		t.Errorf("a second press while one runs: steps %v, want [busy]", got)
	}
	if s := stagesOf(<-done); !slices.Equal(s, []string{"asking", "done"}) || r.ran != 1 {
		t.Errorf("the first: steps %v (ran %d), want [asking done] and one run", s, r.ran)
	}
}

// The setup is capped: one left at the prompt ends, as failed.
func TestHelperInstallRunIsCapped(t *testing.T) {
	old := helperInstallCap
	helperInstallCap = 50 * time.Millisecond
	t.Cleanup(func() { helperInstallCap = old })
	r := newHelperInstallRig(t, "windows", func(ctx context.Context, p func()) (string, error) {
		p()
		<-ctx.Done()
		return "", ctx.Err()
	})
	got := r.steps(r.owned(t))
	if !slices.Equal(stagesOf(got), []string{"asking", "failed"}) || got[1].Error == "" {
		t.Fatalf("steps %+v, want [asking failed] with a reason", got)
	}
}

// The message is the machine channel's alone: its last step carries the
// pairing code, and a session's key is every PIN guest's. The relay passes
// it on.
func TestHelperInstallIsTheMachineChannelsAlone(t *testing.T) {
	if protocol.TypeHelperInstall != "helper_install" {
		t.Fatalf("type %q", protocol.TypeHelperInstall)
	}
	if !(&Agent{machine: true}).servesOnThisChannel(protocol.TypeHelperInstall) {
		t.Error("the machine channel refuses helper_install")
	}
	if (&Agent{}).servesOnThisChannel(protocol.TypeHelperInstall) {
		t.Error("a session agent serves helper_install: a PIN guest would be told the pairing code")
	}
	if !slices.Contains(machineCaps(), "helper_install") {
		t.Error("helper_install is not in the machine's caps")
	}
}
