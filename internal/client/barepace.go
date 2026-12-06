// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"sync"
	"time"

	"reminal/internal/protocol"
)

// bareReadPace is how often a bare read-only request (protocol.ReadOnlyRequest
// with no Data: a list, a status) of one type is answered. Such a request
// carries no session key, so anyone who can reach the session can send one;
// each answer costs the host (host_info samples the machine, changelog asks
// the release feed) and goes to every viewer. Every bare request of a type
// is the same request, and its answer reaches every viewer, so the ones that
// come within the pace are answered together, once, when it ends.
const bareReadPace = time.Second

// barePacer paces bare read-only requests per type. The zero value is ready.
type barePacer struct {
	mu      sync.Mutex
	last    map[protocol.MessageType]time.Time
	waiting map[protocol.MessageType]bool
}

// take reports whether a bare request of type t is answered now. If not,
// later answers it once the pace is over, for it and any others that come
// meanwhile.
func (p *barePacer) take(t protocol.MessageType, later func()) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last == nil {
		p.last = map[protocol.MessageType]time.Time{}
		p.waiting = map[protocol.MessageType]bool{}
	}
	if p.waiting[t] {
		return false
	}
	since := time.Since(p.last[t])
	if since >= bareReadPace {
		p.last[t] = time.Now()
		return true
	}
	p.waiting[t] = true
	time.AfterFunc(bareReadPace-since, func() {
		p.mu.Lock()
		p.waiting[t] = false
		p.last[t] = time.Now()
		p.mu.Unlock()
		later()
	})
	return false
}
