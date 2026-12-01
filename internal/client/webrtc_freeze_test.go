// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/transport/v4/vnet"
	"github.com/pion/webrtc/v4"
)

// A viewer's link that freezes (every packet lost for seconds, as a phone's
// 5G link does) and comes back: the machine's side of the term channel must
// be heard again soon after it returns, not a retransmission backoff later.
// Its side is set up as the agent's real one (rtcSettings).
//
// What the machine controls, measured from the link's return:
//   - its output, to a viewer set up as a browser (Chrome's SCTP caps its
//     own retransmission timeout under a second): the first of it to arrive;
//   - the echo of the first key typed while frozen, to a viewer that sends
//     its held keys again at once (a short RTO of its own): with a
//     browser's, the echo waits on the browser's own retransmission too,
//     which no machine setting moves.
func TestTheTermChannelRecoversSoonAfterAFrozenLinkReturns(t *testing.T) {
	if testing.Short() {
		t.Skip("freezes the link for seconds")
	}
	if raceDetector {
		// A bound on real time; under -race everything runs several times
		// slower. The race step still runs the rest of this file.
		t.Skip("a timing bound: not under the race detector")
	}
	const freeze = 5 * time.Second
	got, err := freezeRecovery(rtcSettings(runtime.GOOS), browserRTOMax, freeze)
	if err != nil {
		t.Fatalf("%v freeze: %v", freeze, err)
	}
	t.Logf("%v freeze, a browser's viewer: its output %v after the link returned (a key's echo %v)",
		freeze, got.output.Round(time.Millisecond), got.echo.Round(time.Millisecond))
	if got.output > freezeRecoveryMax {
		t.Errorf("%v freeze: the machine's output came %v after the link returned, want at most %v",
			freeze, got.output.Round(time.Millisecond), freezeRecoveryMax)
	}
	got, err = freezeRecovery(rtcSettings(runtime.GOOS), quickRTOMax, freeze)
	if err != nil {
		t.Fatalf("%v freeze: %v", freeze, err)
	}
	t.Logf("%v freeze, a quick viewer: a key's echo %v after the link returned", freeze, got.echo.Round(time.Millisecond))
	if got.echo > freezeRecoveryMax {
		t.Errorf("%v freeze: a key typed while frozen echoed %v after the link returned, want at most %v",
			freeze, got.echo.Round(time.Millisecond), freezeRecoveryMax)
	}
}

// freezeRecoveryMax is how soon after a 5 s frozen link returns the machine
// must be heard again. Capped, it sends again at most rtcSCTPRTOMax (1 s)
// after the link is back; the rest is room for a shared CI runner. Uncapped,
// pion doubles its wait on each timeout during the freeze (1, 2, 4 s, ...),
// and how far its next try falls after the return depends on where in that
// sequence the freeze began: often past this bound, not always. So this is a
// guard against the wait growing back, not a measurement; the precise
// numbers are TestFreezeRecoveryTable's.
const freezeRecoveryMax = 1500 * time.Millisecond

// browserRTOMax is a browser's SCTP retransmission timeout cap (Chrome's
// dcsctp); quickRTOMax a viewer that sends its held keys again at once.
const (
	browserRTOMax = 800 * time.Millisecond
	quickRTOMax   = 150 * time.Millisecond
)

// The table behind the setting: each RTO max tried on the machine, each
// freeze, each viewer, a few runs. REMINAL_FREEZE_TABLE=1 to run it.
func TestFreezeRecoveryTable(t *testing.T) {
	if os.Getenv("REMINAL_FREEZE_TABLE") == "" {
		t.Skip("REMINAL_FREEZE_TABLE=1 to measure")
	}
	var out strings.Builder
	for _, c := range []struct{ machine, viewer time.Duration }{
		{0, browserRTOMax}, {0, quickRTOMax},
		{time.Second, browserRTOMax},
		{500 * time.Millisecond, browserRTOMax}, {500 * time.Millisecond, quickRTOMax},
		{400 * time.Millisecond, browserRTOMax}, {400 * time.Millisecond, quickRTOMax},
		{300 * time.Millisecond, browserRTOMax}, {300 * time.Millisecond, quickRTOMax},
	} {
		for _, freeze := range []time.Duration{3 * time.Second, 5 * time.Second} {
			var echoes, outs []string
			for run := 0; run < 5; run++ {
				se := rtcSettings(runtime.GOOS)
				if c.machine > 0 {
					se.SetSCTPRTOMax(c.machine)
				}
				got, err := freezeRecovery(se, c.viewer, freeze)
				if err != nil {
					echoes = append(echoes, "err:"+err.Error())
					continue
				}
				echoes = append(echoes, got.echo.Round(time.Millisecond).String())
				outs = append(outs, got.output.Round(time.Millisecond).String())
			}
			name := "as built"
			if c.machine > 0 {
				name = c.machine.String()
			}
			fmt.Fprintf(&out, "machine rto max %-9s viewer %-6v freeze %v: first output %v; first echo %v\n", name, c.viewer, freeze, outs, echoes)
		}
	}
	t.Log("\n" + out.String())
}

// recovered is how long after a frozen link returned the viewer had the echo
// of the first key typed while it was frozen (echo), and any output from the
// machine at all (output).
type recovered struct{ echo, output time.Duration }

// freezeRecovery connects a machine (its settings, machineSE) and a viewer
// over a virtual network, types a key every 50 ms while the machine draws
// output every 100 ms and echoes each key, freezes the link for freeze, and
// says how long after it returned the viewer heard from the machine.
func freezeRecovery(machineSE webrtc.SettingEngine, viewerRTOMax, freeze time.Duration) (recovered, error) {
	wan, err := vnet.NewRouter(&vnet.RouterConfig{CIDR: "10.9.0.0/24", LoggerFactory: logging.NewDefaultLoggerFactory()})
	if err != nil {
		return recovered{}, err
	}
	var frozen atomic.Bool
	wan.AddChunkFilter(func(vnet.Chunk) bool { return !frozen.Load() })
	machineNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.9.0.2"}})
	if err != nil {
		return recovered{}, err
	}
	viewerNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.9.0.3"}})
	if err != nil {
		return recovered{}, err
	}
	if err := wan.AddNet(machineNet); err != nil {
		return recovered{}, err
	}
	if err := wan.AddNet(viewerNet); err != nil {
		return recovered{}, err
	}
	if err := wan.Start(); err != nil {
		return recovered{}, err
	}
	defer func() { _ = wan.Stop() }()

	machineSE.SetNet(machineNet)
	machineSE.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled) // a virtual network: nothing to look up
	machine, err := webrtc.NewAPI(webrtc.WithMediaEngine(&webrtc.MediaEngine{}), webrtc.WithSettingEngine(machineSE)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return recovered{}, err
	}
	defer machine.Close()
	var viewerSE webrtc.SettingEngine
	viewerSE.SetNet(viewerNet)
	viewerSE.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	viewerSE.SetSCTPRTOMax(viewerRTOMax)
	viewer, err := webrtc.NewAPI(webrtc.WithMediaEngine(&webrtc.MediaEngine{}), webrtc.WithSettingEngine(viewerSE)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return recovered{}, err
	}
	defer viewer.Close()

	// The machine's term channel: each key echoed at once, and output drawn
	// on its own every 100 ms (a prompt redrawn, a clock, a spinner).
	term, err := machine.CreateDataChannel("term", nil)
	if err != nil {
		return recovered{}, err
	}
	stop := make(chan struct{})
	defer close(stop)
	term.OnMessage(func(m webrtc.DataChannelMessage) { _ = term.Send(append([]byte("e"), m.Data...)) })
	term.OnOpen(func() {
		go func() {
			tick := time.NewTicker(100 * time.Millisecond)
			defer tick.Stop()
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				case <-tick.C:
					_ = term.SendText(fmt.Sprintf("o%d", n))
				}
			}
		}()
	})

	// The viewer: keys every 50 ms, each numbered; what comes back, timed.
	type heard struct {
		at  time.Time
		msg string
	}
	var mu sync.Mutex
	var log []heard
	sentAt := map[int]time.Time{}
	open := make(chan *webrtc.DataChannel, 1)
	viewer.OnDataChannel(func(d *webrtc.DataChannel) {
		d.OnOpen(func() { open <- d })
		d.OnMessage(func(m webrtc.DataChannelMessage) {
			mu.Lock()
			log = append(log, heard{time.Now(), string(m.Data)})
			mu.Unlock()
		})
	})

	// Signalling, whole descriptions once gathered.
	offer, err := machine.CreateOffer(nil)
	if err != nil {
		return recovered{}, err
	}
	gathered := webrtc.GatheringCompletePromise(machine)
	if err := machine.SetLocalDescription(offer); err != nil {
		return recovered{}, err
	}
	<-gathered
	if err := viewer.SetRemoteDescription(*machine.LocalDescription()); err != nil {
		return recovered{}, err
	}
	answer, err := viewer.CreateAnswer(nil)
	if err != nil {
		return recovered{}, err
	}
	gathered = webrtc.GatheringCompletePromise(viewer)
	if err := viewer.SetLocalDescription(answer); err != nil {
		return recovered{}, err
	}
	<-gathered
	if err := machine.SetRemoteDescription(*viewer.LocalDescription()); err != nil {
		return recovered{}, err
	}
	var dc *webrtc.DataChannel
	select {
	case dc = <-open:
	case <-time.After(10 * time.Second):
		return recovered{}, fmt.Errorf("the term channel never opened")
	}
	go func() {
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for n := 0; ; n++ {
			select {
			case <-stop:
				return
			case <-tick.C:
				mu.Lock()
				sentAt[n] = time.Now()
				mu.Unlock()
				_ = dc.SendText(fmt.Sprintf("k%d", n))
			}
		}
	}()

	time.Sleep(1500 * time.Millisecond) // warm: RTT measured, the line busy
	frozeAt := time.Now()
	frozen.Store(true)
	time.Sleep(freeze)
	frozen.Store(false)
	back := time.Now()

	deadline := time.Now().Add(20 * time.Second)
	var got recovered
	for time.Now().Before(deadline) {
		mu.Lock()
		for _, h := range log {
			if !h.at.After(back) {
				continue
			}
			if got.output == 0 {
				got.output = h.at.Sub(back)
			}
			var n int
			if got.echo == 0 && strings.HasPrefix(h.msg, "ek") {
				if _, err := fmt.Sscanf(h.msg, "ek%d", &n); err == nil && !sentAt[n].Before(frozeAt) {
					got.echo = h.at.Sub(back)
				}
			}
		}
		mu.Unlock()
		if got.echo != 0 {
			return got, nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return got, fmt.Errorf("no key typed while frozen echoed within 20 s of the link's return")
}

// Window frames on a slow path, under each retransmission timeout cap: the
// cap is the whole association's, so a cap under the path's round trip
// sends chunks again before their acks can arrive, and every such expiry
// sets the window back to one packet for frames and terminal alike. Frames
// (20 KB at 30 a second, unordered, 150 ms lifetime as the real channel)
// and a key every 100 ms on the term channel, its echo timed, for each
// round trip. REMINAL_FRAMES_TABLE=1 to run it.
func TestFramesOnASlowPathTable(t *testing.T) {
	if os.Getenv("REMINAL_FRAMES_TABLE") == "" {
		t.Skip("REMINAL_FRAMES_TABLE=1 to measure")
	}
	var out strings.Builder
	for _, rtt := range []time.Duration{300 * time.Millisecond, 600 * time.Millisecond, 900 * time.Millisecond, 1200 * time.Millisecond} {
		for _, rto := range []time.Duration{-1, 500 * time.Millisecond, 800 * time.Millisecond, time.Second} {
			name := "no cap"
			if rto > 0 {
				name = rto.String()
			}
			got, err := framesOverPath(rto, rtt)
			if err != nil {
				fmt.Fprintf(&out, "rtt %v, rto max %-7s: %v\n", rtt, name, err)
				continue
			}
			fmt.Fprintf(&out, "rtt %v, rto max %-7s: frames %d of %d sent (%d KB/s); key echo p50 %v, max %v\n",
				rtt, name, got.frames, got.sent, got.kbps, got.echoP50.Round(time.Millisecond), got.echoMax.Round(time.Millisecond))
		}
	}
	t.Log("\n" + out.String())
}

// pathResult is what framesOverPath measured.
type pathResult struct {
	sent, frames, kbps int
	echoP50, echoMax   time.Duration
}

// framesOverPath connects a machine (its real settings, its RTO cap set to
// rto; below zero, pion's own) and a viewer over a virtual link of round
// trip rtt (a tenth of it jitter), sends frames and keys for 8 s, and says
// what got through.
func framesOverPath(rto, rtt time.Duration) (pathResult, error) {
	var res pathResult
	wan, err := vnet.NewRouter(&vnet.RouterConfig{CIDR: "10.9.1.0/24", MinDelay: rtt / 2, MaxJitter: rtt / 10,
		LoggerFactory: logging.NewDefaultLoggerFactory()})
	if err != nil {
		return res, err
	}
	machineNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.9.1.2"}})
	if err != nil {
		return res, err
	}
	viewerNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.9.1.3"}})
	if err != nil {
		return res, err
	}
	if err := wan.AddNet(machineNet); err != nil {
		return res, err
	}
	if err := wan.AddNet(viewerNet); err != nil {
		return res, err
	}
	if err := wan.Start(); err != nil {
		return res, err
	}
	defer func() { _ = wan.Stop() }()

	machineSE := rtcSettings(runtime.GOOS)
	if rto < 0 {
		machineSE.SetSCTPRTOMax(0) // pion's own
	} else {
		machineSE.SetSCTPRTOMax(rto)
	}
	machineSE.SetNet(machineNet)
	machineSE.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	machine, err := webrtc.NewAPI(webrtc.WithMediaEngine(&webrtc.MediaEngine{}), webrtc.WithSettingEngine(machineSE)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return res, err
	}
	defer machine.Close()
	var viewerSE webrtc.SettingEngine
	viewerSE.SetNet(viewerNet)
	viewerSE.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	viewerSE.SetSCTPRTOMax(browserRTOMax)
	viewer, err := webrtc.NewAPI(webrtc.WithMediaEngine(&webrtc.MediaEngine{}), webrtc.WithSettingEngine(viewerSE)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return res, err
	}
	defer viewer.Close()

	ordered, lifetime := false, uint16(rtcFrameLifetimeMS)
	frames, err := machine.CreateDataChannel("frames", &webrtc.DataChannelInit{Ordered: &ordered, MaxPacketLifeTime: &lifetime})
	if err != nil {
		return res, err
	}
	term, err := machine.CreateDataChannel("term", nil)
	if err != nil {
		return res, err
	}
	term.OnMessage(func(m webrtc.DataChannelMessage) { _ = term.Send(m.Data) })

	var mu sync.Mutex
	var gotFrames, gotBytes int
	sentAt := map[string]time.Time{}
	var echoes []time.Duration
	opened := make(chan *webrtc.DataChannel, 2)
	viewer.OnDataChannel(func(d *webrtc.DataChannel) {
		switch d.Label() {
		case "frames":
			d.OnMessage(func(m webrtc.DataChannelMessage) {
				mu.Lock()
				gotFrames++
				gotBytes += len(m.Data)
				mu.Unlock()
			})
		case "term":
			d.OnMessage(func(m webrtc.DataChannelMessage) {
				mu.Lock()
				if at, ok := sentAt[string(m.Data)]; ok {
					echoes = append(echoes, time.Since(at))
				}
				mu.Unlock()
			})
		}
		d.OnOpen(func() { opened <- d })
	})

	offer, err := machine.CreateOffer(nil)
	if err != nil {
		return res, err
	}
	gathered := webrtc.GatheringCompletePromise(machine)
	if err := machine.SetLocalDescription(offer); err != nil {
		return res, err
	}
	<-gathered
	if err := viewer.SetRemoteDescription(*machine.LocalDescription()); err != nil {
		return res, err
	}
	answer, err := viewer.CreateAnswer(nil)
	if err != nil {
		return res, err
	}
	gathered = webrtc.GatheringCompletePromise(viewer)
	if err := viewer.SetLocalDescription(answer); err != nil {
		return res, err
	}
	<-gathered
	if err := machine.SetRemoteDescription(*viewer.LocalDescription()); err != nil {
		return res, err
	}
	var viewerTerm *webrtc.DataChannel
	for i := 0; i < 2; i++ {
		select {
		case d := <-opened:
			if d.Label() == "term" {
				viewerTerm = d
			}
		case <-time.After(15 * time.Second):
			return res, fmt.Errorf("the channels never opened")
		}
	}
	if viewerTerm == nil {
		return res, fmt.Errorf("no term channel")
	}

	const run = 8 * time.Second
	frame := make([]byte, 20<<10)
	end := time.Now().Add(run)
	frameTick := time.NewTicker(33 * time.Millisecond)
	defer frameTick.Stop()
	keyTick := time.NewTicker(100 * time.Millisecond)
	defer keyTick.Stop()
	for n := 0; time.Now().Before(end); {
		select {
		case <-frameTick.C:
			if frames.BufferedAmount() < 1<<20 { // as the agent skips a frame for a full channel
				if frames.Send(frame) == nil {
					res.sent++
				}
			}
		case <-keyTick.C:
			k := fmt.Sprintf("k%d", n)
			n++
			mu.Lock()
			sentAt[k] = time.Now()
			mu.Unlock()
			_ = viewerTerm.SendText(k)
		}
	}
	time.Sleep(rtt + time.Second) // the last of them in
	mu.Lock()
	defer mu.Unlock()
	res.frames, res.kbps = gotFrames, gotBytes/1024/int(run/time.Second)
	if len(echoes) > 0 {
		sorted := append([]time.Duration(nil), echoes...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		res.echoP50, res.echoMax = sorted[len(sorted)/2], sorted[len(sorted)-1]
	}
	return res, nil
}
