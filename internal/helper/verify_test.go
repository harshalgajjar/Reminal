// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type keys struct {
	helperPub ed25519.PublicKey
	owner     ed25519.PrivateKey
	stranger  ed25519.PrivateKey
}

func newKeys(t *testing.T) keys {
	t.Helper()
	hp, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, owner, _ := ed25519.GenerateKey(rand.Reader)
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	return keys{helperPub: hp, owner: owner, stranger: stranger}
}

var t0 = time.Unix(1_800_000_000, 0)

// gate is a gate started the second before t0, so acts made at t0 are after
// its start.
func (k keys) gate() *Gate {
	return NewGate(k.helperPub, []ed25519.PublicKey{k.owner.Public().(ed25519.PublicKey)}, t0.Add(-time.Second))
}

func (k keys) act(t *testing.T, cmd, args, actor string, at time.Time) Act {
	t.Helper()
	a, err := Sign(k.owner, k.helperPub, cmd, args, actor, at)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func wantErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func TestGateTakesAGoodAct(t *testing.T) {
	k := newKeys(t)
	got, err := k.gate().Take(k.act(t, CmdKey, `{"vk":13}`, "", t0.Add(time.Second)), t0.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if got.Command != CmdKey || got.VK != 13 || got.Up || got.Actor != "" {
		t.Fatalf("taken = %+v", got)
	}
	if got.Device != Fingerprint(k.owner.Public().(ed25519.PublicKey)) {
		t.Fatalf("device = %q", got.Device)
	}
}

func TestGateRefusesAnotherKey(t *testing.T) {
	k := newKeys(t)
	a, _ := Sign(k.stranger, k.helperPub, CmdHello, "", "", t0)
	_, err := k.gate().Take(a, t0)
	wantErr(t, err, ErrNotOwner)
}

func TestGateRefusesAForgedSignature(t *testing.T) {
	k := newKeys(t)
	a := k.act(t, CmdKey, `{"vk":13}`, "", t0)
	a.Args = `{"vk":14}` // changed after signing
	_, err := k.gate().Take(a, t0)
	wantErr(t, err, ErrSignature)

	// The owner's key named, a stranger's signature: still refused.
	b, _ := Sign(k.stranger, k.helperPub, CmdHello, "", "", t0)
	b.DevicePub = base64.StdEncoding.EncodeToString(k.owner.Public().(ed25519.PublicKey))
	_, err = k.gate().Take(b, t0)
	wantErr(t, err, ErrSignature)
}

func TestGateRefusesAReplay(t *testing.T) {
	k := newKeys(t)
	g := k.gate()
	a := k.act(t, CmdHello, "", "", t0)
	if _, err := g.Take(a, t0); err != nil {
		t.Fatal(err)
	}
	_, err := g.Take(a, t0.Add(time.Second))
	wantErr(t, err, ErrReplay)
}

func TestGateRefusesStaleAndFutureActs(t *testing.T) {
	k := newKeys(t)
	g := k.gate()
	_, err := g.Take(k.act(t, CmdHello, "", "", t0), t0.Add(ActWindow+time.Second))
	wantErr(t, err, ErrStale)
	_, err = g.Take(k.act(t, CmdHello, "", "", t0.Add(ActAhead+2*time.Second)), t0)
	wantErr(t, err, ErrFuture)
	// At the edges: taken.
	if _, err := g.Take(k.act(t, CmdHello, "", "", t0), t0.Add(ActWindow)); err != nil {
		t.Fatalf("an act exactly %v old: %v", ActWindow, err)
	}
}

func TestGateRefusesActsFromBeforeItStarted(t *testing.T) {
	k := newKeys(t)
	g := NewGate(k.helperPub, []ed25519.PublicKey{k.owner.Public().(ed25519.PublicKey)}, t0)
	_, err := g.Take(k.act(t, CmdHello, "", "", t0.Add(-time.Second)), t0)
	wantErr(t, err, ErrBeforeStart)
	// Made in the second the helper started: the process before may have
	// taken it in that same second.
	_, err = g.Take(k.act(t, CmdHello, "", "", t0), t0)
	wantErr(t, err, ErrBeforeStart)
	if _, err := g.Take(k.act(t, CmdHello, "", "", t0.Add(time.Second)), t0.Add(time.Second)); err != nil {
		t.Fatalf("the second after start: %v", err)
	}
}

// A clock that jumps forward and back does not reopen a replay: a nonce
// is kept for as long as real time says, not the wall clock.
func TestGateKeepsNoncesAcrossAClockJump(t *testing.T) {
	k := newKeys(t)
	g := k.gate()
	g.mono = func() time.Duration { return 0 } // no real time passes
	a := k.act(t, CmdHello, "", "", t0)
	if _, err := g.Take(a, t0); err != nil {
		t.Fatal(err)
	}
	later := t0.Add(time.Hour) // the clock jumps forward; an act there prunes the set
	if _, err := g.Take(k.act(t, CmdHello, "", "", later), later); err != nil {
		t.Fatal(err)
	}
	_, err := g.Take(a, t0.Add(time.Second)) // and back
	wantErr(t, err, ErrReplay)
}

// A clock stepped back does not reopen a replay either: past the window in
// real time, a nonce is still kept while its act is inside the window by
// the (now earlier) wall clock.
func TestGateKeepsNoncesAcrossAClockStepBack(t *testing.T) {
	k := newKeys(t)
	g := k.gate()
	var elapsed time.Duration
	g.mono = func() time.Duration { return elapsed }
	a := k.act(t, CmdHello, "", "", t0)
	if _, err := g.Take(a, t0); err != nil {
		t.Fatal(err)
	}
	elapsed = ActWindow + ActAhead + time.Second // 36 s of real time...
	back := t0.Add(16 * time.Second)             // ...but the clock was set back 20 s
	if _, err := g.Take(k.act(t, CmdHello, "", "", back), back); err != nil {
		t.Fatal(err) // an act that prunes the set
	}
	_, err := g.Take(a, back)
	wantErr(t, err, ErrReplay)
}

func TestAgentNamesArePrintableASCII(t *testing.T) {
	for _, bad := range []string{"agent:a b", "agent:é", "agent:аdmin", "agent:a‮", "agent:tab\there", "agent:" + strings.Repeat("x", 65)} {
		if validActor(bad) {
			t.Errorf("%q taken", bad)
		}
	}
	for _, good := range []string{"", "agent:claude", "agent:Code Review (2)"} {
		if !validActor(good) {
			t.Errorf("%q refused", good)
		}
	}
}

func TestGateRefusesAnotherHelpersAct(t *testing.T) {
	k := newKeys(t)
	other := newKeys(t)
	a, _ := Sign(k.owner, other.helperPub, CmdHello, "", "", t0)
	_, err := k.gate().Take(a, t0)
	wantErr(t, err, ErrWrongHelper)

	// Relabelled as ours, the signature (over the other helper) fails.
	a.Helper = ID(k.helperPub)
	_, err = k.gate().Take(a, t0)
	wantErr(t, err, ErrSignature)
}

func TestGateRefusesUnknownCommandsAndBadArgs(t *testing.T) {
	k := newKeys(t)
	g := k.gate()
	for _, c := range []struct{ cmd, args string }{
		{"run", `{"path":"cmd.exe"}`},
		{"", ""},
		{CmdKey, `{"vk":13,"scan":1}`},
		{CmdKey, `{"vk":0}`},
		{CmdText, `{"text":"a\u0007"}`},
		{CmdPointer, `{"x":1,"y":1,"act":"drag"}`},
		{CmdHello, `{"x":1}`},
		{CmdHello, `{} {}`},
	} {
		_, err := g.Take(k.act(t, c.cmd, c.args, "", t0), t0)
		if !errors.Is(err, ErrCommand) {
			t.Errorf("%s %s: got %v, want %v", c.cmd, c.args, err, ErrCommand)
		}
	}
}

func TestGateRefusesMalformedActs(t *testing.T) {
	k := newKeys(t)
	g := k.gate()
	cases := map[string]func(*Act){
		"device key":     func(a *Act) { a.DevicePub = "!" },
		"signature":      func(a *Act) { a.Sig = "AAAA" },
		"short nonce":    func(a *Act) { a.Nonce = base64.StdEncoding.EncodeToString(make([]byte, 8)) },
		"nonce spelling": func(a *Act) { a.Nonce = a.Nonce[:20] + "\n" + a.Nonce[20:] },
		"actor":          func(a *Act) { a.Actor = "someone" },
		"actor control":  func(a *Act) { a.Actor = "agent:a\x1b[2J" },
		"actor format":   func(a *Act) { a.Actor = "agent:owner‮" },
	}
	for name, spoil := range cases {
		a := k.act(t, CmdHello, "", "", t0)
		spoil(&a)
		if _, err := g.Take(a, t0); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: got %v, want %v", name, err, ErrMalformed)
		}
	}
}

func TestGateAgentsOnlyWhileAllowed(t *testing.T) {
	k := newKeys(t)
	g := k.gate()
	agent := AgentActor("claude")
	_, err := g.Take(k.act(t, CmdHello, "", agent, t0), t0)
	wantErr(t, err, ErrAgentsOff)

	g.AllowAgents(t0.Add(time.Minute), ID(k.owner.Public().(ed25519.PublicKey)))
	got, err := g.Take(k.act(t, CmdHello, "", agent, t0), t0)
	if err != nil || got.Actor != agent {
		t.Fatalf("allowed agent: %+v %v", got, err)
	}
	// Never the owner's own commands, allowed or not.
	_, err = g.Take(k.act(t, CmdAgentAllow, fmt.Sprintf(`{"until":%d}`, t0.Add(time.Hour).Unix()), agent, t0), t0)
	wantErr(t, err, ErrOwnerOnly)
	_, err = g.Take(k.act(t, CmdAgentEnd, "", agent, t0), t0)
	wantErr(t, err, ErrOwnerOnly)

	// Past the allow: off again.
	late := t0.Add(time.Minute)
	g2 := NewGate(k.helperPub, []ed25519.PublicKey{k.owner.Public().(ed25519.PublicKey)}, late.Add(-time.Second))
	g2.AllowAgents(late, ID(k.owner.Public().(ed25519.PublicKey)))
	_, err = g2.Take(k.act(t, CmdHello, "", agent, late), late)
	wantErr(t, err, ErrAgentsOff)
	if !g2.AgentsUntil(late).IsZero() {
		t.Fatal("an allow that has run out still reads as on")
	}

	g.EndAgents()
	_, err = g.Take(k.act(t, CmdHello, "", agent, t0), t0)
	wantErr(t, err, ErrAgentsOff)
}

func TestGateForgeryDoesNotSpendANonce(t *testing.T) {
	k := newKeys(t)
	g := k.gate()
	a := k.act(t, CmdHello, "", "", t0)
	forged := a
	forged.Sig = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	_, err := g.Take(forged, t0)
	wantErr(t, err, ErrSignature)
	if _, err := g.Take(a, t0); err != nil {
		t.Fatalf("the real act after a forgery of its nonce: %v", err)
	}
}

func TestGateIsBusyWhenTheNonceSetIsFull(t *testing.T) {
	k := newKeys(t)
	g := k.gate()
	var elapsed time.Duration
	g.mono = func() time.Duration { return elapsed }
	for i := 0; i < maxNonces; i++ {
		g.seen[strings.Repeat("x", 4)+string(rune('a'+i%26))+base64.StdEncoding.EncodeToString([]byte{byte(i), byte(i >> 8)})] = seenNonce{at: 0, made: t0}
	}
	_, err := g.Take(k.act(t, CmdHello, "", "", t0), t0)
	wantErr(t, err, ErrBusy)
	// Once they age out of the window (in real time) there is room again.
	elapsed = ActWindow + ActAhead + time.Second
	if _, err := g.Take(k.act(t, CmdHello, "", "", t0.Add(ActWindow)), t0.Add(ActWindow+time.Second)); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

func TestParseRequestTakesEachCommand(t *testing.T) {
	for _, c := range []struct {
		cmd, args string
		check     func(Request) bool
	}{
		{CmdHello, "", func(r Request) bool { return true }},
		{CmdFrame, `{"max_width":1280}`, func(r Request) bool { return r.MaxWidth == 1280 }},
		{CmdPointer, `{"x":10,"y":20,"act":"down"}`, func(r Request) bool { return r.X == 10 && r.Y == 20 && r.Button == "left" }},
		{CmdPointer, `{"x":0,"y":0,"act":"wheel","delta":-120}`, func(r Request) bool { return r.Delta == -120 }},
		{CmdKey, `{"vk":46,"up":true}`, func(r Request) bool { return r.VK == 46 && r.Up }},
		{CmdText, `{"text":"pass word\n"}`, func(r Request) bool { return r.Text == "pass word\n" }},
		{CmdSAS, "{}", func(r Request) bool { return true }},
		{CmdEnd, "", func(r Request) bool { return true }},
		{CmdAgentAllow, `{"until":1800003600}`, func(r Request) bool { return r.Until == 1800003600 }},
		{CmdKey, `{"chord":[91]}`, func(r Request) bool { return len(r.Chord) == 1 && r.Chord[0] == 0x5B }},       // Windows key
		{CmdKey, `{"chord":[18,9]}`, func(r Request) bool { return len(r.Chord) == 2 && r.Chord[1] == 0x09 }},     // Alt+Tab
		{CmdKey, `{"chord":[27]}`, func(r Request) bool { return len(r.Chord) == 1 && r.Chord[0] == 0x1B }},       // Esc
		{CmdKey, `{"chord":[17,16,27]}`, func(r Request) bool { return len(r.Chord) == 3 && r.Chord[0] == 0x11 }}, // Ctrl+Shift+Esc
		{CmdAgentEnd, "", func(r Request) bool { return true }},
		{CmdStart, `{"session_key":"` + base64.StdEncoding.EncodeToString(make([]byte, 32)) + `"}`, func(r Request) bool { return len(r.SessionKey) == 32 }},
		{CmdPair, `{"code":"ABCD-EFGH","passkey":{"cred_id":"x","public_key":"y","alg":-7,"auth_data":"z","client_data":"w"}}`, func(r Request) bool { return r.Code == "ABCD-EFGH" && r.Passkey.Alg == -7 }},
		{CmdPasskeyAdd, `{"passkey":{"cred_id":"x","public_key":"y","alg":-7,"auth_data":"z","client_data":"w"}}`, func(r Request) bool { return r.Passkey != nil }},
	} {
		r, err := ParseRequest(c.cmd, c.args)
		if err != nil || r.Command != c.cmd || !c.check(r) {
			t.Errorf("%s %s: %+v %v", c.cmd, c.args, r, err)
		}
	}
}

func TestParseRequestRefusesOutOfRange(t *testing.T) {
	for _, c := range []struct{ cmd, args string }{
		{CmdFrame, `{"max_width":-1}`},
		{CmdFrame, `{"max_width":5000}`},
		{CmdPointer, `{"x":-1,"y":0,"act":"move"}`},
		{CmdPointer, `{"x":0,"y":40000,"act":"move"}`},
		{CmdPointer, `{"x":0,"y":0,"act":"down","button":"side"}`},
		{CmdPointer, `{"x":0,"y":0,"act":"wheel"}`},
		{CmdPointer, `{"x":0,"y":0,"act":"wheel","delta":9999}`},
		{CmdKey, `{"vk":255}`},
		{CmdText, `{"text":""}`},
		{CmdText, `{"text":"` + strings.Repeat("a", MaxTextRunes+1) + `"}`},
		{CmdText, `{"text":"\u0000"}`},
		{CmdAgentAllow, `{"until":0}`},
		{CmdAgentAllow, `{"minutes":5}`},
		{CmdKey, `{"chord":[]}`},
		{CmdKey, `{"chord":[18,18]}`},
		{CmdKey, `{"chord":[1,2,3,4,5]}`},
		{CmdKey, `{"chord":[300]}`},
		{CmdKey, `{"chord":[18],"vk":9}`},
		{CmdKey, `{"chord":[18],"up":true}`},
		{CmdHello, `[]`},
		{CmdHello, `5`},
		{CmdStart, `{}`},
		{CmdStart, `{"session_key":"AAAA"}`},
		{CmdPair, `{"passkey":{"cred_id":"x"}}`},
		{CmdPair, `{"code":"ABCD"}`},
		{CmdPair, `{"code":"ABCD","passkey":{"cred_id":"x","extra":1}}`},
		{CmdPasskeyAdd, `{"code":"ABCD","passkey":{"cred_id":"x"}}`},
	} {
		if _, err := ParseRequest(c.cmd, c.args); err == nil {
			t.Errorf("%s %s: taken", c.cmd, c.args)
		}
	}
}

func TestIDRoundTrips(t *testing.T) {
	k := newKeys(t)
	got, err := ParseID(ID(k.helperPub))
	if err != nil || !got.Equal(k.helperPub) {
		t.Fatalf("round trip: %v", err)
	}
	for _, bad := range []string{"", "rmnl_", "rmnl_abc", "rmnl_" + strings.Repeat("A", 60)} {
		if _, err := ParseID(bad); err == nil {
			t.Errorf("ParseID(%q) taken", bad)
		}
	}
}
