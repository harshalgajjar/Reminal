// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"time"

	"reminal/internal/session"
)

// The daemon watches this machine's CPU and power on behalf of every phone
// that subscribed, and pushes when one of that phone's rules trips. It runs
// whether or not anyone is viewing — which is the point: the alert matters
// most when nobody is looking — and costs nothing on a machine with no
// subscribers, because it only samples when some phone asked for something:
// with none it has no tick at all, and push.json is read again only when it
// changed.

// pushTick is how often the watcher samples, while some phone asked for
// something. Every alert should land within seconds of its rule tripping, so
// this is short; the CPU reading behind it is a stream on macOS (pushCPU), not
// a fresh `top` each time. Power does not even wait for the tick: a plug or
// unplug wakes the watcher straight away (see watchPowerChanges).
var pushTick = 2 * time.Second

// pushIdleLook is how often a watcher with no phone to watch for stats
// push.json for one subscribed by another process. One in this process wakes
// it at once (pushSubsSaved). A stat, not a read.
var pushIdleLook = 30 * time.Second

// pushSubsRead reads push.json for the watcher; a test counts the reads.
var pushSubsRead = loadPushSubs

// pushSubsSaved wakes the watcher when this process has written push.json.
var pushSubsSaved = make(chan struct{}, 1)

// pushSubsCache is push.json's subscriptions as the watcher last read them,
// read again only when the file's stat changed: it is written whole by rename
// (atomicfile), so a write is a new file, and a new mtime or size.
type pushSubsCache struct {
	read bool
	fi   os.FileInfo // nil: no file when last looked
	subs []pushEntry
	err  error
}

func (c *pushSubsCache) get() ([]pushEntry, error) {
	path, err := pushStorePath()
	if err != nil {
		return nil, err
	}
	// Stat first: a write landing between the stat and the read is read now
	// and read again next look, never missed.
	fi, err := os.Stat(path)
	if err != nil {
		fi = nil
	}
	if c.read && sameFileStamp(c.fi, fi) {
		return c.subs, c.err
	}
	c.read, c.fi = true, fi
	if fi == nil {
		c.subs, c.err = nil, nil // no file: no phones
		return nil, nil
	}
	pushStoreMu.Lock()
	c.subs, c.err = pushSubsRead()
	pushStoreMu.Unlock()
	// One that could not be read is read again next look, as it always was.
	c.read = c.err == nil
	return c.subs, c.err
}

func sameFileStamp(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// pushBatteryRefresh is how old the battery reading may get between power
// changes. On macOS a reading is a pmset fork, and every change that matters
// already arrives through watchPowerChanges, so this is only the backstop.
const pushBatteryRefresh = 10 * time.Second

// pushCPUCooldown is the least time between two CPU alerts to one phone. A
// build that pins the CPU for an hour should say so once, not six times.
const pushCPUCooldown = 30 * time.Minute

// pushChargerSettle is how long a power change must hold before it is
// announced, so a wobbly cable is one alert, not a burst. Short, because the
// watcher re-reads power this long after any change instead of waiting for
// the next tick.
const pushChargerSettle = 3 * time.Second

// pushSample is one reading of the machine.
type pushSample struct {
	At    time.Time
	CPU   float64
	CPUOK bool
	Bat   *Battery
}

// pushState is one phone's memory of what it has already been told.
type pushState struct {
	cpuHigh pushBand // above the upper line
	cpuLow  pushBand // below the lower line

	batDisarmed  bool // fired; re-arms on charging or a clear recovery
	timeDisarmed bool // same, for the time-left rule

	plugged      *bool // last settled "on AC" state; nil until first reading
	pendingPlug  bool
	pendingSince time.Time // when the unsettled change was first seen; zero if none
}

// pushBand tracks one "outside the range" condition: how long it has held,
// whether it has already been announced, and when.
type pushBand struct {
	since    time.Time
	firedAt  time.Time
	disarmed bool // announced; re-arms only after a clear recovery
}

// step advances the band by one sample. out: the condition holds now.
// recovered: the reading is far enough back inside to re-arm (a margin, so
// hovering at the line cannot alternate fire / re-arm / fire). Reports the
// duration held when an alert is due.
func (b *pushBand) step(at time.Time, out, recovered bool, need time.Duration) (time.Duration, bool) {
	if !out {
		b.since = time.Time{}
		if recovered {
			b.disarmed = false
		}
		return 0, false
	}
	if b.since.IsZero() {
		b.since = at
	}
	held := at.Sub(b.since)
	cooled := b.firedAt.IsZero() || at.Sub(b.firedAt) >= pushCPUCooldown
	if b.disarmed || !cooled || held < need {
		return 0, false
	}
	b.disarmed, b.firedAt = true, at
	return held, true
}

// evaluatePush advances st by one sample and returns the alerts rules ask for.
// Pure: no I/O, so the edge cases (hysteresis, cooldown, debounce) are tested
// directly rather than by waiting on a real battery.
func evaluatePush(rules pushRules, st *pushState, s pushSample, host string) []pushMessage {
	var out []pushMessage

	if s.CPUOK && rules.CPU {
		mins := time.Duration(rules.CPUMins) * time.Minute
		if m, ok := st.cpuHigh.step(s.At, s.CPU >= float64(rules.CPUPct), s.CPU < float64(rules.CPUPct)-10, mins); ok {
			out = append(out, pushMessage{Title: host, Body: fmt.Sprintf("CPU at %.0f%% for %s", s.CPU, humanMins(m)), Tag: "cpu"})
		}
		if rules.CPULow > 0 {
			if m, ok := st.cpuLow.step(s.At, s.CPU <= float64(rules.CPULow), s.CPU > float64(rules.CPULow)+5, mins); ok {
				out = append(out, pushMessage{Title: host, Body: fmt.Sprintf("CPU down to %.0f%% for %s", s.CPU, humanMins(m)), Tag: "cpu-low"})
			}
		}
	}

	if b := s.Bat; b != nil && b.Pct != nil {
		pct := *b.Pct
		onAC := b.State != "discharging"

		// Both battery alerts carry both numbers: a percentage says little
		// without the time it buys, and a time says little without the charge.
		if !onAC && pct <= rules.BatPct {
			if rules.Battery && !st.batDisarmed {
				body := fmt.Sprintf("Battery at %d%% — plug in soon", pct)
				if b.Mins > 0 {
					body = fmt.Sprintf("Battery at %d%% · about %s left", pct, durText(b.Mins))
				}
				out = append(out, pushMessage{Title: host, Body: body, Tag: "battery"})
				st.batDisarmed = true
			}
		} else if onAC || pct > rules.BatPct+5 {
			st.batDisarmed = false
		}

		// Time left, only where the OS estimates it. A reading of 0 means the
		// OS declined to guess (it does for a minute or two after any power
		// change), which neither trips the rule nor re-arms it.
		if !onAC && b.Mins > 0 && b.Mins <= rules.BatMins {
			if rules.BatTime && !st.timeDisarmed {
				out = append(out, pushMessage{
					Title: host,
					Body:  fmt.Sprintf("About %s of battery left · %d%%", durText(b.Mins), pct),
					Tag:   "battery-time",
				})
				st.timeDisarmed = true
			}
		} else if onAC || b.Mins > rules.BatMins+15 {
			st.timeDisarmed = false
		}

		// Tracked even while the charger rule is off, so switching it on
		// later does not announce a change that happened hours ago.
		switch {
		case st.plugged == nil:
			v := onAC
			st.plugged = &v
		case onAC == *st.plugged:
			st.pendingSince = time.Time{}
		default:
			if st.pendingSince.IsZero() || st.pendingPlug != onAC {
				st.pendingPlug, st.pendingSince = onAC, s.At
			}
			if s.At.Sub(st.pendingSince) >= pushChargerSettle {
				v := onAC
				st.plugged, st.pendingSince = &v, time.Time{}
				if rules.Charger {
					body := fmt.Sprintf("Charger unplugged — on battery at %d%%", pct)
					if b.Mins > 0 {
						body += fmt.Sprintf(" · about %s left", durText(b.Mins))
					}
					if onAC {
						body = fmt.Sprintf("Charger connected — %d%%", pct)
					}
					out = append(out, pushMessage{Title: host, Body: body, Tag: "charger"})
				}
			}
		}
	}
	return out
}

func humanMins(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	if m <= 1 {
		return "a minute"
	}
	return fmt.Sprintf("%d minutes", m)
}

// durText renders an OS time estimate the way people say it: "45 min",
// "1 h", "1 h 20 min".
func durText(mins int) string {
	h, m := mins/60, mins%60
	switch {
	case h == 0:
		return fmt.Sprintf("%d min", m)
	case m == 0:
		return fmt.Sprintf("%d h", h)
	default:
		return fmt.Sprintf("%d h %d min", h, m)
	}
}

// pushHostLabel is the notification title: the name people call this machine.
func pushHostLabel() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "reminal"
	}
	return strings.TrimSuffix(h, ".local")
}

// machinePushURL is where a tap on one of this machine's alerts opens: the
// machine's session in use most recently (pushSessionURL), so the tap lands
// on the machine the alert is about, or home ("/") when it runs none.
func machinePushURL() string {
	all, err := session.ReadAllActive()
	if err != nil {
		return "/"
	}
	return pushSessionURL(all)
}

// pushSessionID is a session id as the page's service worker takes one in a
// tapped alert's address (sw.js notificationURL).
var pushSessionID = regexp.MustCompile(`^[A-HJ-NP-Z2-9]{8}$`)

// pushSessionURL picks, of a machine's sessions, the terminal (not a port
// forward) active most recently, as "/?s=" and its id; "/" with none.
func pushSessionURL(all []session.Active) string {
	var best *session.Active
	for i := range all {
		a := &all[i]
		if a.IsPort() || !pushSessionID.MatchString(a.ID) {
			continue
		}
		if best == nil || a.LastActive().After(best.LastActive()) {
			best = a
		}
	}
	if best == nil {
		return "/"
	}
	return "/?s=" + best.ID
}

// runPushWatcher is the daemon's alert loop.
func runPushWatcher(stop <-chan struct{}) {
	states := map[string]*pushState{}
	// The sampling tick runs only while some phone asked for something;
	// otherwise the watcher waits for push.json to change (pushSubsSaved, or
	// the pushIdleLook stat for another process's write) or power to move.
	var t *time.Ticker
	var tick <-chan time.Time
	defer func() {
		if t != nil {
			t.Stop()
		}
	}()
	sampling := func(on bool) {
		switch {
		case on && t == nil:
			t = time.NewTicker(pushTick)
			tick = t.C
		case !on && t != nil:
			t.Stop()
			t, tick = nil, nil
		}
	}
	look := time.NewTimer(0) // the first look at once
	defer look.Stop()
	var subsNow pushSubsCache
	power := make(chan struct{}, 1)
	go watchPowerChanges(stop, power)
	// recheck confirms a power change once it has had pushChargerSettle to
	// hold, instead of leaving it for the next tick.
	recheck := time.NewTimer(time.Hour)
	recheck.Stop()
	var batAt time.Time
	var bat *Battery
	for {
		fresh := false
		select {
		case <-stop:
			return
		case <-tick:
		case <-pushSubsSaved:
		case <-look.C:
			look.Reset(pushIdleLook)
		case <-power:
			fresh = true
			recheck.Reset(pushChargerSettle + 200*time.Millisecond)
		case <-recheck.C:
			fresh = true
		}
		subs, err := subsNow.get()
		if err != nil || len(subs) == 0 {
			clear(states)
			sampling(false)
			continue
		}
		wantCPU, wantAny := false, false
		for _, e := range subs {
			wantCPU = wantCPU || e.Rules.CPU
			wantAny = wantAny || e.Rules.any()
		}
		sampling(wantAny)
		if !wantAny {
			continue
		}
		s := pushSample{At: time.Now()}
		if fresh || s.At.Sub(batAt) >= pushBatteryRefresh {
			bat, batAt = FreshBattery(), s.At
		}
		s.Bat = bat
		if wantCPU && !fresh {
			s.CPU, s.CPUOK = pushCPU()
		}
		host := pushHostLabel()
		live := map[string]bool{}
		for _, e := range subs {
			ep := e.Sub.Endpoint
			live[ep] = true
			st := states[ep]
			if st == nil {
				st = &pushState{}
				states[ep] = st
			}
			for _, m := range evaluatePush(e.Rules.clamp(), st, s, host) {
				m.At = s.At.UnixMilli()
				go deliverPush(e, m)
			}
		}
		for ep := range states {
			if !live[ep] {
				delete(states, ep)
			}
		}
	}
}

// sendBound sends one alert to e's phone with the best token it has: a new
// one first (kept if the relay takes it, dropped if it is not this
// machine's), then the phone's token. One the relay no longer takes is
// dropped and that alert is lost: the phone then has no token here, so the
// page offers Renew alerts on this phone and doctor says so. A phone with
// none is sent nothing (errPushRenew).
func sendBound(e pushEntry, m pushMessage) error {
	if e.NewToken != "" {
		err := sendPush(e.Sub, e.NewToken, m)
		if err == nil {
			_ = promotePushToken(e.Sub.Endpoint, e.NewToken)
			return nil
		}
		if !errors.Is(err, errPushUnbound) {
			return err
		}
		_ = dropNewPushToken(e.Sub.Endpoint, e.NewToken)
	}
	err := sendPush(e.Sub, e.Token, m)
	if errors.Is(err, errPushUnbound) {
		_ = clearPushToken(e.Sub.Endpoint, e.Token)
	}
	return err
}

// deliverPush sends one alert, and forgets the subscription if the phone is
// gone or its owner has been removed from this machine.
func deliverPush(e pushEntry, m pushMessage) {
	if !e.stillOwner() {
		_ = removePushSub(e.Sub.Endpoint)
		return
	}
	m.URL = machinePushURL()
	err := sendBound(e, m)
	if errors.Is(err, errPushGone) {
		_ = removePushSub(e.Sub.Endpoint)
		return
	}
	if err != nil {
		log.Printf("alert not delivered: %v", err)
	}
}
