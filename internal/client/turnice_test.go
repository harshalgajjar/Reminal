// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	turnsrv "github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
)

func pushJSON(t *testing.T, urls []string, user, pass string, expires time.Time) string {
	t.Helper()
	b, err := json.Marshal(turnICEPush{ICE: []iceServerJSON{{URLs: urls, Username: user, Credential: pass}}, Expires: expires.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func forgetTurnICE(t *testing.T) {
	t.Cleanup(func() { turnICE.Lock(); turnICE.push = turnICEPush{}; turnICE.Unlock() })
}

// A session handed TURN servers makes a direct channel with a viewer when
// neither side's network gives another way (both peers relay-only, as
// through a container's NAT): through TURN. Without them its offer named
// STUN alone, and no channel formed: every key and screen went over the
// relay.
func TestASessionHandedTURNGetsADirectChannelThroughIt(t *testing.T) {
	forgetTurnICE(t)
	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := turnsrv.NewServer(turnsrv.ServerConfig{
		Realm: "reminal.test",
		AuthHandler: func(ra *turnsrv.RequestAttributes) (string, []byte, bool) {
			return ra.Username, turnsrv.GenerateAuthKey(ra.Username, ra.Realm, "minted-pass"), ra.Username == "minted-user"
		},
		PacketConnConfigs: []turnsrv.PacketConnConfig{{
			PacketConn:            udp,
			RelayAddressGenerator: &turnsrv.RelayAddressGeneratorStatic{RelayAddress: net.ParseIP("127.0.0.1"), Address: "127.0.0.1"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	// Handed over its control socket (turnICECtl).
	url := fmt.Sprintf("turn:%s?transport=udp", udp.LocalAddr().String())
	if err := setTurnICE(pushJSON(t, []string{url}, "minted-user", "minted-pass", time.Now().Add(10*time.Minute))); err != nil {
		t.Fatal(err)
	}
	pionICE, viewerICE := iceConfig()
	if !strings.Contains(fmt.Sprint(viewerICE), url) {
		t.Fatalf("the viewer's ICE servers (its sealed offer) do not name the TURN server handed to it: %v", viewerICE)
	}

	var se webrtc.SettingEngine
	se.SetIncludeLoopbackCandidate(true)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(se))
	relayOnly := webrtc.Configuration{ICEServers: pionICE, ICETransportPolicy: webrtc.ICETransportPolicyRelay}
	machine, err := api.NewPeerConnection(relayOnly)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = machine.Close() })
	viewer, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: toPion(viewerICE), ICETransportPolicy: webrtc.ICETransportPolicyRelay})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = viewer.Close() })

	got := make(chan string, 1)
	viewer.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnMessage(func(m webrtc.DataChannelMessage) { got <- string(m.Data) })
	})
	dc, err := machine.CreateDataChannel("term", nil)
	if err != nil {
		t.Fatal(err)
	}
	dc.OnOpen(func() { _ = dc.SendText("hello through TURN") })

	offer, _ := machine.CreateOffer(nil)
	gm := webrtc.GatheringCompletePromise(machine)
	_ = machine.SetLocalDescription(offer)
	<-gm
	_ = viewer.SetRemoteDescription(*machine.LocalDescription())
	answer, _ := viewer.CreateAnswer(nil)
	gv := webrtc.GatheringCompletePromise(viewer)
	_ = viewer.SetLocalDescription(answer)
	<-gv
	_ = machine.SetRemoteDescription(*viewer.LocalDescription())

	select {
	case m := <-got:
		if m != "hello through TURN" {
			t.Fatalf("got %q", m)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no direct channel formed for two relay-only peers: the session's offer carried no TURN server")
	}
}

func toPion(js []iceServerJSON) []webrtc.ICEServer {
	var out []webrtc.ICEServer
	for _, s := range js {
		ice := webrtc.ICEServer{URLs: s.URLs}
		if s.Username != "" {
			ice.Username, ice.Credential, ice.CredentialType = s.Username, s.Credential, webrtc.ICECredentialTypePassword
		}
		out = append(out, ice)
	}
	return out
}

// The pushed credentials are short-lived and only what they say: refused
// expired, said to last past turnICEMaxAhead, or naming anything but ICE
// servers; not offered once within turnICEMargin of their end; held in
// memory only (nothing written to its home, nothing in its environment).
func TestHandedTURNCredentialsExpireAndAreOnlyICEServers(t *testing.T) {
	forgetTurnICE(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	now := time.Now()
	ok := []string{"turns:turn.example.net:443?transport=tcp", "stun:stun.example.net:3478"}
	for _, c := range []struct {
		name string
		raw  string
	}{
		{"expired", pushJSON(t, ok, "u", "p", now.Add(-time.Second))},
		{"said to last an hour", pushJSON(t, ok, "u", "p", now.Add(time.Hour))},
		{"not an ICE server", pushJSON(t, []string{"https://evil.example/x"}, "u", "p", now.Add(5*time.Minute))},
		{"none", `{"ice":[],"expires":` + fmt.Sprint(now.Add(time.Minute).UnixMilli()) + `}`},
		{"too many", pushJSON(t, []string{"stun:a", "stun:b", "stun:c", "stun:d", "stun:e", "stun:f", "stun:g", "stun:h", "stun:i"}, "", "", now.Add(time.Minute))},
		{"not JSON", "turn:x"},
	} {
		if err := setTurnICE(c.raw); err == nil {
			t.Errorf("%s: taken", c.name)
		}
	}
	if turnICENow() != nil {
		t.Fatal("refused pushes are offered")
	}
	// Good, but about to end: not offered.
	if err := setTurnICE(pushJSON(t, ok, "u", "p", now.Add(10*time.Second))); err != nil {
		t.Fatal(err)
	}
	if turnICENow() != nil {
		t.Fatal("credentials 10 s from their end offered to a new connection")
	}
	if got := iceServersJSON(); len(got) != 1 || !strings.HasPrefix(got[0].URLs[0], "stun:") {
		t.Fatalf("offered with credentials about to end: %v", got)
	}
	// Good for minutes: offered after the STUN server.
	if err := setTurnICE(pushJSON(t, ok, "minted", "secret-cred", now.Add(5*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if got := iceServersJSON(); len(got) != 2 || got[1].Credential != "secret-cred" {
		t.Fatalf("not offered: %v", got)
	}
	// Memory only.
	if ents, _ := os.ReadDir(home); len(ents) != 0 {
		t.Fatalf("written to its home: %v", ents)
	}
	for _, kv := range os.Environ() {
		if strings.Contains(kv, "secret-cred") {
			t.Fatal("put in its environment")
		}
	}
}

// Nothing handed: the session offers STUN alone, as it always has.
func TestWithNoTURNHandedTheOfferIsAsBefore(t *testing.T) {
	forgetTurnICE(t)
	if got := iceServersJSON(); len(got) != 1 || !strings.HasPrefix(got[0].URLs[0], "stun:") {
		t.Fatalf("with nothing handed: %v", got)
	}
}
