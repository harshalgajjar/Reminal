// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Owners must hear of every control session, start and end, every allow
// given to agents, every passkey registered, and the helper itself
// stopping, even an owner who was not connected when it happened. So every
// notice is kept here, numbered, with how far each owner device has been
// told; a device that completes the owner handshake is sent what it has
// not had yet, and counted as told only once that was written to it. The
// book is a file in the state folder, so a restart (or the stop itself)
// is not forgotten.
//
// A notice also goes out at once to whoever is on the channel; which
// devices those are the relay does not say, so a device can be sent one
// again at its next handshake. Book and Seq together tell it which it has:
// a book that could not be read is started again under a new id, never
// renumbered from 1 under the old one.

// Notice is one thing every owner is told.
type Notice struct {
	Seq   int64  `json:"seq"`
	Unix  int64  `json:"unix"`
	Text  string `json:"text"`
	Event *Event `json:"event,omitempty"`
}

// keepTold is how many notices every pinned device has been told are kept
// anyway (the log keeps them all); keepMax bounds the book even when a
// device never comes back, so the file cannot grow without end. Session
// starts are limited per device (Host), so reaching keepMax takes weeks.
const (
	keepTold = 200
	keepMax  = 5000
	// maxNoticeFile is what is read of the book: far above keepMax's size,
	// so a book is folded (trim) rather than started empty.
	maxNoticeFile = 16 << 20
)

// NoticeBook keeps the notices and what each device has been told.
type NoticeBook struct {
	mu      sync.Mutex
	path    string   // "" = memory only (tests)
	devices []string // the pinned devices: a notice one of them has not had is kept
	data    noticeFile
	// Restarted is set when the file was there but could not be read: the
	// service logs it, loudly.
	Restarted bool
}

type noticeFile struct {
	Book string           `json:"book"`
	Next int64            `json:"next"`
	List []Notice         `json:"list"`
	Told map[string]int64 `json:"told"` // device fingerprint -> last seq written to it
}

// OpenNotices reads the book at path ("" keeps it in memory), for the
// pinned devices.
func OpenNotices(path string, devices []string) *NoticeBook {
	b := &NoticeBook{path: path, devices: devices}
	if path != "" {
		if f, err := os.Open(path); err == nil {
			raw, rerr := io.ReadAll(io.LimitReader(f, maxNoticeFile+1))
			f.Close()
			if rerr != nil || len(raw) > maxNoticeFile || json.Unmarshal(raw, &b.data) != nil || b.data.Book == "" {
				b.data, b.Restarted = noticeFile{}, true
			}
		}
	}
	if b.data.Book == "" {
		id := make([]byte, 8)
		_, _ = rand.Read(id)
		b.data.Book = hex.EncodeToString(id)
	}
	if b.data.Told == nil {
		b.data.Told = map[string]int64{}
	}
	b.trim() // a book past the bound (an older build's) is folded, never emptied
	return b
}

// ID is the book's id, sent with every notice.
func (b *NoticeBook) ID() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Book
}

// Add numbers and keeps a notice of words alone.
func (b *NoticeBook) Add(text string, now time.Time) Notice { return b.add(text, nil, now) }

// AddEvent numbers and keeps an event, with its words.
func (b *NoticeBook) AddEvent(e Event) Notice { return b.add(e.Text(), &e, time.Unix(e.Unix, 0)) }

func (b *NoticeBook) add(text string, e *Event, now time.Time) Notice {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data.Next++
	n := Notice{Seq: b.data.Next, Unix: now.Unix(), Text: text, Event: e}
	b.data.List = append(b.data.List, n)
	b.trim()
	_ = b.save()
	return n
}

// keptUntilTold are the notices never dropped before every pinned device
// has been told them, however many come after: who started control, who
// was removed, which passkey was added.
var keptUntilTold = map[string]bool{EvStarted: true, EvStopped: true, EvRevoked: true, EvRegistered: true, EvAgentsOn: true, EvFolded: true}

// trim drops the oldest notices every pinned device has been told, past
// keepTold; and, past keepMax, the oldest others (never one kept until
// told that some device has not had; those are bounded by the start
// limit and by passkeys and revokes being rare).
func (b *NoticeBook) trim() {
	toldAll := b.data.Next
	for _, d := range b.devices {
		toldAll = min(toldAll, b.data.Told[d])
	}
	for len(b.data.List) > keepTold && b.data.List[0].Seq <= toldAll {
		b.data.List = b.data.List[1:]
	}
	if len(b.data.List) <= keepMax {
		return
	}
	drop := len(b.data.List) - keepMax
	keep := b.data.List[:0]
	for _, n := range b.data.List {
		if drop > 0 && (n.Seq <= toldAll || n.Event == nil || !keptUntilTold[n.Event.Kind]) {
			drop--
			continue
		}
		keep = append(keep, n)
	}
	b.data.List = keep
	if len(b.data.List) > keepMax {
		b.fold(len(b.data.List) - keepMax + 1)
	}
}

// fold replaces the oldest n notices with one that says how many there
// were and of what kinds, numbered as the newest of them: the book's
// bound, for when every one of them is of a kind kept until told and some
// device has not been told (a device that never comes back). Nothing is
// dropped without a word, and the log has each.
func (b *NoticeBook) fold(n int) {
	old := b.data.List[:n]
	counts := map[string]int{}
	total, computer := 0, ""
	for _, o := range old {
		kind, k := "notice", 1
		if o.Event != nil {
			kind, computer = o.Event.Kind, o.Event.Computer
			if kind == EvFolded {
				k = o.Event.Folded
			}
		}
		counts[kind] += k
		total += k
	}
	var kinds []string
	for kind, c := range counts {
		kinds = append(kinds, fmt.Sprintf("%d %s", c, kind))
	}
	sort.Strings(kinds)
	e := Event{Kind: EvFolded, Computer: computer, Folded: total, Kinds: strings.Join(kinds, ", "), Since: old[0].Unix, Unix: old[n-1].Unix}
	if old[0].Event != nil && old[0].Event.Kind == EvFolded {
		e.Since = old[0].Event.Since
	}
	summary := Notice{Seq: old[n-1].Seq, Unix: e.Unix, Text: e.Text(), Event: &e}
	b.data.List = append([]Notice{summary}, b.data.List[n:]...)
}

// Forget stops waiting for a device (revoked) to be told anything.
func (b *NoticeBook) Forget(device string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var left []string
	for _, d := range b.devices {
		if d != device {
			left = append(left, d)
		}
	}
	b.devices = left
	delete(b.data.Told, device)
	b.trim()
	_ = b.save()
}

// Untold is what device has not been sent yet, oldest first. It is not
// counted as told until Told says it was written.
func (b *NoticeBook) Untold(device string) []Notice {
	b.mu.Lock()
	defer b.mu.Unlock()
	told := b.data.Told[device]
	var out []Notice
	for _, n := range b.data.List {
		if n.Seq > told {
			out = append(out, n)
		}
	}
	return out
}

// Told counts device as told everything up to seq.
func (b *NoticeBook) Told(device string, seq int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if seq > b.data.Told[device] {
		b.data.Told[device] = seq
		b.trim()
		_ = b.save()
	}
}

func (b *NoticeBook) save() error {
	if b.path == "" {
		return nil
	}
	raw, err := json.Marshal(b.data)
	if err != nil {
		return err
	}
	return writeSynced(b.path, raw)
}

// writeSynced writes a state file whole: to a temporary file, flushed to
// disk, then renamed over the old one, so a crash leaves the old or the
// new, never part of one.
func writeSynced(path string, raw []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
