// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

// Control sessions. An owner starts full control from their page with
// `start`: signed by the device key, approved with the device's passkey,
// and naming an X25519 key the page made for this session alone. The
// helper answers with a session key wrapped for that key; from then on the
// owner's acts, frames included, go sealed with it. Anything else holding
// the device key (an agent on that device) can reach the channel, but not
// the session: it cannot read the screen the owner sees, nor act in it.
//
// Agents act under an owner's agent_allow (passkey, with PIN or
// biometrics), outside any session; they can never start one, nor allow
// themselves.
//
// While a control session is on, the banner says so on the computer's
// screen; its Stop (StopLocal) ends the session.

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"reminal/internal/crypto"
)

const (
	// IdleEnd is how long a control session lasts with no act in it.
	IdleEnd = 2 * time.Minute
	// MaxSession is how long one lasts at most, however busy: then a
	// fresh start, with a passkey, is needed.
	MaxSession = time.Hour
	// frameEvery bounds the frame rate (ten a second).
	frameEvery = 100 * time.Millisecond
	// startsPerHour bounds how many control sessions one device starts
	// in an hour: each is a notice every owner keeps until told.
	startsPerHour = 12
	// refusalWindow: refusals are logged once per reason per window, then
	// counted.
	refusalWindow = time.Minute
)

// counted are the acts a control session counts rather than logs one by
// one: a frame stream is ten a second, and the log is for reading.
var counted = map[string]bool{CmdFrame: true, CmdPointer: true, CmdKey: true, CmdText: true}

// Why an act is refused by its session or passkey.
var (
	ErrNoSession    = errors.New("full control has not been started from this page: start it first")
	ErrNotYours     = errors.New("that control session was started by another device")
	ErrNoPasskey    = errors.New("this device has no passkey here yet: pair one with the code from the computer")
	ErrNeedUV       = errors.New("allowing agents needs the passkey's PIN or biometrics, not only a touch")
	ErrStartNeedsUV = errors.New("starting full control needs the passkey's PIN or biometrics, not only a touch")
	ErrManyStarts   = errors.New("full control was started too often from this device in the last hour; try again later")
	ErrSessionKey   = errors.New("the page's session key is not an X25519 public key")
	errFrameTooFast = errors.New("frames are asked for faster than ten a second")
)

// ctlSession is one owner page's session.
type ctlSession struct {
	device  string
	box     *crypto.Box
	started time.Time
	expires time.Time
}

// Device is a pinned owner device, as hello lists it for the page's
// Remove: ID is what a revoke names.
type Device struct {
	ID     string `json:"id"`              // rmnl_... full id
	Device string `json:"device"`          // dv_... fingerprint
	Label  string `json:"label,omitempty"` // the install label
}

// Control is who is in control now, as hello tells it.
type Control struct {
	Device string `json:"device"`          // fingerprint
	Label  string `json:"label,omitempty"` // its label, when it has one
	Agent  string `json:"agent,omitempty"` // the agent it acts for, if any
	Since  int64  `json:"since"`           // unix: when the control session started
}

// control is the live control session: who is in control, the owner
// pages' sessions in it, and what was done.
type control struct {
	live      bool
	since     time.Time // when it started
	lastAct   time.Time
	by, byFor string // the device (and agent) of the latest act
	counts    map[string]int
	sessions  map[string]*ctlSession
	lastFrame time.Time
	starts    map[string][]time.Time // device -> its starts in the last hour

	refusals    map[string]int // reason -> acts not logged one by one, this window
	refusalFrom time.Time
}

func (h *Host) sessionBox(id string) *crypto.Box {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.ctl.sessions[id]; s != nil {
		return s.box
	}
	return nil
}

// label is a device's label, made fit to show; "" without one.
func (h *Host) label(fp string) string { return DisplayName(h.Labels[fp]) }

// event is an event of kind for the acting device and agent.
func (h *Host) event(kind, device, agent string, now time.Time) Event {
	return Event{Kind: kind, Computer: h.Hostname, Device: device, Label: h.label(device), Agent: agentName(agent), Unix: now.Unix()}
}

func agentName(actor string) string { return strings.TrimPrefix(actor, "agent:") }

// Handle checks and does one act that came in session ("" for none), logs
// it, and says what came of it.
func (h *Host) Handle(a Act, session string) Reply {
	now := h.now()
	h.Expire()
	t, err := h.Gate.Take(a, now)
	if err != nil {
		// Nothing of a refused act but its command (named only when it is
		// one of the list) is logged: the rest is unproven.
		h.refused(Entry{Time: now, Command: a.Command, Err: err})
		return Reply{Error: err.Error()}
	}
	if h.afterGate != nil {
		h.afterGate()
	}
	uv, err := h.authorize(t, a, session, now)
	if err != nil {
		h.refused(Entry{Time: now, Command: t.Command, Device: t.Device, Actor: t.Actor, Err: err})
		return Reply{Error: err.Error()}
	}
	if t.Command == CmdFrame {
		h.mu.Lock()
		soon := now.Sub(h.ctl.lastFrame) < frameEvery
		if !soon {
			h.ctl.lastFrame = now
		}
		h.mu.Unlock()
		if soon {
			h.refused(Entry{Time: now, Command: t.Command, Device: t.Device, Actor: t.Actor, Err: errFrameTooFast})
			return Reply{Error: errFrameTooFast.Error()}
		}
	}
	switch t.Command {
	case CmdEnd:
		// Any owner may end a session, whoever started it; so may an
		// allowed agent (it can only end what it is allowed in).
		h.log(Entry{Time: now, Command: t.Command, Device: t.Device, Actor: t.Actor})
		h.endSession(EvEnded, "by "+who(t.Device, t.Actor), now)
		return Reply{OK: true}
	case CmdStart:
		open, err := h.beginSession(t, uv, now)
		h.log(Entry{Time: now, Command: t.Command, Device: t.Device, Err: err})
		if err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true, Started: open}
	case CmdPair, CmdPasskeyAdd:
		err := h.register(t, a, now)
		h.log(Entry{Time: now, Command: t.Command, Device: t.Device, Err: err})
		if err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true}
	case CmdRevoke:
		err := h.revoke(t, now)
		h.log(Entry{Time: now, Command: t.Command, Device: t.Device, Err: err})
		if err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{OK: true}
	}
	if inSession[t.Command] {
		if err := h.touchSession(t, now); err != nil {
			h.refused(Entry{Time: now, Command: t.Command, Device: t.Device, Actor: t.Actor, Err: err})
			return Reply{Error: err.Error()}
		}
	}
	var (
		res   Result
		rep   Reply
		quiet bool // done, changing nothing: counted, not a line each
	)
	switch t.Command {
	case CmdAgentAllow:
		until := time.Unix(t.Until, 0)
		h.Gate.AllowAgents(until, t.DeviceID)
		rep.AgentsUntil = until.Unix()
		e := h.event(EvAgentsOn, t.Device, "", now)
		e.Until = until.Unix()
		defer h.notice(e)
	case CmdAgentEnd:
		// Told, and logged, only when it changes something: any device-key
		// holder can send it, as often as it likes.
		if h.Gate.EndAgents() {
			defer h.notice(h.event(EvAgentsOff, t.Device, "", now))
		} else {
			quiet = true
		}
		h.endAgentsSession(now)
	default:
		res, err = h.Exec.Do(t.Request)
		quiet = err == nil && t.Command == CmdHello
	}
	switch {
	case counted[t.Command] && err == nil:
		h.mu.Lock()
		if h.ctl.counts != nil {
			h.ctl.counts[t.Command]++
		}
		h.mu.Unlock()
	case quiet:
		h.tally(Entry{Time: now, Command: t.Command, Device: t.Device, Actor: t.Actor, Desktop: res.Desktop, Session: res.Session}, t.Command+" (nothing changed)")
	default:
		h.log(Entry{Time: now, Command: t.Command, Device: t.Device, Actor: t.Actor, Desktop: res.Desktop, Session: res.Session, Err: err})
	}
	if err != nil {
		return Reply{Error: err.Error(), Result: Result{Desktop: res.Desktop, Session: res.Session}}
	}
	rep.OK, rep.Result = true, res
	if t.Command == CmdHello {
		rep.Version, rep.Host, rep.SAS = h.Version, h.Hostname, h.SAS
		h.mu.Lock()
		if h.ctl.live {
			rep.Control = &Control{Device: h.ctl.by, Label: h.label(h.ctl.by), Agent: agentName(h.ctl.byFor), Since: h.ctl.since.Unix()}
		}
		h.mu.Unlock()
		if u := h.Gate.AgentsUntil(now); !u.IsZero() {
			rep.AgentsUntil = u.Unix()
		}
		if t.Actor == "" { // owners only: who may act is not an agent's to read
			for _, k := range h.Gate.Owners() {
				fp := Fingerprint(k)
				rep.Devices = append(rep.Devices, Device{ID: ID(k), Device: fp, Label: h.label(fp)})
			}
		}
	}
	return rep
}

// authorize is what an act needs beyond the gate (signature, pin, args,
// agents' allow): a passkey to start control, allow agents, or add a
// passkey; and, for an owner's acts on the machine, to come in a control
// session that device started. An act that comes in a session must be
// that session's device's, whatever it is. It says whether the passkey
// showed the person verified (PIN, biometrics).
func (h *Host) authorize(t Taken, a Act, session string, now time.Time) (bool, error) {
	if session != "" {
		h.mu.Lock()
		s := h.ctl.sessions[session]
		h.mu.Unlock()
		if s == nil {
			return false, ErrNoSession
		}
		if s.device != t.DeviceID || t.Actor != "" {
			return false, ErrNotYours
		}
	}
	if needsPresence[t.Command] {
		uv, err := h.presence(t, a)
		if err == nil && !uv {
			switch t.Command {
			case CmdAgentAllow:
				return false, ErrNeedUV
			case CmdStart:
				return false, ErrStartNeedsUV
			}
		}
		return uv, err
	}
	if inSession[t.Command] && t.Actor == "" && session == "" {
		return false, ErrNoSession
	}
	return false, nil
}

// presence checks the act's assertion against the device's passkeys, and
// keeps the passkey's new counter.
func (h *Host) presence(t Taken, a Act) (bool, error) {
	if h.Passkeys == nil {
		return false, ErrPresence
	}
	if len(h.Passkeys.ForDevice(t.DeviceID)) == 0 {
		return false, ErrNoPasskey
	}
	if a.Presence == nil {
		return false, ErrPresence
	}
	pk, ok := h.Passkeys.Find(t.DeviceID, a.Presence.CredID)
	if !ok {
		return false, ErrUnknownKey
	}
	ch, err := a.Challenge()
	if err != nil {
		return false, ErrPasskeyFormat
	}
	counter, uv, err := h.RP.Verify(pk, *a.Presence, ch)
	if err != nil {
		return false, err
	}
	if err := h.Passkeys.SetCounter(t.DeviceID, pk.CredID, counter); err != nil {
		return false, err
	}
	return uv, nil
}

// regChallenge is the challenge the new passkey's attestation must carry:
// the act's own (RegChallenge), or, for a pair act whose passkey the page
// made before the helper existed (Prereg), HelperPreregChallenge of the
// act's device and the page's nonce and time, made at most PreregMaxAge
// before now and not after it (two minutes of clock difference allowed).
func regChallenge(t Taken, a Act, now time.Time) ([]byte, error) {
	if t.Prereg == nil {
		return a.RegChallenge()
	}
	at := time.Unix(t.Prereg.Unix, 0)
	if at.Before(now.Add(-PreregMaxAge)) || at.After(now.Add(2*time.Minute)) {
		return nil, ErrPasskeyFormat
	}
	nonce, err := base64.StdEncoding.DecodeString(t.Prereg.Nonce)
	if err != nil {
		return nil, err
	}
	dev, err := base64.StdEncoding.DecodeString(a.DevicePub)
	if err != nil {
		return nil, err
	}
	return crypto.HelperPreregChallenge(dev, nonce, t.Prereg.Unix), nil
}

// register keeps a new passkey for the device: its first only with the
// pairing code opened for that device (pair), another only with an
// existing passkey (passkey_add, checked by authorize). Every owner is
// told, with the passkey's short name, which the console also shows.
func (h *Host) register(t Taken, a Act, now time.Time) error {
	if h.Passkeys == nil || h.Pairs == nil {
		return ErrPresence
	}
	ch, err := regChallenge(t, a, now)
	if err != nil {
		return ErrPasskeyFormat
	}
	pk, err := h.RP.Register(*t.Passkey, t.DeviceID, ch, now.Unix())
	if err != nil {
		return err // checked before the code: a malformed one spends no try
	}
	if t.Command == CmdPair {
		if len(h.Passkeys.ForDevice(t.DeviceID)) > 0 {
			return ErrPaired
		}
		if err := h.Pairs.Try(t.DeviceID, t.Code, pk.CredID, now); err != nil {
			return err
		}
	}
	if err := h.Passkeys.Add(pk); err != nil {
		return err
	}
	e := h.event(EvRegistered, t.Device, "", now)
	e.Passkey, e.Paired = PasskeyName(pk), t.Command == CmdPair
	h.notice(e)
	return nil
}

// revoke unpins the device a revoke names, stored for good before the gate
// lets go of it (SaveOwners); its passkeys and its sessions go with it, the
// channel key is changed once the answer is out (afterReply), and every
// owner is told.
func (h *Host) revoke(t Taken, now time.Time) error {
	if h.SaveOwners == nil {
		return errors.New("revoking is not available on this helper")
	}
	pub, err := ParseID(t.Target)
	if err != nil {
		return err
	}
	agentsEnded, err := h.Gate.Revoke(pub, h.SaveOwners)
	if err != nil {
		return err
	}
	// The allow that device gave ends with it: its agents' session too,
	// and every owner is told.
	if agentsEnded {
		h.endAgentsSession(now)
		h.notice(h.event(EvAgentsOff, t.Device, "", now))
	}
	goneID, gone := ID(pub), Fingerprint(pub)
	if h.Passkeys != nil {
		_, _ = h.Passkeys.Remove(goneID)
	}
	// The book no longer waits for it to be told anything.
	h.book().Forget(goneID)
	label := h.label(gone)
	h.mu.Lock()
	h.rekey = true
	for id, s := range h.ctl.sessions {
		if s.device == goneID {
			delete(h.ctl.sessions, id)
		}
	}
	endsControl := h.ctl.live && h.ctl.by == gone
	h.mu.Unlock()
	if endsControl {
		h.endSession(EvEnded, "(its device was removed)", now)
	}
	e := h.event(EvRevoked, t.Device, "", now)
	e.Target, e.TargetLabel = gone, label
	h.notice(e)
	return nil
}

// beginSession opens a control session for a passkey-approved start: a
// fresh key for it, wrapped for the page's session key. Every owner is
// told, and the banner goes up. A device starts at most startsPerHour an
// hour.
func (h *Host) beginSession(t Taken, uv bool, now time.Time) (*SessionOpen, error) {
	peer, err := crypto.PeerPublicKey(t.SessionKey)
	if err != nil {
		return nil, ErrSessionKey
	}
	if !h.takeStart(t.Device, now) {
		return nil, ErrManyStarts
	}
	key, err := crypto.NewSessionKey()
	if err != nil {
		return nil, err
	}
	box, err := crypto.NewBox(key)
	if err != nil {
		return nil, err
	}
	eph, err := crypto.NewEphemeralKey()
	if err != nil {
		return nil, err
	}
	shared, err := eph.ECDH(peer)
	if err != nil {
		return nil, ErrSessionKey
	}
	exHex, exID, err := crypto.NewExID()
	if err != nil {
		return nil, err
	}
	wrapped, err := crypto.WrapSessionKey(shared, exID, key)
	if err != nil {
		return nil, err
	}
	idb := make([]byte, 12)
	if _, err := rand.Read(idb); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(idb)
	s := &ctlSession{device: t.DeviceID, box: box, started: now, expires: now.Add(MaxSession)}
	h.mu.Lock()
	was := h.ctl.live
	if h.ctl.sessions == nil {
		h.ctl.sessions = map[string]*ctlSession{}
	}
	h.ctl.sessions[id] = s
	h.ctl.live, h.ctl.lastAct, h.ctl.by, h.ctl.byFor = true, now, t.Device, ""
	if !was {
		h.ctl.counts, h.ctl.since = map[string]int{}, now
	}
	h.mu.Unlock()
	h.syncBanner()
	how := "passkey"
	if uv {
		how = "passkey with PIN or biometrics"
	}
	h.log(Entry{Time: now, Note: "control session started from " + t.Device + " (" + how + ")"})
	// Every start is told, a start over a live session too: who is in
	// control has changed.
	h.notice(h.event(EvStarted, t.Device, "", now))
	return &SessionOpen{
		ID:      id,
		Eph:     base64.StdEncoding.EncodeToString(eph.PublicKey().Bytes()),
		ExID:    exHex,
		Wrap:    base64.StdEncoding.EncodeToString(wrapped),
		Expires: s.expires.Unix(),
	}, nil
}

// takeStart counts a start for device in the last hour, refusing past the
// bound.
func (h *Host) takeStart(device string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctl.starts == nil {
		h.ctl.starts = map[string][]time.Time{}
	}
	keep := h.ctl.starts[device][:0]
	for _, s := range h.ctl.starts[device] {
		if now.Sub(s) < time.Hour {
			keep = append(keep, s)
		}
	}
	if len(keep) >= startsPerHour {
		h.ctl.starts[device] = keep
		return false
	}
	h.ctl.starts[device] = append(keep, now)
	return true
}

// touchSession notes an act on the machine. An owner's came in its session
// (authorize saw to that); an agent's first starts a control session under
// the owner's allow, counted against the device's starts, and every owner
// is told. The banner says who acts.
func (h *Host) touchSession(t Taken, now time.Time) error {
	h.mu.Lock()
	starting := !h.ctl.live
	h.mu.Unlock()
	if starting && !h.takeStart(t.Device, now) {
		return ErrManyStarts
	}
	h.mu.Lock()
	h.ctl.live, h.ctl.lastAct, h.ctl.by, h.ctl.byFor = true, now, t.Device, t.Actor
	if starting {
		h.ctl.counts, h.ctl.since = map[string]int{}, now
	}
	h.mu.Unlock()
	h.syncBanner()
	if starting {
		h.notice(h.event(EvStarted, t.Device, t.Actor, now))
	}
	return nil
}

// endSession ends the live control session and every page session in it,
// takes the banner down, logs what was done (how: why it ended), and tells
// every owner (kind: ended, or stopped from the computer).
func (h *Host) endSession(kind, how string, now time.Time) {
	h.mu.Lock()
	if !h.ctl.live {
		h.mu.Unlock()
		return
	}
	c, since, by, byFor := h.ctl.counts, h.ctl.since, h.ctl.by, h.ctl.byFor
	h.ctl.live, h.ctl.by, h.ctl.byFor, h.ctl.counts, h.ctl.sessions = false, "", "", nil, nil
	h.mu.Unlock()
	h.syncBanner()
	h.log(Entry{Time: now, Note: fmt.Sprintf("control session ended %s: %d frame, %d pointer, %d key, %d text acts", how, c[CmdFrame], c[CmdPointer], c[CmdKey], c[CmdText])})
	e := h.event(kind, by, byFor, now)
	e.Minutes = max(1, int((now.Sub(since)+30*time.Second)/time.Minute))
	h.notice(e)
}

// StopLocal is the banner's Stop: the person at the computer ends the
// session. It needs no signature, as it can only end; it is logged and
// every owner is told.
//
// It stops agents too: the person at the computer has said no, and an
// allowed agent's next act would otherwise start control again.
//
// It goes through the act queue, so it runs between acts, never inside
// one: an act already past the gate finishes first, then Stop ends what it
// started; acts after it find agents off and no session.
func (h *Host) StopLocal() {
	if h.acts == nil { // not serving (tests): nothing runs alongside
		h.stopLocal()
		return
	}
	done := make(chan struct{})
	select {
	case h.acts <- queued{stop: done}:
	case <-time.After(5 * time.Second):
		// A rare failsafe: the queue is stuck (an act's Exec hung), so Stop
		// runs now, alongside that running Handle, rather than not at all.
		// In that case only, the act in flight may still finish after it.
		h.stopLocal()
		return
	}
	select {
	case <-done:
	case <-time.After(15 * time.Second):
	}
}

func (h *Host) stopLocal() {
	now := h.now()
	agents := h.Gate.EndAgents() // first: no agent act starts control again in between
	h.endSession(EvStopped, "on the computer itself (the banner's Stop)", now)
	if agents {
		h.notice(h.event(EvAgentsOff, "", "", now))
	}
}

// endAgentsSession ends the control session an agent is in, when agents
// are stopped.
func (h *Host) endAgentsSession(now time.Time) {
	h.mu.Lock()
	agents := h.ctl.live && h.ctl.byFor != ""
	h.mu.Unlock()
	if agents {
		h.endSession(EvEnded, "(agents were stopped)", now)
	}
}

// syncBanner brings the banner to what the session state says. Calls are
// ordered by bannerMu and each reads the state afresh, so the last one
// always leaves the banner as the state is.
func (h *Host) syncBanner() {
	if h.Banner == nil {
		return
	}
	h.bannerMu.Lock()
	defer h.bannerMu.Unlock()
	h.mu.Lock()
	want := ""
	if h.ctl.live {
		want = bannerText(named(h.ctl.by, h.label(h.ctl.by)), h.ctl.byFor)
	}
	h.mu.Unlock()
	if want == h.bannerShown {
		return
	}
	if want == "" {
		h.Banner.Hide()
	} else {
		h.Banner.Show(want)
	}
	h.bannerShown = want
}

// Expire ends what has run out by itself: an idle control session, one
// past MaxSession, and an agent allow past its end; and logs the refusals
// counted in the last window. Owners are told of each end.
func (h *Host) Expire() {
	now := h.now()
	h.mu.Lock()
	idle := h.ctl.live && now.Sub(h.ctl.lastAct) > IdleEnd
	old := false
	for _, s := range h.ctl.sessions {
		if !now.Before(s.expires) {
			old = true
		}
	}
	h.mu.Unlock()
	switch {
	case idle:
		h.endSession(EvEnded, "(no activity for "+IdleEnd.String()+")", now)
	case old:
		h.endSession(EvEnded, "(it had run for "+MaxSession.String()+"; start it again to go on)", now)
	}
	if h.Gate.ExpireAgents(now) {
		h.notice(h.event(EvAgentsExpired, "", "", now))
	}
	h.flushRefusals(now, false)
}

// refused logs a refusal: the first for each reason in a window, the rest
// counted and logged as one line when the window ends, so a flood of bad
// acts cannot fill the log.
func (h *Host) refused(e Entry) { h.tally(e, e.Err.Error()) }

// tally logs e the first time its reason is seen in a window, and counts
// the rest: refusals, and acts that changed nothing (hello, an agent_end
// with agents off), which anyone holding a device key can send at will.
func (h *Host) tally(e Entry, reason string) {
	h.flushRefusals(e.Time, false)
	h.mu.Lock()
	if h.ctl.refusals == nil {
		h.ctl.refusals, h.ctl.refusalFrom = map[string]int{}, e.Time
	}
	_, seen := h.ctl.refusals[reason]
	if seen {
		h.ctl.refusals[reason]++
	} else {
		h.ctl.refusals[reason] = 0
	}
	h.mu.Unlock()
	if !seen {
		h.log(e)
	}
}

// flushRefusals logs the refusals counted, when the window is over (or
// now, with force).
func (h *Host) flushRefusals(now time.Time, force bool) {
	h.mu.Lock()
	if h.ctl.refusals == nil || (!force && now.Sub(h.ctl.refusalFrom) < refusalWindow) {
		h.mu.Unlock()
		return
	}
	counts, from := h.ctl.refusals, h.ctl.refusalFrom
	h.ctl.refusals = nil
	h.mu.Unlock()
	var parts []string
	total := 0
	for reason, n := range counts {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d: %s", n, reason))
			total += n
		}
	}
	if total == 0 {
		return
	}
	sort.Strings(parts)
	h.log(Entry{Time: now, Note: fmt.Sprintf("%d more acts, refused or changing nothing, since %s (%s)", total, from.UTC().Format(time.RFC3339), strings.Join(parts, "; "))})
}

// notice keeps an event for every owner, logs it, and tells whoever is on
// the channel now.
func (h *Host) notice(e Event) {
	b := h.book()
	n := b.AddEvent(e)
	h.log(Entry{Time: time.Unix(e.Unix, 0), Note: n.Text})
	_ = h.send(noticeReply(b.ID(), n), "")
}

func noticeReply(book string, n Notice) Reply {
	return Reply{Notice: n.Text, Event: n.Event, Book: book, Seq: n.Seq, NoticeUnix: n.Unix}
}

// Notice is notice for the service: available, stopped.
func (h *Host) Notice(kind string) { h.notice(h.event(kind, "", "", h.now())) }

// tellUntold sends a device the notices it has not had, counting each as
// told only once it was written to the relay.
func (h *Host) tellUntold(device string) {
	b := h.book()
	for _, n := range b.Untold(device) {
		if h.send(noticeReply(b.ID(), n), "") != nil {
			return
		}
		b.Told(device, n.Seq)
	}
}

// afterReply changes the channel key once a revoke's answer and notice
// are out under the old one: a device unpinned stops reading what the
// helper sends; owners still pinned get the new key at their next
// handshake.
func (h *Host) afterReply() {
	h.mu.Lock()
	rekey := h.rekey
	h.mu.Unlock()
	if !rekey {
		return
	}
	if err := h.newChannelKey(); err != nil {
		h.log(Entry{Note: "could not change the channel key after a revoke: " + err.Error()})
	}
}

func who(device, actor string) string {
	if actor != "" {
		return actor + " (allowed on " + device + ")"
	}
	return device
}
