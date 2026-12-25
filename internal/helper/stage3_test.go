// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"reminal/internal/crypto"
)

// devKey is how the owner device is keyed for passkeys and sessions.
func (th *testHost) devKey() string { return ownerKeyID(th.k) }

func (th *testHost) allowAgents(t *testing.T) {
	t.Helper()
	if len(th.Passkeys.ForDevice(th.devKey())) == 0 {
		th.pair(t)
	}
	a := th.k.act(t, CmdAgentAllow, fmt.Sprintf(`{"until":%d}`, th.now.Add(time.Hour).Unix()), "", th.now)
	present(t, &a, th.auth)
	if rep := th.Handle(a, ""); !rep.OK {
		t.Fatalf("allow: %+v", rep)
	}
}

func countEvents(sent []Reply, kind string) int {
	n := 0
	for _, r := range sent {
		if r.Event != nil && r.Event.Kind == kind {
			n++
		}
	}
	return n
}

// The person at the computer stops agents too: after the banner's Stop an
// allowed agent's next act is refused and the banner does not come back.
func TestStopLocalEndsAgents(t *testing.T) {
	th, b, sent := bannerHost(t)
	th.allowAgents(t)
	agent := AgentActor("claude")
	if rep := th.Handle(th.k.act(t, CmdKey, `{"vk":13}`, agent, th.now), ""); !rep.OK {
		t.Fatalf("agent key: %+v", rep)
	}
	th.StopLocal()
	if rep := th.Handle(th.k.act(t, CmdKey, `{"vk":13}`, agent, th.now), ""); rep.Error != ErrAgentsOff.Error() {
		t.Fatalf("an agent act after Stop: %+v", rep)
	}
	if up, _ := b.state(); up != "" {
		t.Fatalf("the banner came back: %q", up)
	}
	if countEvents(*sent, EvAgentsOff) != 1 {
		t.Fatal("no agents_off notice for the agents Stop ended")
	}
}

// Stop against an agent act already past the gate (held there by the test
// hook, before it starts control): the act finishes, then Stop; nothing
// after it starts control again, and the banner stays down.
func TestStopLocalAgainstAnActInFlight(t *testing.T) {
	th, b, sent := bannerHost(t)
	th.allowAgents(t)
	inside, release := make(chan struct{}), make(chan struct{})
	first := true
	th.afterGate = func() {
		if first {
			first = false
			inside <- struct{}{}
			<-release
		}
	}
	stop, exited := make(chan struct{}), make(chan struct{})
	th.acts = make(chan queued, actQueue)
	go func() { th.doActs(stop); close(exited) }()
	agent := AgentActor("claude")
	th.acts <- queued{env: Envelope{Act: th.k.act(t, CmdKey, `{"vk":13}`, agent, th.now)}}
	<-inside // past the gate, not yet in control
	stopped := make(chan struct{})
	go func() { th.StopLocal(); close(stopped) }()
	time.Sleep(50 * time.Millisecond) // Stop comes now
	th.acts <- queued{env: Envelope{Act: th.k.act(t, CmdKey, `{"vk":13}`, agent, th.now)}}
	close(release)
	<-stopped
	deadline := time.Now().Add(2 * time.Second)
	for len(th.acts) > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // the second act is done
	close(stop)
	<-exited // nothing more is sent: what was is read below
	if up, _ := b.state(); up != "" {
		t.Fatalf("the banner is back: %q", up)
	}
	var kinds []string
	for _, r := range *sent {
		if r.Event != nil {
			kinds = append(kinds, r.Event.Kind)
		}
	}
	got := strings.Join(kinds, ",")
	if i := strings.LastIndex(got, EvStopped); i < 0 || strings.Contains(got[i:], EvStarted) {
		t.Fatalf("events %s: a start after the Stop", got)
	}
}

// agent_end ends the session an agent is in, not only its next acts.
func TestAgentEndEndsTheAgentsSession(t *testing.T) {
	th, b, _ := bannerHost(t)
	th.allowAgents(t)
	th.Handle(th.k.act(t, CmdKey, `{"vk":13}`, AgentActor("claude"), th.now), "")
	th.Handle(th.k.act(t, CmdAgentEnd, "", "", th.now), "")
	if rep := th.Handle(th.k.act(t, CmdHello, "", "", th.now), ""); rep.Control != nil {
		t.Fatalf("still in control after agent_end: %+v", rep.Control)
	}
	if up, _ := b.state(); up != "" {
		t.Fatalf("banner still up: %q", up)
	}
}

// agent_end with agents already off, and hello, say nothing to owners and
// do not write a log line each.
func TestNoNoticeOrLogLineForNothing(t *testing.T) {
	th, _, sent := bannerHost(t)
	for i := 0; i < 20; i++ {
		th.Handle(th.k.act(t, CmdAgentEnd, "", "", th.now), "")
		th.Handle(th.k.act(t, CmdHello, "", "", th.now), "")
	}
	if n := countEvents(*sent, EvAgentsOff); n != 0 {
		t.Fatalf("%d agents_off notices with agents never on", n)
	}
	if n := strings.Count(th.log(), "hello by") + strings.Count(th.log(), "agent_end by"); n > 2 {
		t.Fatalf("%d log lines for 40 acts that changed nothing:\n%s", n, th.log())
	}
}

// An act sent in a session that has ended is answered, not left to time out.
func TestActInAnEndedSessionIsAnswered(t *testing.T) {
	th, _, sent := bannerHost(t)
	key, _ := crypto.NewSessionKey()
	th.box, _ = crypto.NewBox(key)
	th.start(t)
	sid := th.sid
	th.do(t, CmdEnd, "")
	env, _ := json.Marshal(Envelope{Session: sid, Sealed: "anything"})
	data, _ := th.box.Encrypt(env)
	th.queue(data)
	var got *Reply
	for i := range *sent {
		if (*sent)[i].Ended == sid {
			got = &(*sent)[i]
		}
	}
	if got == nil || got.Error != ErrSessionEnded.Error() {
		t.Fatalf("no session-ended answer: %+v", got)
	}
}

func TestExpandSystemDriveOnly(t *testing.T) {
	for in, want := range map[string]string{
		`%SystemDrive%\ProgramData`: `C:\ProgramData`,
		`%systemdrive%\ProgramData`: `C:\ProgramData`,
		`C:\Program Files`:          `C:\Program Files`,
	} {
		if got, err := expandSystemDrive(in, "C:"); err != nil || got != want {
			t.Errorf("%s: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{`%USERPROFILE%\x`, `%SystemDrive%\%TEMP%`, `relative\path`, `\\server\share`} {
		if got, err := expandSystemDrive(bad, "C:"); err == nil {
			t.Errorf("%s taken as %q", bad, got)
		}
	}
}

// Untold notices of the kinds owners must see are kept past the cap; a
// revoked device is no longer waited for.
func TestNoticeBookKeepsWhatMustBeTold(t *testing.T) {
	b := OpenNotices("", []string{"id_a", "id_b"})
	b.AddEvent(Event{Kind: EvRegistered, Computer: "box", Unix: t0.Unix()})
	for i := 0; i < keepMax+100; i++ {
		b.AddEvent(Event{Kind: EvAgentsOff, Computer: "box", Unix: t0.Unix()})
	}
	found := false
	for _, n := range b.Untold("id_a") {
		if n.Event != nil && n.Event.Kind == EvRegistered {
			found = true
		}
	}
	if !found {
		t.Fatal("an untold registration was dropped past the cap")
	}
	untold := b.Untold("id_a")
	b.Told("id_a", untold[len(untold)-1].Seq)
	b.Forget("id_b")
	b.Add("one more", t0)
	b.mu.Lock()
	kept := len(b.data.List)
	b.mu.Unlock()
	if kept > keepTold+1 {
		t.Fatalf("kept %d after the only device left was told", kept)
	}
}

// The book has a bound even for notices kept until told: past it, the
// oldest fold into one summary that says how many and of what, so a
// device that never comes back cannot grow the book for ever, and nothing
// is lost without a word.
func TestNoticeBookFoldsPastTheCap(t *testing.T) {
	b := OpenNotices("", []string{"id_a"})
	for i := 0; i < keepMax+50; i++ {
		b.AddEvent(Event{Kind: EvStarted, Computer: "box", Device: "dv_x", Unix: t0.Unix()})
	}
	got := b.Untold("id_a")
	if len(got) > keepMax {
		t.Fatalf("%d notices kept, cap %d", len(got), keepMax)
	}
	if got[0].Event == nil || got[0].Event.Kind != EvFolded || got[0].Event.Folded < 51 || !strings.Contains(got[0].Text, "earlier notices") {
		t.Fatalf("first kept = %+v", got[0])
	}
	last := got[len(got)-1]
	if last.Seq != int64(keepMax+50) {
		t.Fatalf("the newest notice is %d", last.Seq)
	}
}

// hello lists the pinned devices for an owner's page (its Remove), never
// for an agent.
func TestHelloListsDevicesForOwners(t *testing.T) {
	th, _, _ := bannerHost(t)
	th.Labels = map[string]string{ownerFP(th.k): "Laptop"}
	rep := th.Handle(th.k.act(t, CmdHello, "", "", th.now), "")
	if len(rep.Devices) != 2 {
		t.Fatalf("devices = %+v", rep.Devices)
	}
	found := false
	for _, d := range rep.Devices {
		if d.ID == ownerKeyID(th.k) {
			found = d.Device == ownerFP(th.k) && d.Label == "Laptop"
		}
	}
	if !found {
		t.Fatalf("the owner's entry is wrong: %+v", rep.Devices)
	}
	th.allowAgents(t)
	if rep := th.Handle(th.k.act(t, CmdHello, "", AgentActor("claude"), th.now), ""); !rep.OK || rep.Devices != nil {
		t.Fatalf("an agent's hello lists devices: %+v", rep)
	}
}

// A start while someone else is in control is told to every owner.
func TestTakeoverStartIsTold(t *testing.T) {
	th, _, sent := bannerHost(t)
	th.allowAgents(t)
	th.Handle(th.k.act(t, CmdKey, `{"vk":13}`, AgentActor("claude"), th.now), "")
	before := countEvents(*sent, EvStarted)
	th.start(t)
	if countEvents(*sent, EvStarted) != before+1 {
		t.Fatal("a start over a live session was not told")
	}
}
