// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

// Typed input across a hot restart.
//
// A viewer numbers what is typed and keeps each piece until the machine
// acknowledges it (termchannel.go). Across a lost socket within one process
// that is exactly once: the new stream is linked to the old count and the
// unacked pieces go again; what was typed is dropped by its number. A hot
// restart used to end that: the next process had no counts and stream
// numbers from 1 again, so the viewer could not tell a piece typed and not
// yet acked from one never typed, and sent none of them again. They were said
// undelivered, and the line reached the shell with keys missing.
//
// So the process hands its input over with the session:
//   - handOverTermInput, as the restart begins: from then on this process
//     types and acknowledges no numbered input (a piece it reads later is
//     kept by its viewer and sent to the next process), and what it has
//     typed so far is written into the next process's environment;
//   - takeTermInput, in the next process: the counts, the streams those
//     counts are on (their tab tags and whether they typed), the next stream
//     number, so no number is issued twice, and the tag of the process it
//     carries on from (termFrom).
//
// The next process has a tag of its own and says the ones it carries on from
// with it. A viewer that knew one of those goes on with its count: it links
// its new stream to the old count and sends the unacked pieces again, under
// the new session key (termRekey in the page). A page from before this sees a
// new tag and takes it as another process, as it always has, so what it held
// is said undelivered, never sent where it cannot be read. The session key is
// never carried. Streams carried are only for linking and counting: a frame
// on one cannot open under the new key.

import (
	"encoding/base64"
	"encoding/json"
	"sort"
	"time"
)

// envResumeTerm carries the typed-input state (termCarry, JSON, base64).
const envResumeTerm = "REMINAL_RESUME_TERM"

const (
	// termCarryMax bounds how many counts are carried: the most recently used.
	termCarryMax = 256
	// termCarryLinks bounds the streams carried per count besides its own:
	// the newest. Every reconnect of a tab links one more, and only the
	// newest is ever named by its viewer again.
	termCarryLinks = 4
	// termHandOverWait is how long a hand-over waits for the piece being
	// typed to be in (handOverTermInput): past it, the piece counts as typed.
	termHandOverWait = time.Second
	// termCarryBytes bounds the variable as written, well under what one
	// environment string may hold (Windows: 32767 characters): past it, the
	// counts least recently used are left out until it fits.
	termCarryBytes = 16 << 10
	// termCarryTag bounds a tab tag carried; a longer one is not carried, and
	// its stream cannot be linked to (the page says its keys undelivered).
	termCarryTag = 64
	// termFromMax bounds the tags a process says it carries on from.
	termFromMax = 4
)

type termCarry struct {
	Epoch string   `json:"e"`
	From  []string `json:"f,omitempty"`
	Next  uint32   `json:"next"`
	// Counts, the most recently used first.
	Counts  []termCarryCount  `json:"counts,omitempty"`
	Root    map[uint32]uint32 `json:"root,omitempty"`
	Streams []termCarryStream `json:"streams,omitempty"`
}

type termCarryCount struct {
	S uint32 `json:"s"`
	N uint64 `json:"n"`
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
	a.termIn.handedOver = true // the typist starts no write from here
	// A write under way is waited for, a moment: a program not reading its
	// input can hold it for good.
	if w := a.termIn.writing; w != nil {
		a.termIn.mu.Unlock()
		select {
		case <-w.done:
		case <-time.After(termHandOverWait):
		}
		a.termIn.mu.Lock()
	}
	// What is in the terminal, never only taken: a piece still waiting for
	// the typist is not typed here any more, and the next process types it
	// from its viewer's copy (termtypist.go). A piece still being written
	// counts as typed: it is going into the same terminal the next process
	// takes, and sent again it would be typed twice (a second Enter runs a
	// command twice). Only a write the restart itself cuts short can lose
	// the rest of that one piece; the person sees it.
	counts := make([]termCarryCount, 0, len(a.termIn.last))
	for s := range a.termIn.last {
		n := a.termIn.typed[s]
		if w := a.termIn.writing; w != nil && w.count == s && w.n > n {
			n = w.n
		}
		counts = append(counts, termCarryCount{S: s, N: n})
	}
	used := a.termIn.used
	sort.Slice(counts, func(i, j int) bool {
		if used[counts[i].S] != used[counts[j].S] {
			return used[counts[i].S] > used[counts[j].S]
		}
		return counts[i].S > counts[j].S
	})
	// Each count's links, the newest (highest stream) first.
	links := map[uint32][]uint32{}
	for s, r := range a.termIn.root {
		links[r] = append(links[r], s)
	}
	a.termIn.mu.Unlock()
	for r := range links {
		ls := links[r]
		sort.Slice(ls, func(i, j int) bool { return ls[i] > ls[j] })
		if len(ls) > termCarryLinks {
			links[r] = ls[:termCarryLinks]
		}
	}

	a.seal.mu.Lock()
	next := a.seal.nextStream
	streams := make(map[uint32]termCarryStream, len(a.seal.streams))
	for id, u := range a.seal.streams {
		v := u.viewer
		if len(v) > termCarryTag {
			v = ""
		}
		streams[id] = termCarryStream{ID: id, Viewer: v, Typed: u.typed, WantAck: u.wantAck}
	}
	a.seal.mu.Unlock()

	// The most counts that fit, the least recently used left out first.
	from := append([]string{termEpoch}, termFrom...)
	if len(from) > termFromMax+1 {
		from = from[:termFromMax+1]
	}
	if len(counts) > termCarryMax {
		counts = counts[:termCarryMax]
	}
	for n := len(counts); ; n = n * 3 / 4 {
		c := termCarry{Epoch: from[0], From: from[1:], Next: next, Counts: counts[:n], Root: map[uint32]uint32{}}
		for _, k := range c.Counts {
			if s, ok := streams[k.S]; ok {
				c.Streams = append(c.Streams, s)
			}
			for _, l := range links[k.S] {
				c.Root[l] = k.S
				if s, ok := streams[l]; ok {
					c.Streams = append(c.Streams, s)
				}
			}
		}
		b, err := json.Marshal(c)
		if err != nil {
			return nil
		}
		env := envResumeTerm + "=" + base64.RawStdEncoding.EncodeToString(b)
		if len(env) <= termCarryBytes || n == 0 {
			return []string{env}
		}
	}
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
// as from a build before this): its tag and the ones it carried on from
// become this process's termFrom, and its counts and streams this agent's.
// Called before the agent serves anything.
func (a *Agent) takeTermInput(env string) {
	if env == "" {
		return
	}
	b, err := base64.RawStdEncoding.DecodeString(env)
	if err != nil {
		return
	}
	var c termCarry
	if json.Unmarshal(b, &c) != nil || c.Epoch == "" || c.Epoch == termEpoch {
		return
	}
	from := append([]string{c.Epoch}, c.From...)
	if len(from) > termFromMax {
		from = from[:termFromMax]
	}
	termFrom = from
	a.termIn.mu.Lock()
	a.termIn.last, a.termIn.root, a.termIn.used = map[uint32]uint64{}, map[uint32]uint32{}, map[uint32]uint64{}
	a.termIn.typed = map[uint32]uint64{}
	// The oldest first, so the most recently used keeps the newest tick.
	for i := len(c.Counts) - 1; i >= 0; i-- {
		a.termIn.tick++
		a.termIn.last[c.Counts[i].S] = c.Counts[i].N
		a.termIn.typed[c.Counts[i].S] = c.Counts[i].N
		a.termIn.used[c.Counts[i].S] = a.termIn.tick
	}
	for s, r := range c.Root {
		if _, ok := a.termIn.last[r]; ok {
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
