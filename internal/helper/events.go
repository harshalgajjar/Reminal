// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"fmt"
	"time"
)

// What every owner is told, as an event an owner's page can render in its
// own words, and as the text a terminal (or the log) shows. All the words
// are here.

// Event kinds.
const (
	EvStarted       = "started"        // a control session started
	EvEnded         = "ended"          // it ended (end, idle, its cap)
	EvStopped       = "stopped"        // the person at the computer ended it (the banner's Stop)
	EvAgentsOn      = "agents_on"      // an owner allowed agents until Until
	EvAgentsOff     = "agents_off"     // an owner stopped agents
	EvAgentsExpired = "agents_expired" // the time allowed ran out
	EvRevoked       = "revoked"        // an owner device was unpinned
	EvRegistered    = "registered"     // a passkey was added for a device
	EvAvailable     = "available"      // the helper started
	EvHelperStopped = "helper_stopped" // the service was stopped on the computer
	EvFolded        = "folded"         // older notices folded into one (the book's bound)
)

// Event is one notice, structured. Device is the acting device's
// fingerprint, Label its label when it has one; Agent the agent acted
// for, if any.
type Event struct {
	Kind        string `json:"kind"`
	Computer    string `json:"computer"`
	Device      string `json:"device,omitempty"`
	Label       string `json:"label,omitempty"`
	Agent       string `json:"agent,omitempty"`
	Minutes     int    `json:"minutes,omitempty"`      // ended, stopped: the session's length
	Until       int64  `json:"until,omitempty"`        // agents_on: unix
	Passkey     string `json:"passkey,omitempty"`      // registered: its pk_ name
	Paired      bool   `json:"paired,omitempty"`       // registered: with the code from the computer (else an existing passkey)
	Target      string `json:"target,omitempty"`       // revoked: the device unpinned
	TargetLabel string `json:"target_label,omitempty"` // and its label
	Folded      int    `json:"folded,omitempty"`       // folded: how many notices
	Kinds       string `json:"kinds,omitempty"`        // folded: how many of each kind ("3 started, 1 revoked")
	Since       int64  `json:"since,omitempty"`        // folded: the oldest one's time
	Unix        int64  `json:"unix"`
}

func named(fp, label string) string {
	if label != "" {
		return label
	}
	return fp
}

// Text is the event in words.
func (e Event) Text() string {
	who := named(e.Device, e.Label)
	if e.Agent != "" {
		who = e.Agent + " (allowed on " + who + ")"
	}
	at := time.Unix(e.Unix, 0).Format("15:04:05")
	switch e.Kind {
	case EvStarted:
		return fmt.Sprintf("Full control of %s started from %s", e.Computer, who)
	case EvEnded:
		return fmt.Sprintf("Full control of %s ended after %d min", e.Computer, e.Minutes)
	case EvStopped:
		return fmt.Sprintf("Full control of %s was stopped on the computer itself after %d min", e.Computer, e.Minutes)
	case EvAgentsOn:
		return fmt.Sprintf("Agents can use full control of %s until %s (allowed by %s)", e.Computer, time.Unix(e.Until, 0).Format("Jan 2 15:04"), who)
	case EvAgentsOff:
		if e.Device == "" {
			return fmt.Sprintf("Agents can no longer use full control of %s (stopped on the computer itself)", e.Computer)
		}
		return fmt.Sprintf("Agents can no longer use full control of %s (stopped by %s)", e.Computer, who)
	case EvAgentsExpired:
		return fmt.Sprintf("Agents can no longer use full control of %s: the time allowed ran out", e.Computer)
	case EvRevoked:
		return fmt.Sprintf("%s can no longer control %s (removed by %s)", named(e.Target, e.TargetLabel), e.Computer, who)
	case EvRegistered:
		how := "approved with an existing passkey"
		if e.Paired {
			how = "paired with the code from the computer"
		}
		return fmt.Sprintf("Passkey %s was added for %s to use full control of %s (%s)", e.Passkey, who, e.Computer, how)
	case EvAvailable:
		return fmt.Sprintf("Full control for %s is available (the helper started at %s)", e.Computer, at)
	case EvHelperStopped:
		return fmt.Sprintf("The helper on %s was stopped on that computer at %s; full control is off until it starts again", e.Computer, at)
	case EvFolded:
		return fmt.Sprintf("%d earlier notices for %s (%s) from %s to %s; the helper's log on that computer has each",
			e.Folded, e.Computer, e.Kinds, time.Unix(e.Since, 0).Format("Jan 2 15:04"), time.Unix(e.Unix, 0).Format("Jan 2 15:04"))
	}
	return e.Kind
}
