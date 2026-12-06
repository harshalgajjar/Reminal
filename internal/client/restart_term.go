// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

// Typed input across a hot restart.
//
// A viewer numbers what is typed and keeps each piece until the machine
// acknowledges it (termchannel.go). Across a lost socket within one process
// that is exactly once: the new stream is linked to the old count and the
// unacked pieces go again; what was typed is dropped by its number. A hot
// restart used to end that: the next process had a new tag (termEpoch), no
// counts and stream numbers from 1 again, so the viewer could not tell a
// piece typed and not yet acked from one never typed, and sent none of them
// again. They were said undelivered, and the line reached the shell with
// keys missing.
//
// So the process hands its input over with the session:
//   - handOverTermInput, as the restart begins: from then on this process
//     types and acknowledges no numbered input (a piece it reads later is
//     kept by its viewer and sent to the next process), and what it has
//     typed so far is written into the next process's environment;
//   - takeTermInput, in the next process: the same tag, the counts, the
//     streams those counts are on (their tab tags and whether they typed),
//     and the next stream number, so no number is issued twice.
//
// With the same tag the viewer takes the next process as the same one for
// input: it links its new stream to the old count and sends the unacked
// pieces again, under the new session key (termRekey in the page). The
// session key itself is never carried. Streams carried are only for linking
// and counting: a frame on one cannot open under the new key.

import (
	"encoding/base64"
	"encoding/json"
	"sort"
)

// envResumeTerm carries the typed-input state (termCarry, JSON, base64).
const envResumeTerm = "REMINAL_RESUME_TERM"

// termCarryMax bounds how many counts are carried: the most recently used.
// It keeps the variable well under an environment string's size limit.
const termCarryMax = 256

type termCarry struct {
	Epoch   string            `json:"e"`
	Next    uint32            `json:"next"`
	Last    map[uint32]uint64 `json:"last,omitempty"`
	Root    map[uint32]uint32 `json:"root,omitempty"`
	Streams []termCarryStream `json:"streams,omitempty"`
}

type termCarryStream struct {
	ID      uint32 `json:"id"`
	Viewer  string `json:"v,omitempty"`
	Typed   bool   `json:"t,omitempty"`
	WantAck bool   `json:"a,omitempty"`
}

// handOverTermInput stops typing numbered input in this process and returns
// the environment entry that carries what it typed to the next one. Undone
// by resumeTermInput when the restart does not happen.
func (a *Agent) handOverTermInput() []string {
	a.termIn.mu.Lock()
	a.termIn.handedOver = true
	c := termCarry{Epoch: termEpoch, Last: map[uint32]uint64{}, Root: map[uint32]uint32{}}
	counts := make([]uint32, 0, len(a.termIn.last))
	for s := range a.termIn.last {
		counts = append(counts, s)
	}
	sort.Slice(counts, func(i, j int) bool { return a.termIn.used[counts[i]] > a.termIn.used[counts[j]] })
	if len(counts) > termCarryMax {
		counts = counts[:termCarryMax]
	}
	keep := map[uint32]bool{}
	for _, s := range counts {
		c.Last[s] = a.termIn.last[s]
		keep[s] = true
	}
	for s, r := range a.termIn.root {
		if keep[r] {
			c.Root[s] = r
		}
	}
	a.termIn.mu.Unlock()

	a.seal.mu.Lock()
	c.Next = a.seal.nextStream
	for id, u := range a.seal.streams {
		if _, linked := c.Root[id]; keep[id] || linked {
			c.Streams = append(c.Streams, termCarryStream{ID: id, Viewer: u.viewer, Typed: u.typed, WantAck: u.wantAck})
		}
	}
	a.seal.mu.Unlock()
	sort.Slice(c.Streams, func(i, j int) bool { return c.Streams[i].ID < c.Streams[j].ID })

	b, err := json.Marshal(c)
	if err != nil {
		return nil
	}
	return []string{envResumeTerm + "=" + base64.RawStdEncoding.EncodeToString(b)}
}

// resumeTermInput undoes handOverTermInput: the restart did not happen, and
// this process goes on typing. What was read meanwhile was neither typed
// nor acknowledged: its viewer still has it, and the next piece's gap asks
// for it (askTermGap).
func (a *Agent) resumeTermInput() {
	a.termIn.mu.Lock()
	a.termIn.handedOver = false
	a.termIn.mu.Unlock()
}

// takeTermInput reads what the process before handed over (empty: nothing,
// as from a build before this): its tag becomes this process's, and its
// counts and streams this agent's. Called before the agent serves anything.
func (a *Agent) takeTermInput(env string) {
	if env == "" {
		return
	}
	b, err := base64.RawStdEncoding.DecodeString(env)
	if err != nil {
		return
	}
	var c termCarry
	if json.Unmarshal(b, &c) != nil || c.Epoch == "" {
		return
	}
	termEpoch = c.Epoch
	a.termIn.mu.Lock()
	a.termIn.last, a.termIn.root, a.termIn.used = map[uint32]uint64{}, map[uint32]uint32{}, map[uint32]uint64{}
	for s, n := range c.Last {
		a.termIn.tick++
		a.termIn.last[s] = n
		a.termIn.used[s] = a.termIn.tick
	}
	for s, r := range c.Root {
		if _, ok := c.Last[r]; ok {
			a.termIn.root[s] = r
		}
	}
	a.termIn.mu.Unlock()
	a.seal.mu.Lock()
	if c.Next > a.seal.nextStream {
		a.seal.nextStream = c.Next
	}
	a.seal.carried = c.Streams
	a.seal.mu.Unlock()
}

// takeCarriedStreams puts the streams handed over into the stream table, as
// frameKeys makes it.
func (a *Agent) takeCarriedStreams() {
	a.seal.mu.Lock()
	defer a.seal.mu.Unlock()
	for _, s := range a.seal.carried {
		if s.ID == 0 || s.ID > a.seal.nextStream {
			continue
		}
		a.seal.tick++
		a.seal.streams[s.ID] = &streamUse{used: a.seal.tick, viewer: s.Viewer, typed: s.Typed, wantAck: s.WantAck, carried: true}
	}
	a.seal.carried = nil
}
