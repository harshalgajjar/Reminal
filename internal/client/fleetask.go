// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/ed25519"
	"encoding/base64"
	"slices"
	"sync"
	"time"

	"reminal/internal/config"
	"reminal/internal/protocol"
)

// fleetAskFresh is how long a machine's plain listing answers the listings
// after it. Back-to-back calls (an agent listing, then reading, then listing
// again; several agents on one device doing so at once) then cost the
// machine one query, not one each, and a call made while a query is still
// out joins it rather than asking again.
const fleetAskFresh = 3 * time.Second

// fleetAsk is one directory query of one machine: done closes when it has
// answered or failed.
type fleetAsk struct {
	done chan struct{}
	resp protocol.DirResponse
	err  error
	at   time.Time // when done closed
}

// answer is the reply, its session list a copy: one ask answers many
// listings, and none of them may change what the others read.
func (a *fleetAsk) answer() protocol.DirResponse {
	r := a.resp
	r.Sessions = slices.Clone(a.resp.Sessions)
	return r
}

var fleetAsks = struct {
	sync.Mutex
	by map[string]*fleetAsk
}{by: map[string]*fleetAsk{}}

// askFleetMachine asks machine pub for its listing (search: its sessions
// matching it). A plain listing is shared: one still out is joined, and one
// that answered within fleetAskFresh is the answer. A search is always
// asked afresh: its answer is that pattern's alone.
func askFleetMachine(pub ed25519.PublicKey, search string) *fleetAsk {
	run := func(a *fleetAsk) {
		a.resp, a.err = queryDirectory(pub, DirectoryTimeout, dirQueryReq{Pattern: search})
		a.at = time.Now()
		close(a.done)
	}
	if search != "" {
		a := &fleetAsk{done: make(chan struct{})}
		go run(a)
		return a
	}
	// The relay is part of the key: the same machine reached through another
	// relay is another query.
	key := config.RelayWS() + " " + base64.RawURLEncoding.EncodeToString(pub)
	fleetAsks.Lock()
	defer fleetAsks.Unlock()
	if a := fleetAsks.by[key]; a != nil {
		select {
		case <-a.done:
			if time.Since(a.at) < fleetAskFresh {
				return a
			}
		default:
			return a // still out: joined
		}
	}
	a := &fleetAsk{done: make(chan struct{})}
	fleetAsks.by[key] = a
	go run(a)
	return a
}
