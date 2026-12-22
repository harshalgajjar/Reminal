// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

// A machine behind a network STUN cannot open a way through (a container's,
// say) gives its sessions no direct (WebRTC) channel: every key and screen
// goes over the relay. TURN relays the (still DTLS-sealed) channel for such
// peers. Whatever runs the machine may hold a TURN key the machine does not:
// it mints short-lived credentials (minutes) and hands them to the session
// over its control socket (turnICECtl), and the session offers them to the
// viewer in its sealed offer, as with any ICE servers (iceConfig). Held in
// memory only, never written to disk or put in the environment; past their
// time, not used. With nothing handed, nothing changes.

// turnICECtl hands a session TURN servers: "turn-ice <json>", the json a
// turnICEPush.
const turnICECtl = "turn-ice"

// turnICEMaxAhead is how far ahead handed credentials may say they expire:
// they are minutes long; one said to last longer is refused.
const turnICEMaxAhead = 15 * time.Minute

// turnICEMargin: credentials this close to their end are no longer offered,
// so a connection is never made with ones that lapse during its setup.
const turnICEMargin = 15 * time.Second

// turnICEPush is what a session is handed: the servers and when they
// expire (unix ms).
type turnICEPush struct {
	ICE     []iceServerJSON `json:"ice"`
	Expires int64           `json:"expires"`
}

// parseTurnICE reads and checks a push: servers of the ICE kinds only
// (stun:, turn:, turns:), eight at most, with short names, expiring in the
// future and within turnICEMaxAhead.
func parseTurnICE(raw []byte, now time.Time) (turnICEPush, error) {
	var p turnICEPush
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, errors.New("not the ICE servers' form")
	}
	exp := time.UnixMilli(p.Expires)
	if !exp.After(now) || exp.After(now.Add(turnICEMaxAhead)) {
		return p, errors.New("ICE servers expired, or said to last too long")
	}
	n := 0
	for _, s := range p.ICE {
		if len(s.Username) > 256 || len(s.Credential) > 256 {
			return p, errors.New("an ICE server's credential is too long")
		}
		for _, u := range s.URLs {
			n++
			if len(u) > 256 || !(strings.HasPrefix(u, "stun:") || strings.HasPrefix(u, "turn:") || strings.HasPrefix(u, "turns:")) {
				return p, errors.New("not an ICE server's address")
			}
		}
	}
	if n == 0 || n > 8 {
		return p, errors.New("no ICE servers, or too many")
	}
	return p, nil
}

// turnICE is this session's TURN servers, as last handed to it.
var turnICE struct {
	sync.Mutex
	push turnICEPush
}

// setTurnICE takes a push (turnICECtl).
func setTurnICE(raw string) error {
	p, err := parseTurnICE([]byte(raw), time.Now())
	if err != nil {
		return err
	}
	turnICE.Lock()
	turnICE.push = p
	turnICE.Unlock()
	return nil
}

// turnICENow is the pushed servers still good for a new connection, or nil.
func turnICENow() []iceServerJSON {
	turnICE.Lock()
	defer turnICE.Unlock()
	if len(turnICE.push.ICE) == 0 || !time.UnixMilli(turnICE.push.Expires).After(time.Now().Add(turnICEMargin)) {
		return nil
	}
	return append([]iceServerJSON(nil), turnICE.push.ICE...)
}
