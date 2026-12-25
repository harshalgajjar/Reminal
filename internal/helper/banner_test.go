// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBanner records what the host asked of the screen.
type fakeBanner struct {
	mu    sync.Mutex
	calls []string // "show <text>" or "hide"
	up    string
}

func (f *fakeBanner) Show(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "show "+text)
	f.up = text
}

func (f *fakeBanner) Hide() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "hide")
	f.up = ""
}

func (f *fakeBanner) state() (string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.up, len(f.calls)
}

// bannerHost is a test host with a banner and a record of what it sent.
func bannerHost(t *testing.T) (*testHost, *fakeBanner, *[]Reply) {
	t.Helper()
	th := newTestHost(t)
	b := &fakeBanner{}
	th.Banner = b
	var mu sync.Mutex
	var sent []Reply
	th.sent = func(r Reply) {
		mu.Lock()
		sent = append(sent, r)
		mu.Unlock()
	}
	return th, b, &sent
}

func TestBannerShowsWhoIsInControlAndGoesAtTheEnd(t *testing.T) {
	th, b, _ := bannerHost(t)
	th.Labels = map[string]string{ownerFP(th.k): "Work laptop"}
	th.Handle(th.k.act(t, CmdHello, "", "", th.now), "")
	if up, _ := b.state(); up != "" {
		t.Fatal("hello put the banner up: it starts nothing")
	}
	th.start(t)
	want := "This computer is being controlled from Work laptop through reminal"
	if up, _ := b.state(); up != want {
		t.Fatalf("banner = %q, want %q", up, want)
	}
	th.do(t, CmdKey, `{"vk":13}`)
	if _, n := b.state(); n != 1 {
		t.Fatalf("%d banner calls for one unchanged session", n)
	}
	th.do(t, CmdEnd, "")
	if up, _ := b.state(); up != "" {
		t.Fatalf("banner still up after end: %q", up)
	}
}

func TestBannerNamesTheDeviceByFingerprintWithoutALabel(t *testing.T) {
	th, b, _ := bannerHost(t)
	th.start(t)
	if up, _ := b.state(); up != "This computer is being controlled from "+ownerFP(th.k)+" through reminal" {
		t.Fatalf("banner = %q", up)
	}
}

func TestBannerForAnAgent(t *testing.T) {
	th, b, _ := bannerHost(t)
	th.Labels = map[string]string{ownerFP(th.k): "Phone"}
	th.pair(t)
	a := th.k.act(t, CmdAgentAllow, fmt.Sprintf(`{"until":%d}`, t0.Add(time.Hour).Unix()), "", th.now)
	present(t, &a, th.auth)
	if rep := th.Handle(a, ""); !rep.OK {
		t.Fatal(rep)
	}
	th.Handle(th.k.act(t, CmdKey, `{"vk":13}`, AgentActor("claude"), th.now), "")
	want := "This computer is being controlled by claude, an agent allowed by Phone, through reminal"
	if up, _ := b.state(); up != want {
		t.Fatalf("banner = %q, want %q", up, want)
	}
}

// No command the remote side can sign takes the banner down but end, which
// ends the session with it.
func TestNoCommandHidesTheBanner(t *testing.T) {
	th, b, _ := bannerHost(t)
	th.start(t)
	for _, c := range [][2]string{
		{CmdFrame, ""}, {CmdPointer, `{"x":1,"y":1,"act":"move"}`}, {CmdKey, `{"vk":13}`},
		{CmdText, `{"text":"a"}`}, {CmdSAS, ""}, {CmdAgentEnd, ""}, {CmdHello, ""},
	} {
		th.now = th.now.Add(frameEvery)
		th.do(t, c[0], c[1])
		if up, _ := b.state(); up == "" {
			t.Fatalf("%s took the banner down", c[0])
		}
	}
}

func TestBannerGoesWhenTheSessionIdles(t *testing.T) {
	th, b, _ := bannerHost(t)
	th.start(t)
	th.now = t0.Add(IdleEnd)
	th.Expire()
	if up, _ := b.state(); up == "" {
		t.Fatal("banner down before the session idled out")
	}
	th.now = t0.Add(IdleEnd + time.Second)
	th.Expire()
	if up, _ := b.state(); up != "" {
		t.Fatal("banner still up after the session idled out")
	}
}

// The banner's Stop ends the session from the computer: every owner is
// told, with the stopped event, and the session's key is gone.
func TestBannerStopEndsTheSessionAndTellsEveryOwner(t *testing.T) {
	th, b, sent := bannerHost(t)
	th.start(t)
	for i := 0; i < 3; i++ { // three minutes, busy all along
		th.now = th.now.Add(time.Minute)
		th.do(t, CmdKey, `{"vk":13}`)
	}
	th.StopLocal()
	if up, _ := b.state(); up != "" {
		t.Fatal("banner still up after Stop")
	}
	var stopped *Event
	for _, r := range *sent {
		if r.Event != nil && r.Event.Kind == EvStopped {
			stopped = r.Event
		}
	}
	if stopped == nil || stopped.Minutes != 3 || stopped.Device != ownerFP(th.k) || stopped.Computer != "box" {
		t.Fatalf("stopped event = %+v", stopped)
	}
	if !strings.Contains(th.notices(), "Full control of box was stopped on the computer itself after 3 min") {
		t.Fatalf("notices:\n%s", th.notices())
	}
	if rep := th.do(t, CmdKey, `{"vk":13}`); rep.Error != ErrNoSession.Error() {
		t.Fatalf("the session's key still works after Stop: %+v", rep)
	}
}

func TestDisplayNameCleansWhatTheBannerDraws(t *testing.T) {
	rlo := string(rune(0x202E)) // right-to-left override
	ls := string(rune(0x2028))  // line separator
	for _, c := range []struct{ in, want string }{
		{"Work" + rlo + " laptop", "Work laptop"},
		{"  two   spaces  ", "two spaces"},
		{"tab\there", "tab here"},
		{strings.Repeat("x", 60), strings.Repeat("x", maxNameRunes)},
		{"bad\xffutf8", "badutf8"},
		{"line\nbreak" + ls + "after", "line break after"},
	} {
		if got := DisplayName(c.in); got != c.want {
			t.Errorf("DisplayName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
