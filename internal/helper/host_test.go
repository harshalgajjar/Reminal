// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"reminal/internal/crypto"
	"reminal/internal/helper/softpasskey"
	"reminal/internal/protocol"
)

// fakeExec records what reached the machine.
type fakeExec struct {
	mu  sync.Mutex
	got []Request
	err error
}

func (f *fakeExec) Do(r Request) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, r)
	res := Result{Desktop: "Winlogon", Session: 1}
	switch r.Command {
	case CmdFrame:
		res.Frame, res.Width, res.Height = "AAAA", 4, 3
	case CmdHello:
		res.SignedIn = true
	}
	return res, f.err
}

func (f *fakeExec) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.got {
		out = append(out, r.Command)
	}
	return out
}

type testHost struct {
	*Host
	k     keys
	exec  *fakeExec
	now   time.Time
	logMu sync.Mutex
	lines []string
	auth  *softpasskey.Authenticator // the owner device's passkey
	page  *ecdh.PrivateKey           // the page's session key
	sid   string                     // the session started, "" for none
}

func newTestHost(t *testing.T) *testHost {
	t.Helper()
	_, hk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k := newKeys(t)
	k.helperPub = hk.Public().(ed25519.PublicKey)
	pks, _ := OpenPasskeys("")
	th := &testHost{k: k, exec: &fakeExec{}, now: t0, auth: softAuth(t)}
	th.Host = &Host{
		Key:      hk,
		Gate:     NewGate(k.helperPub, []ed25519.PublicKey{k.owner.Public().(ed25519.PublicKey), k.stranger.Public().(ed25519.PublicKey)}, t0.Add(-time.Second)),
		Exec:     th.exec,
		Passkeys: pks,
		Pairs:    OpenPairBook(""),
		RP:       testRP,
		Hostname: "box",
		Version:  "v-test",
		Now:      func() time.Time { return th.now },
		Log: func(e Entry) {
			th.logMu.Lock()
			th.lines = append(th.lines, e.String())
			th.logMu.Unlock()
		},
	}
	return th
}

func (th *testHost) log() string {
	th.logMu.Lock()
	defer th.logMu.Unlock()
	return strings.Join(th.lines, "\n")
}

func (th *testHost) notices() string {
	var out []string
	for _, n := range th.book().Untold("reader") {
		out = append(out, n.Text)
	}
	return strings.Join(out, "\n")
}

func ownerFP(k keys) string { return Fingerprint(k.owner.Public().(ed25519.PublicKey)) }

// ownerKeyID is the owner device's full id: what passkeys, sessions and
// pairing windows are keyed by.
func ownerKeyID(k keys) string { return ID(k.owner.Public().(ed25519.PublicKey)) }

// pairAct makes a pair act for code, registering a's credential.
func (th *testHost) pairAct(t *testing.T, device ed25519.PrivateKey, a *softpasskey.Authenticator, code string) Act {
	t.Helper()
	nonce, _ := NewNonce()
	unix := th.now.Unix()
	rc := RegistrationChallenge(th.k.helperPub, CmdPair, "", nonce, unix, device.Public().(ed25519.PublicKey))
	args, _ := json.Marshal(map[string]any{"code": code, "passkey": a.Create(rc)})
	return SignAt(device, th.k.helperPub, CmdPair, string(args), "", nonce, unix)
}

// pair registers th.auth for the owner device with a fresh code.
func (th *testHost) pair(t *testing.T) {
	t.Helper()
	code, err := th.Pairs.Open(ownerKeyID(th.k), th.now)
	if err != nil {
		t.Fatal(err)
	}
	if rep := th.Handle(th.pairAct(t, th.k.owner, th.auth, code), ""); !rep.OK {
		t.Fatalf("pair: %+v", rep)
	}
}

// present adds an assertion by a over the act.
func present(t *testing.T, act *Act, a *softpasskey.Authenticator) {
	t.Helper()
	ch, err := act.Challenge()
	if err != nil {
		t.Fatal(err)
	}
	as := conv[Assertion](t, a.Get(ch))
	act.Presence = &as
}

func (th *testHost) startAct(t *testing.T) Act {
	t.Helper()
	page, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	th.page = page
	a := th.k.act(t, CmdStart, fmt.Sprintf(`{"session_key":%q}`, base64.StdEncoding.EncodeToString(page.PublicKey().Bytes())), "", th.now)
	present(t, &a, th.auth)
	return a
}

// start pairs (once) and starts a session.
func (th *testHost) start(t *testing.T) Reply {
	t.Helper()
	if len(th.Passkeys.ForDevice(ownerKeyID(th.k))) == 0 {
		th.pair(t)
	}
	rep := th.Handle(th.startAct(t), "")
	if !rep.OK || rep.Started == nil {
		t.Fatalf("start: %+v", rep)
	}
	th.sid = rep.Started.ID
	return rep
}

// do is an owner act in the started session.
func (th *testHost) do(t *testing.T, cmd, args string) Reply {
	t.Helper()
	return th.Handle(th.k.act(t, cmd, args, "", th.now), th.sid)
}

func TestHostDoesActsInASessionAndLogsIt(t *testing.T) {
	th := newTestHost(t)
	th.start(t)
	if rep := th.do(t, CmdText, `{"text":"hunter2"}`); !rep.OK || rep.Desktop != "Winlogon" {
		t.Fatalf("text: %+v", rep)
	}
	th.do(t, CmdKey, `{"vk":13}`)
	th.do(t, CmdSAS, "")
	if got := strings.Join(th.exec.commands(), ","); got != "text,key,sas" {
		t.Fatalf("executed %s", got)
	}
	th.do(t, CmdEnd, "")
	log := th.log()
	for _, want := range []string{"sas by dv_", "control session ended by " + ownerFP(th.k) + ": 0 frame, 0 pointer, 1 key, 1 text acts",
		"note control session started from " + ownerFP(th.k) + " (passkey with PIN or biometrics)",
		"note Full control of box started from " + ownerFP(th.k), "note Full control of box ended after 1 min"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "text by") || strings.Contains(log, "hunter2") {
		t.Fatalf("input logged one by one, or the text typed:\n%s", log)
	}
}

// The device key alone does not reach the screen: an owner's acts on the
// machine come in a session that device started with its passkey.
func TestHostRefusesOwnerInputOutsideASession(t *testing.T) {
	th := newTestHost(t)
	for _, cmd := range []string{CmdFrame, CmdKey, CmdText, CmdPointer, CmdSAS} {
		args := map[string]string{CmdKey: `{"vk":13}`, CmdText: `{"text":"a"}`, CmdPointer: `{"x":1,"y":1,"act":"move"}`}[cmd]
		if rep := th.Handle(th.k.act(t, cmd, args, "", th.now), ""); rep.OK || rep.Error != ErrNoSession.Error() {
			t.Errorf("%s outside a session: %+v", cmd, rep)
		}
	}
	th.start(t)
	if rep := th.Handle(th.k.act(t, CmdKey, `{"vk":13}`, "", th.now), "not-a-session"); rep.OK || rep.Error != ErrNoSession.Error() {
		t.Fatalf("an unknown session: %+v", rep)
	}
	if len(th.exec.got) != 0 {
		t.Fatalf("executed %v", th.exec.commands())
	}
}

func TestHostStartNeedsTheDevicesPasskey(t *testing.T) {
	th := newTestHost(t)
	if rep := th.Handle(th.startAct(t), ""); rep.Error != ErrNoPasskey.Error() {
		t.Fatalf("no passkey yet: %+v", rep)
	}
	th.pair(t)
	bare := th.startAct(t)
	bare.Presence = nil
	if rep := th.Handle(bare, ""); rep.Error != ErrPresence.Error() {
		t.Fatalf("no assertion: %+v", rep)
	}
	other := th.startAct(t)
	present(t, &other, softAuth(t)) // a passkey never registered here
	if rep := th.Handle(other, ""); rep.Error != ErrUnknownKey.Error() {
		t.Fatalf("an unregistered passkey: %+v", rep)
	}
	moved := th.startAct(t)
	hello := th.k.act(t, CmdHello, "", "", th.now)
	present(t, &hello, th.auth)
	moved.Presence = hello.Presence // an assertion for another act
	if rep := th.Handle(moved, ""); rep.Error != ErrChallenge.Error() {
		t.Fatalf("an assertion for another act: %+v", rep)
	}
	if rep := th.Handle(th.startAct(t), ""); !rep.OK {
		t.Fatalf("a good start after those: %+v", rep)
	}
}

// Only the page that started a session can open what it sends, and only
// that device acts in it.
func TestHostSessionIsSealedToThePage(t *testing.T) {
	th := newTestHost(t)
	rep := th.start(t)
	o := rep.Started
	if o.Expires != t0.Add(MaxSession).Unix() {
		t.Fatalf("expires %d", o.Expires)
	}
	eph, _ := base64.StdEncoding.DecodeString(o.Eph)
	wrap, _ := base64.StdEncoding.DecodeString(o.Wrap)
	exID, _ := crypto.ParseExID(o.ExID)
	peer, err := crypto.PeerPublicKey(eph)
	if err != nil {
		t.Fatal(err)
	}
	shared, _ := th.page.ECDH(peer)
	key, err := crypto.UnwrapSessionKey(shared, exID, wrap)
	if err != nil {
		t.Fatalf("the page cannot open its session: %v", err)
	}
	other, _ := ecdh.X25519().GenerateKey(rand.Reader)
	shared2, _ := other.ECDH(peer)
	if _, err := crypto.UnwrapSessionKey(shared2, exID, wrap); err == nil {
		t.Fatal("another key opened the session")
	}
	// A frame answered in the session: in the channel's box, only sealed.
	channelKey, _ := crypto.NewSessionKey()
	th.box, _ = crypto.NewBox(channelKey)
	raw, err := th.wire(Reply{OK: true, Result: Result{Frame: "SCREEN"}}, th.sid)
	if err != nil {
		t.Fatal(err)
	}
	var msg protocol.Message
	_ = json.Unmarshal(raw, &msg)
	outer, err := th.box.Decrypt(msg.Data)
	if err != nil || strings.Contains(string(outer), "SCREEN") {
		t.Fatalf("the channel's box shows the frame: %s %v", outer, err)
	}
	var sr sealedReply
	_ = json.Unmarshal(outer, &sr)
	sbox, _ := crypto.NewBox(key)
	inner, err := sbox.Decrypt(sr.Sealed)
	if err != nil || !strings.Contains(string(inner), "SCREEN") || sr.Session != th.sid {
		t.Fatalf("the session's key does not open it: %s %v", inner, err)
	}
	// Another pinned device's act in this session: refused.
	theirs, _ := Sign(th.k.stranger, th.k.helperPub, CmdKey, `{"vk":13}`, "", th.now)
	if rep := th.Handle(theirs, th.sid); rep.Error != ErrNotYours.Error() {
		t.Fatalf("another device in this session: %+v", rep)
	}
}

func TestHostSessionEndsWithEndIdleOrItsCap(t *testing.T) {
	th := newTestHost(t)
	th.start(t)
	th.do(t, CmdEnd, "")
	if rep := th.do(t, CmdKey, `{"vk":13}`); rep.Error != ErrNoSession.Error() {
		t.Fatalf("after end: %+v", rep)
	}
	th.start(t)
	th.now = t0.Add(IdleEnd + time.Second)
	th.Expire()
	if !strings.Contains(th.log(), "ended (no activity") {
		t.Fatalf("no idle end:\n%s", th.log())
	}
	th.start(t)
	for i := 0; i < 70; i++ { // busy all along, a minute at a time
		th.now = th.now.Add(time.Minute)
		th.do(t, CmdKey, `{"vk":13}`)
	}
	if !strings.Contains(th.log(), "ended (it had run for 1h0m0s") || !strings.Contains(th.notices(), "Full control of box ended after 60 min") {
		t.Fatalf("no end at the cap:\n%s", th.log())
	}
}

// Agents: allowed only with the passkey's PIN or biometrics, never able to
// start a session or allow themselves.
func TestHostAgentAllowNeedsUserVerification(t *testing.T) {
	th := newTestHost(t)
	th.pair(t)
	agent := AgentActor("claude")
	allow := func() Act {
		a := th.k.act(t, CmdAgentAllow, fmt.Sprintf(`{"until":%d}`, t0.Add(time.Hour).Unix()), "", th.now)
		present(t, &a, th.auth)
		return a
	}
	th.auth.UV = false
	if rep := th.Handle(allow(), ""); rep.Error != ErrNeedUV.Error() {
		t.Fatalf("a touch only: %+v", rep)
	}
	th.auth.UV = true
	if rep := th.Handle(allow(), ""); !rep.OK {
		t.Fatalf("with UV: %+v", rep)
	}
	if rep := th.Handle(th.k.act(t, CmdKey, `{"vk":13}`, agent, th.now), ""); !rep.OK {
		t.Fatalf("an allowed agent's key: %+v", rep)
	}
	start := th.startAct(t)
	start.Actor = agent // re-signed below as the agent's
	start = th.k.act(t, CmdStart, start.Args, agent, th.now)
	present(t, &start, th.auth)
	if rep := th.Handle(start, ""); rep.Error != ErrOwnerOnly.Error() {
		t.Fatalf("an agent starting: %+v", rep)
	}
	if !strings.Contains(th.notices(), "Full control of box started from claude (allowed on dv_") {
		t.Fatalf("notices:\n%s", th.notices())
	}
	th.Handle(th.k.act(t, CmdAgentEnd, "", "", th.now), "")
	if rep := th.Handle(th.k.act(t, CmdKey, `{"vk":13}`, agent, th.now), ""); rep.OK {
		t.Fatal("agent act taken after agent_end")
	}
}

func TestHostPairing(t *testing.T) {
	th := newTestHost(t)
	code, _ := th.Pairs.Open(ownerKeyID(th.k), th.now)
	if rep := th.Handle(th.pairAct(t, th.k.owner, th.auth, "WRONGCOD"), ""); rep.Error != ErrPairCode.Error() {
		t.Fatalf("wrong code: %+v", rep)
	}
	// A credential that does not check out spends no try.
	bad := th.pairAct(t, th.k.owner, th.auth, code)
	var args map[string]any
	_ = json.Unmarshal([]byte(bad.Args), &args)
	args["passkey"].(map[string]any)["alg"] = -8
	b, _ := json.Marshal(args)
	bad = th.k.act(t, CmdPair, string(b), "", th.now)
	if rep := th.Handle(bad, ""); rep.OK {
		t.Fatal("a malformed credential registered")
	}
	// The window is for the owner device: another pinned device's try fails.
	if rep := th.Handle(th.pairAct(t, th.k.stranger, softAuth(t), code), ""); rep.Error != ErrPairCode.Error() {
		t.Fatalf("the code from another device: %+v", rep)
	}
	if rep := th.Handle(th.pairAct(t, th.k.owner, th.auth, code), ""); !rep.OK {
		t.Fatalf("right code: %+v", rep)
	}
	pk := th.Passkeys.ForDevice(ownerKeyID(th.k))
	if len(pk) != 1 || !strings.Contains(th.notices(), "Passkey "+PasskeyName(pk[0])+" was added for "+ownerFP(th.k)) {
		t.Fatalf("passkeys %+v, notices:\n%s", pk, th.notices())
	}
	// Used once: the same code again, even for a second credential, is over.
	if rep := th.Handle(th.pairAct(t, th.k.owner, softAuth(t), code), ""); rep.OK {
		t.Fatal("the code was taken twice")
	}
	code2, _ := th.Pairs.Open(ownerKeyID(th.k), th.now)
	if rep := th.Handle(th.pairAct(t, th.k.owner, softAuth(t), code2), ""); rep.Error != ErrPaired.Error() {
		t.Fatalf("a second first passkey: %+v", rep)
	}
	th.now = th.now.Add(PairWindow)
	if rep := th.Handle(th.pairAct(t, th.k.stranger, softAuth(t), code2), ""); rep.Error != ErrPairExpired.Error() {
		t.Fatalf("after the window: %+v", rep)
	}
}

func TestHostPasskeyAddNeedsAnExistingPasskey(t *testing.T) {
	th := newTestHost(t)
	th.pair(t)
	second := softAuth(t)
	add := func(withPresence bool) Act {
		nonce, _ := NewNonce()
		unix := th.now.Unix()
		rc := RegistrationChallenge(th.k.helperPub, CmdPasskeyAdd, "", nonce, unix, th.k.owner.Public().(ed25519.PublicKey))
		args, _ := json.Marshal(map[string]any{"passkey": second.Create(rc)})
		a := SignAt(th.k.owner, th.k.helperPub, CmdPasskeyAdd, string(args), "", nonce, unix)
		if withPresence {
			present(t, &a, th.auth)
		}
		return a
	}
	if rep := th.Handle(add(false), ""); rep.Error != ErrPresence.Error() {
		t.Fatalf("without the first passkey: %+v", rep)
	}
	if rep := th.Handle(add(true), ""); !rep.OK {
		t.Fatalf("with it: %+v", rep)
	}
	if n := len(th.Passkeys.ForDevice(ownerKeyID(th.k))); n != 2 {
		t.Fatalf("%d passkeys", n)
	}
}

func TestHostLimitsStartsPerDevice(t *testing.T) {
	th := newTestHost(t)
	th.pair(t)
	for i := 0; i < startsPerHour; i++ {
		if rep := th.Handle(th.startAct(t), ""); !rep.OK {
			t.Fatalf("start %d: %+v", i, rep)
		}
		th.do(t, CmdEnd, "")
	}
	if rep := th.Handle(th.startAct(t), ""); rep.Error != ErrManyStarts.Error() {
		t.Fatalf("one too many: %+v", rep)
	}
	th.now = th.now.Add(time.Hour)
	if rep := th.Handle(th.startAct(t), ""); !rep.OK {
		t.Fatalf("an hour later: %+v", rep)
	}
}

// A flood of refusals is one line for the first, then one count.
func TestHostCountsRefusals(t *testing.T) {
	th := newTestHost(t)
	a := th.k.act(t, CmdHello, "", "", th.now)
	th.Handle(a, "")
	for i := 0; i < 50; i++ {
		th.Handle(a, "")
	}
	if n := strings.Count(th.log(), "refused: "+ErrReplay.Error()); n != 1 {
		t.Fatalf("%d refusal lines:\n%s", n, th.log())
	}
	th.now = th.now.Add(refusalWindow)
	th.Expire()
	if !strings.Contains(th.log(), "49 more acts, refused or changing nothing, since") {
		t.Fatalf("no count:\n%s", th.log())
	}
}

func TestHostRefusesAndLogsWithoutDoing(t *testing.T) {
	th := newTestHost(t)
	unsigned := th.k.act(t, CmdSAS, "", "", t0)
	unsigned.Sig = ""
	if rep := th.Handle(unsigned, ""); rep.OK {
		t.Fatal("unsigned act taken")
	}
	th.Handle(th.k.act(t, "run\x1b[2J", "", "", t0), "")
	if len(th.exec.got) != 0 {
		t.Fatalf("refused acts reached the machine: %v", th.exec.commands())
	}
	log := th.log()
	for _, want := range []string{"sas by - session=0 desktop=- refused: " + ErrMalformed.Error(), "unknown by -"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "\x1b") {
		t.Fatal("a command off the wire was echoed into the log")
	}
}

func TestHostRefusalsDoNotRepeatTheArguments(t *testing.T) {
	th := newTestHost(t)
	rep := th.Handle(th.k.act(t, CmdKey, `{"vk":13,"evil\u202e":1}`, "", t0), "")
	if rep.OK || strings.Contains(rep.Error, "evil") || !strings.Contains(rep.Error, errBadArgs.Error()) {
		t.Fatalf("reply = %+v", rep)
	}
	if strings.Contains(th.log(), "evil") {
		t.Fatalf("log repeats the arguments:\n%s", th.log())
	}
}

func TestHostSaysWhatHelloSees(t *testing.T) {
	th := newTestHost(t)
	th.SAS = true
	rep := th.Handle(th.k.act(t, CmdHello, "", "", th.now), "")
	if !rep.OK || rep.Version != "v-test" || rep.Host != "box" || !rep.SAS || !rep.SignedIn || rep.Control != nil {
		t.Fatalf("hello = %+v", rep)
	}
	th.Labels = map[string]string{ownerFP(th.k): "Laptop"}
	th.start(t)
	rep = th.do(t, CmdHello, "")
	if c := rep.Control; c == nil || c.Device != ownerFP(th.k) || c.Label != "Laptop" || c.Agent != "" || c.Since != t0.Unix() {
		t.Fatalf("hello in a session = %+v", rep.Control)
	}
	th.SAS = false
	if rep := th.do(t, CmdHello, ""); rep.SAS {
		t.Fatal("hello says Ctrl+Alt+Del is on when it was not turned on")
	}
}

func TestHostTellsWhenTheAgentAllowRunsOut(t *testing.T) {
	th := newTestHost(t)
	th.pair(t)
	a := th.k.act(t, CmdAgentAllow, fmt.Sprintf(`{"until":%d}`, t0.Add(time.Hour).Unix()), "", th.now)
	present(t, &a, th.auth)
	if rep := th.Handle(a, ""); !rep.OK {
		t.Fatal(rep)
	}
	th.now = t0.Add(time.Hour)
	th.Expire()
	th.Expire()
	if rep := th.Handle(th.k.act(t, CmdHello, "", AgentActor("claude"), th.now), ""); rep.OK {
		t.Fatal("agent taken after the allow ran out")
	}
	if c := strings.Count(th.notices(), "the time allowed ran out"); c != 1 {
		t.Fatalf("%d run-out notices, want 1", c)
	}
}

func TestGateRefusesAnAllowOutsideTheNextDay(t *testing.T) {
	k := newKeys(t)
	g := k.gate()
	for _, until := range []time.Time{t0, t0.Add(-time.Minute), t0.Add(MaxAllow + time.Second)} {
		_, err := g.Take(k.act(t, CmdAgentAllow, fmt.Sprintf(`{"until":%d}`, until.Unix()), "", t0), t0)
		if !errors.Is(err, ErrCommand) {
			t.Errorf("until %v: got %v", until.Sub(t0), err)
		}
	}
	if _, err := g.Take(k.act(t, CmdAgentAllow, fmt.Sprintf(`{"until":%d}`, t0.Add(MaxAllow).Unix()), "", t0), t0); err != nil {
		t.Fatalf("a full day: %v", err)
	}
}

func TestGateStartsWithAgentsOff(t *testing.T) {
	k := newKeys(t)
	if !k.gate().AgentsUntil(t0).IsZero() {
		t.Fatal("a new gate allows agents")
	}
}

func TestHostAnyOwnerEndsASession(t *testing.T) {
	th := newTestHost(t)
	th.start(t)
	other, _ := Sign(th.k.stranger, th.k.helperPub, CmdEnd, "", "", th.now)
	if rep := th.Handle(other, ""); !rep.OK {
		t.Fatalf("second owner's end: %+v", rep)
	}
	if !strings.Contains(th.log(), "ended by "+Fingerprint(th.k.stranger.Public().(ed25519.PublicKey))) {
		t.Fatalf("log:\n%s", th.log())
	}
	if rep := th.do(t, CmdKey, `{"vk":13}`); rep.Error != ErrNoSession.Error() {
		t.Fatalf("the ended session's key still works: %+v", rep)
	}
}

func TestHostBoundsTheFrameRate(t *testing.T) {
	th := newTestHost(t)
	th.start(t)
	if rep := th.do(t, CmdFrame, ""); !rep.OK || rep.Frame == "" || rep.Width != 4 {
		t.Fatalf("frame = %+v", rep)
	}
	if rep := th.do(t, CmdFrame, ""); rep.OK {
		t.Fatal("a second frame in the same instant was taken")
	}
	th.now = th.now.Add(frameEvery)
	if rep := th.do(t, CmdFrame, ""); !rep.OK {
		t.Fatalf("frame after the pause: %+v", rep)
	}
}

func TestHostPassesTheMachinesError(t *testing.T) {
	th := newTestHost(t)
	th.start(t)
	th.exec.err = errors.New("Ctrl+Alt+Del was turned off at setup")
	rep := th.do(t, CmdSAS, "")
	if rep.OK || rep.Error != th.exec.err.Error() || rep.Desktop != "Winlogon" {
		t.Fatalf("reply = %+v", rep)
	}
	if !strings.Contains(th.log(), "sas by dv_") || !strings.Contains(th.log(), "refused: Ctrl+Alt+Del was turned off") {
		t.Fatalf("log:\n%s", th.log())
	}
}

// The largest frame an answer can carry, sealed to its session and to the
// channel and framed for the relay, fits in what the relays and a device
// read in one message.
func TestTheLargestFrameFitsOnTheWire(t *testing.T) {
	th := newTestHost(t)
	key, _ := crypto.NewSessionKey()
	th.box, _ = crypto.NewBox(key)
	th.start(t)
	jpg := make([]byte, maxFrameBytes)
	rand.Read(jpg)
	raw, err := th.wire(Reply{ReqID: "0123456789abcdef", OK: true, Result: Result{Desktop: "Winlogon", Session: 1, Frame: base64.StdEncoding.EncodeToString(jpg), Width: 4096, Height: 2160}}, th.sid)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > MaxWire {
		t.Fatalf("a %d-byte frame is %d bytes on the wire, over %d", maxFrameBytes, len(raw), MaxWire)
	}
}

func TestHandshakeFloodDoesNotLockOwnersOut(t *testing.T) {
	th := newTestHost(t)
	key, _ := crypto.NewSessionKey()
	th.sessionKey = key
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	for i := 0; i < 40; i++ {
		th.ownerInit(handshake(t, th.Channel(), stranger))
	}
	th.mu.Lock()
	spent := len(th.shakes)
	th.mu.Unlock()
	if spent != 0 {
		t.Fatalf("%d of the allowance spent by an unpinned device", spent)
	}
	th.ownerInit(handshake(t, th.Channel(), th.k.owner))
	th.mu.Lock()
	spent = len(th.shakes)
	th.mu.Unlock()
	if spent != 1 {
		t.Fatalf("a pinned owner's handshake spent %d", spent)
	}
}

func handshake(t *testing.T, channel string, device ed25519.PrivateKey) protocol.Message {
	t.Helper()
	exHex, _, err := crypto.NewExID()
	if err != nil {
		t.Fatal(err)
	}
	eph, err := crypto.NewEphemeralKey()
	if err != nil {
		t.Fatal(err)
	}
	viewerEph := eph.PublicKey().Bytes()
	pub := device.Public().(ed25519.PublicKey)
	return protocol.Message{
		Type:      protocol.TypeOwnerInit,
		ExID:      exHex,
		Data:      base64.StdEncoding.EncodeToString(viewerEph),
		DevicePub: base64.StdEncoding.EncodeToString(pub),
		DeviceSig: base64.StdEncoding.EncodeToString(crypto.SignOwner(device, crypto.OwnerClientTranscript(channel, viewerEph, pub))),
	}
}

func TestInstallNeedsNamedOwners(t *testing.T) {
	k := newKeys(t)
	id := ID(k.owner.Public().(ed25519.PublicKey))
	if err := (InstallOptions{Relay: "wss://r.example/ws"}).Check(); err == nil || !strings.Contains(err.Error(), "--owner") {
		t.Fatalf("no owners: %v", err)
	}
	if err := (InstallOptions{Owners: []string{"rmnl_bad"}, Relay: "wss://r.example/ws"}).Check(); err == nil {
		t.Fatal("a bad id passed")
	}
	if err := (InstallOptions{Owners: []string{id}, Relay: "https://r.example"}).Check(); err == nil {
		t.Fatal("a non-socket relay passed")
	}
	o := InstallOptions{Owners: []string{id}, Relay: "wss://r.example/ws"}
	if err := o.Check(); err != nil {
		t.Fatal(err)
	}
	if c := o.Config(); c.Origin != "https://r.example" || c.RPID != "r.example" {
		t.Fatalf("site = %q %q", c.Origin, c.RPID)
	}
	lines := o.OwnerLines()
	if len(lines) != 1 || !strings.HasPrefix(lines[0], Fingerprint(k.owner.Public().(ed25519.PublicKey))+"  rmnl_") {
		t.Fatalf("lines = %q", lines)
	}
}

func TestConfigCheck(t *testing.T) {
	k := newKeys(t)
	good := Config{Version: ConfigVersion, Owners: []string{ID(k.owner.Public().(ed25519.PublicKey))}, Relay: "wss://relay.example/ws", Origin: "https://live.example", RPID: "example"}
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(*Config){
		"version":         func(c *Config) { c.Version = 2 },
		"no owners":       func(c *Config) { c.Owners = nil },
		"bad owner":       func(c *Config) { c.Owners = []string{"rmnl_x"} },
		"http relay":      func(c *Config) { c.Relay = "https://relay.example/ws" },
		"no host":         func(c *Config) { c.Relay = "ws:///ws" },
		"http page":       func(c *Config) { c.Origin = "http://live.example" },
		"page with path":  func(c *Config) { c.Origin = "https://live.example/x" },
		"rp id elsewhere": func(c *Config) { c.RPID = "evil.example" },
		"rp id partial":   func(c *Config) { c.RPID = "ve.example" },
		"no rp id":        func(c *Config) { c.RPID = "" },
	} {
		c := good
		spoil(&c)
		if c.Check() == nil {
			t.Errorf("%s: passed", name)
		}
	}
	local := good
	local.Origin, local.RPID = "http://localhost:8080", "localhost"
	if err := local.Check(); err != nil {
		t.Fatalf("a page on this computer: %v", err)
	}
	if got := RelayChannelURL("ws://h/ws/", "ABC"); got != "ws://h/ws/ABC/agent" {
		t.Fatalf("channel url = %q", got)
	}
}

func TestNoticesReachEveryOwnerLater(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notices.json")
	b := OpenNotices(path, []string{"dv_b", "dv_c"})
	id := b.ID()
	b.Add("Full control of box started by dv_a", t0)
	b.Add("Full control of box ended by dv_a", t0)
	got := b.Untold("dv_b")
	if len(got) != 2 || got[0].Seq != 1 || got[1].Seq != 2 {
		t.Fatalf("first visit: %+v", got)
	}
	// Not written to it yet: still untold.
	if len(b.Untold("dv_b")) != 2 {
		t.Fatal("counted as told before it was sent")
	}
	b.Told("dv_b", 2)
	if got := b.Untold("dv_b"); len(got) != 0 {
		t.Fatalf("second visit repeats: %+v", got)
	}
	b.Add("The helper stopped", t0)
	again := OpenNotices(path, []string{"dv_b", "dv_c"}) // a restart
	if again.ID() != id || again.Restarted {
		t.Fatalf("book id %s after a restart, was %s", again.ID(), id)
	}
	if got := again.Untold("dv_b"); len(got) != 1 || got[0].Text != "The helper stopped" {
		t.Fatalf("after a restart: %+v", got)
	}
}

// A notice a pinned device has not been told is never dropped to make
// room, however many come after it.
func TestNoticesUntoldAreKept(t *testing.T) {
	b := OpenNotices("", []string{"dv_a", "dv_b"})
	for i := 0; i < keepTold+100; i++ {
		n := b.Add(fmt.Sprintf("n%d", i), t0)
		b.Told("dv_a", n.Seq)
	}
	if got := b.Untold("dv_b"); len(got) != keepTold+100 {
		t.Fatalf("dv_b would get %d of %d", len(got), keepTold+100)
	}
	b.Told("dv_b", int64(keepTold+100))
	b.Add("one more", t0)
	b.mu.Lock()
	kept := len(b.data.List)
	b.mu.Unlock()
	if kept > keepTold+1 {
		t.Fatalf("kept %d once everyone was told", kept)
	}
}

// A book that cannot be read starts again under a new id, never as the old
// book from 1, so a device keeping the old one's numbers drops nothing new.
func TestNoticeBookUnreadableStartsANewBook(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notices.json")
	b := OpenNotices(path, nil)
	b.Add("x", t0)
	old := b.ID()
	if err := os.WriteFile(path, []byte(`{"book":`), 0o600); err != nil {
		t.Fatal(err)
	}
	again := OpenNotices(path, nil)
	if !again.Restarted || again.ID() == old || again.ID() == "" {
		t.Fatalf("restarted %v id %s (old %s)", again.Restarted, again.ID(), old)
	}
}

func TestLogTurnsOver(t *testing.T) {
	path := filepath.Join(t.TempDir(), "helper.log")
	for i := 0; i < 50; i++ {
		if err := appendLog(path, strings.Repeat("x", 99), 1000); err != nil {
			t.Fatal(err)
		}
	}
	cur, _ := os.Stat(path)
	old, err := os.Stat(path + ".1")
	if err != nil || cur.Size() > 1000 || old.Size() > 1100 {
		t.Fatalf("sizes: %v %v %v", cur.Size(), old, err)
	}
}
