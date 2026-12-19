// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/sha256"
	"strings"
	"time"
)

// Which conversation a session's agent is in, by what reminal itself saw:
// the lines sent in that terminal (inputLine.sent), matched against what
// each conversation in the agent's own store says the person said there.
// Each line was sent in one terminal at one moment, so the conversation
// holding the newest of them is this session's, never a sibling's, however
// many run in one folder. Only what the agent's own resume reads is read
// (its store: a conversation's id, folder, start and the person's words),
// and read tolerantly, so a new version of the agent that adds to it
// changes nothing here.

// storedConv is a conversation as its agent's store keeps it.
type storedConv struct {
	ID    string
	Cwd   string
	Start time.Time
	Said  []storedSaid // what the person said in it, in order
}

// storedSaid is a message the person sent in a conversation, and when.
type storedSaid struct {
	At   time.Time
	Text string
}

// convStores: for an agent, its conversations in folder cwd written to at
// or after since (its store, read tolerantly). Each agent's is in its own
// file (convstore_<agent>.go), added by its init.
var convStores = map[string]func(cwd string, since time.Time) []storedConv{}

// convSaid: for an agent whose store keeps each conversation where it can be
// found by its id, whether conversation conv, in folder cwd, has anything
// the person said in it (said), read from that conversation alone, and
// whether it is there at all. An agent without one is read through its
// convStores.
var convSaid = map[string]func(cwd, conv string) (said, there bool){}

// saidWithin is how long after a line was sent its agent may write it to
// its conversation (one sent while the agent was busy waits its turn), and
// saidBefore how much earlier a clock may put it.
const (
	saidWithin = 10 * time.Minute
	saidBefore = 10 * time.Second
)

// burstGap is how far apart lines sent in one burst are, at most: text of
// several lines typed in at once with a Return between them (by a program,
// or pasted where the terminal has no bracketed paste). Each is a sent line
// here, but an agent that reads the burst as one paste keeps it as one
// message (burstHolds).
const burstGap = 2 * time.Second

// convByPrompts is the conversation of convs the lines sent here say this
// session is in, and when that was last said: the one that holds the newest
// line sent (as the person sent it, within saidWithin of being sent); of
// several that hold it, the older lines decide; still several, or none, "".
// A line that is a command to the agent itself (/clear, /new) is in no
// conversation, and skipped.
func convByPrompts(convs []storedConv, sent []typedLine) (string, time.Time) {
	var set []storedConv
	for i := len(sent) - 1; i >= 0; i-- {
		s := sent[i]
		if s.cmd {
			continue
		}
		from := convs
		if set != nil {
			from = set
		}
		var hits []storedConv
		var at time.Time
		for _, c := range from {
			if t, ok := holds(c, sent, i); ok {
				hits = append(hits, c)
				at = t
			}
		}
		switch {
		case len(hits) == 1:
			return hits[0].ID, at
		case len(hits) > 1:
			set = hits
		}
	}
	return "", time.Time{}
}

// holds says conversation c has the person saying sent[i] (the same
// words, or a message of a burst it was sent in: burstHolds), and when. A
// store that keeps no times (m.At zero) is matched on the words alone, said
// when they were sent.
func holds(c storedConv, sent []typedLine, i int) (time.Time, bool) {
	s := sent[i]
	for _, m := range c.Said {
		if !m.At.IsZero() && (m.At.Before(s.at.Add(-saidBefore)) || m.At.After(s.at.Add(saidWithin))) {
			continue
		}
		if wordsSum(m.Text) != s.sum && !burstHolds(m.Text, sent, i) {
			continue
		}
		if m.At.IsZero() {
			return s.at, true
		}
		return m.At, true
	}
	return time.Time{}, false
}

// burstHolds says message text is lines of sent, sent[i] among them, sent
// one after another each within burstGap of the last, in order: its words,
// cut by each line's count, are each line's words. Only a whole run is one
// message; a part of it, or the lines in another order, is not.
func burstHolds(text string, sent []typedLine, i int) bool {
	ws := strings.Fields(text)
	for j := i; j >= 0; j-- {
		if j < i && sent[j+1].at.Sub(sent[j].at) > burstGap {
			break
		}
		if burstFrom(ws, sent, j, i) {
			return true
		}
	}
	return false
}

// burstFrom says ws is sent[j], sent[j+1], … in order, to a line at or
// after sent[i], each within burstGap of the one before.
func burstFrom(ws []string, sent []typedLine, j, i int) bool {
	at := 0
	for k := j; k < len(sent); k++ {
		if k > j && sent[k].at.Sub(sent[k-1].at) > burstGap {
			return false
		}
		n := sent[k].words
		if n == 0 || at+n > len(ws) || sha256.Sum256([]byte(strings.Join(ws[at:at+n], " "))) != sent[k].sum {
			return false
		}
		if at += n; at == len(ws) {
			return k > j && k >= i // more than one line, sent[i] among them
		}
	}
	return false
}
