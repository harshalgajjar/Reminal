// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/ed25519"
	"fmt"
	"strings"
	"time"

	"reminal/internal/protocol"
	"reminal/internal/session"
)

// FleetMachine is one machine this device owns, plus the live sessions it
// reported. Local is served from the registry (no relay); remotes are a
// directory query. SearchHits on a session are filled only when CollectFleet
// was called with a pattern and that host knows how to search.
type FleetMachine struct {
	Key      ed25519.PublicKey
	ID       string
	ShortID  string
	Name     string
	Hostname string
	Local    bool
	Online   bool
	Error    string
	Sessions []protocol.DirSession
	// Battery is the machine's power state: fresh when it answered, otherwise
	// the last reading we ever saw with the time it was taken. Nil for a
	// machine with no battery, and for one we have never heard a reading from
	// — callers render nothing at all in that case.
	Battery *BatterySnapshot
	// NoAnswer: asked, and not answered within CollectFleetWithin's wait.
	// Not offline: it may yet answer (Error says so).
	NoAnswer bool
}

// CollectFleet lists every machine this device owns and the sessions on each.
// The machine we are sitting at is always included. search, when set, is
// forwarded to remote directory hosts (older hosts ignore it and still list).
// It waits for every machine's answer (each bounded by DirectoryTimeout).
func CollectFleet(search string) ([]FleetMachine, error) {
	return collectFleet(search, 0)
}

// FleetWait is how long CollectFleetWithin's callers wait on the remote
// machines. A machine that answers at all answers well inside it; one that
// has not by then is listed as not answering (FleetMachine.NoAnswer) rather
// than holding up the whole listing for DirectoryTimeout, or longer while
// it keeps saying busy. Its answer is still taken when it comes, and the
// next listing gets it (fleetAskFresh).
const FleetWait = 2 * time.Second

// CollectFleetWithin is CollectFleet that waits at most wait on the remote
// machines: this machine is listed at once, the remotes are asked together,
// and any that have not answered by then come back with NoAnswer set.
func CollectFleetWithin(search string, wait time.Duration) ([]FleetMachine, error) {
	return collectFleet(search, wait)
}

// collectFleet is CollectFleet (wait 0: wait for every machine) and
// CollectFleetWithin.
func collectFleet(search string, wait time.Duration) ([]FleetMachine, error) {
	machines, err := ListOwnedMachines()
	if err != nil {
		return nil, err
	}
	localKey, _ := MachinePub()
	var remote []OwnedMachine
	localOM := OwnedMachine{Key: localKey}
	for _, m := range machines {
		if localKey != nil && m.Key.Equal(localKey) {
			localOM = m
			continue
		}
		remote = append(remote, m)
	}

	asks := make([]*fleetAsk, len(remote))
	for i, m := range remote {
		asks[i] = askFleetMachine(m.Key, search)
	}

	var out []FleetMachine
	if localKey != nil {
		out = append(out, fleetFrom(localOM, LocalDirectory(), nil, true))
	}

	var expired <-chan time.Time
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		expired = t.C
	}
	timedOut := false
	for i, m := range remote {
		if !timedOut {
			select {
			case <-asks[i].done:
			case <-expired:
				timedOut = true
			}
		}
		select {
		case <-asks[i].done:
			out = append(out, fleetFrom(m, asks[i].answer(), asks[i].err, false))
		default:
			fm := fleetFrom(m, protocol.DirResponse{}, fmt.Errorf("no answer within %s; asked again by the next listing", wait), false)
			fm.NoAnswer = true
			out = append(out, fm)
		}
	}
	return out, nil
}

// LocalFleetMachine is this machine as CollectFleet lists it, read from the
// local registry alone: no machine is asked anything. ok is false when this
// device has no machine identity.
func LocalFleetMachine() (FleetMachine, bool) {
	localKey, _ := MachinePub()
	if localKey == nil {
		return FleetMachine{}, false
	}
	localOM := OwnedMachine{Key: localKey}
	if machines, err := ListOwnedMachines(); err == nil {
		for _, m := range machines {
			if m.Key.Equal(localKey) {
				localOM = m
				break
			}
		}
	}
	return fleetFrom(localOM, LocalDirectory(), nil, true), true
}

func fleetFrom(m OwnedMachine, resp protocol.DirResponse, err error, local bool) FleetMachine {
	fm := FleetMachine{
		Key:      m.Key,
		ID:       MachineID(m.Key),
		ShortID:  ShortMachineID(m.Key),
		Hostname: resp.Hostname,
		Local:    local,
		Online:   err == nil,
		Sessions: resp.Sessions,
	}
	fm.Battery = ObserveBattery(fm.ID, resp)
	if err != nil {
		fm.Error = err.Error()
		fm.Online = false
	}
	switch {
	case m.Name != "":
		fm.Name = m.Name
	case fm.Online && resp.Hostname != "":
		fm.Name = resp.Hostname
	default:
		fm.Name = fm.ShortID
	}
	return fm
}

// applyLocalSearchHits fills SearchHits on sessions whose local agent answers
// the control-socket search. A miss or a down socket leaves the session listed
// without hits — the directory reply must still arrive.
func applyLocalSearchHits(resp *protocol.DirResponse, pattern string) {
	if resp == nil || pattern == "" {
		return
	}
	all, err := session.ReadAllActive()
	if err != nil {
		return
	}
	pidByID := make(map[string]int, len(all))
	for _, a := range all {
		if a.IsPort() || a.PID <= 0 {
			continue
		}
		pidByID[a.ID] = a.PID
	}
	for i := range resp.Sessions {
		pid := pidByID[resp.Sessions[i].ID]
		if pid == 0 {
			if resp.Sessions[i].Asleep {
				// Asleep: its saved scrollback, searched without waking it.
				resp.Sessions[i].SearchHits = SearchSleeperTranscript(resp.Sessions[i].ID, pattern)
			}
			continue
		}
		hits, err := SearchAgentTranscript(pid, pattern)
		if err != nil || len(hits) == 0 {
			continue
		}
		resp.Sessions[i].SearchHits = hits
	}
}

// applyLocalTranscriptDump fills the named session's Transcript fields via
// the control socket. Unknown / port / failed dumps still leave the session
// listed; TranscriptOK is only set when the agent answered.
func applyLocalTranscriptDump(resp *protocol.DirResponse, sessionID string) {
	if resp == nil || sessionID == "" {
		return
	}
	all, err := session.ReadAllActive()
	if err != nil {
		return
	}
	var pid int
	for _, a := range all {
		if strings.EqualFold(a.ID, sessionID) {
			if a.IsPort() || a.PID <= 0 {
				return
			}
			pid = a.PID
			sessionID = a.ID
			break
		}
	}
	if pid == 0 {
		// Asleep: its saved scrollback, read without waking it.
		if text, truncated, ok := sleeperTranscript(strings.ToUpper(sessionID)); ok {
			for i := range resp.Sessions {
				if strings.EqualFold(resp.Sessions[i].ID, sessionID) {
					resp.Sessions[i].Transcript, resp.Sessions[i].TranscriptTruncated, resp.Sessions[i].TranscriptOK = text, truncated, true
				}
			}
		}
		return
	}
	text, truncated, err := ReadAgentTranscript(pid)
	if err != nil {
		return
	}
	for i := range resp.Sessions {
		if resp.Sessions[i].ID != sessionID {
			continue
		}
		resp.Sessions[i].Transcript = text
		resp.Sessions[i].TranscriptTruncated = truncated
		resp.Sessions[i].TranscriptOK = true
		return
	}
}

// ReadAgentTranscriptFromID dumps a local session by id via its control socket.
func ReadAgentTranscriptFromID(id string) (string, bool, error) {
	a, err := session.ReadActiveByID(id)
	if err != nil {
		if text, truncated, ok := sleeperTranscript(strings.ToUpper(id)); ok && session.IsAsleep(id) {
			return text, truncated, nil // asleep: what it saved
		}
		return "", false, err
	}
	if a.IsPort() {
		return "", false, fmt.Errorf("session %s is a port forward — no terminal transcript", a.ID)
	}
	return ReadAgentTranscript(a.PID)
}

// ReadRemoteTranscript asks an owned machine's directory host for one
// session's stripped scrollback. ok is false, with a *HostTooOldError, when
// the host listed the session but did not dump (an older reminal).
func ReadRemoteTranscript(machinePub ed25519.PublicKey, sessionID string) (text string, truncated, ok bool, err error) {
	resp, err := queryDirectory(machinePub, DirectoryTimeout, dirQueryReq{Transcript: sessionID})
	if err != nil {
		return "", false, false, err
	}
	for _, s := range resp.Sessions {
		if strings.EqualFold(s.ID, sessionID) {
			if !s.TranscriptOK {
				return "", false, false, hostTooOld("dump scrollback", resp)
			}
			return s.Transcript, s.TranscriptTruncated, true, nil
		}
	}
	return "", false, false, fmt.Errorf("session %s not found on that machine", sessionID)
}
