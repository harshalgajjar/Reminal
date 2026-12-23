// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import "sync"

// The typist: numbered input typed into the terminal by a goroutine of its
// own, never by the path that brought it.
//
// A write to the terminal waits for the program in it to read: one that is
// not reading (busy, or holding its input) holds the write for as long as
// it likes. Typed on the relay socket's reader, that held the reader too:
// the relay's answers to pings went unread behind it, the link was taken
// for dark, and a link to the viewer's new stream waited behind the typing.
// Now what termOrder takes (typeTermInput, typeTermPiece, on whichever path
// it came) is queued here, in the order taken, under termIn.mu, and the
// typist types it, in that order, without holding termIn.mu: every path
// goes on reading whatever the program does.
//
// What is in the terminal is termIn.typed; termIn.last stays what has been
// taken (counted, ordered, and dropped when it comes again). Acknowledgements
// say typed, never taken: a viewer keeps a piece until it is in the terminal,
// so a piece still queued here when the process goes is sent again to the
// next one.
//
// The queue is bounded (termTypeQueueMax). With it full, a piece is refused
// before it is counted: not taken, not acknowledged, kept by its viewer, and
// asked for again (askTermGap) once the queue is back under half. Nothing
// after it is taken either (past the gap it leaves, it is held, or refused
// in turn), so nothing is dropped and nothing goes out of order.
//
// A write that fails (the session asleep, its input handed to the next
// process, or the terminal gone) is not typed: its count goes back to before
// it, and the pieces of that count queued after it go, unacknowledged, for
// their viewer to send again.

// termTypeQueueMax is how many bytes of numbered input may wait to be typed:
// a paste of a megabyte into a program not reading is held whole.
const termTypeQueueMax = 1 << 20

type termTyping struct {
	mu      sync.Mutex
	q       []termTypePiece
	bytes   int
	running bool
	// refused is, by count, where to ask for what was refused for want of
	// room: the stream and path of its latest refused piece.
	refused map[uint32]termRefused
}

// termTypePiece is one piece taken and not yet typed.
type termTypePiece struct {
	count  uint32
	n      uint64
	stream uint32
	data   []byte
	from   termAckPath
}

type termRefused struct {
	stream uint32
	from   termAckPath
}

// termTypeRoom says the queue takes more. termIn.mu held.
func (a *Agent) termTypeRoom() bool {
	t := &a.termType
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.bytes < termTypeQueueMax
}

// queueTermType queues a piece taken, and starts the typist if it is not
// running. termIn.mu held.
func (a *Agent) queueTermType(p termTypePiece) {
	t := &a.termType
	t.mu.Lock()
	t.q = append(t.q, p)
	t.bytes += len(p.data)
	start := !t.running
	t.running = true
	t.mu.Unlock()
	if start {
		go a.runTermTypist()
	}
}

// refuseTermInput notes a piece of count refused for want of room, to ask
// for it again (runTermTypist). termIn.mu held.
func (a *Agent) refuseTermInput(count, stream uint32, from termAckPath) {
	t := &a.termType
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.refused == nil {
		t.refused = map[uint32]termRefused{}
	}
	t.refused[count] = termRefused{stream: stream, from: from}
}

// runTermTypist types what is queued, in order, until the queue is empty.
func (a *Agent) runTermTypist() {
	t := &a.termType
	for {
		t.mu.Lock()
		if len(t.q) == 0 {
			t.running = false
			t.mu.Unlock()
			return
		}
		p := t.q[0] // only the typist takes from the queue: it stays the head
		t.mu.Unlock()

		typed := a.typeQueued(p)

		a.termIn.mu.Lock()
		if w := a.termIn.writing; w != nil {
			a.termIn.writing = nil
			close(w.done)
		}
		t.mu.Lock()
		t.q = t.q[1:]
		t.bytes -= len(p.data)
		if !typed {
			// What of its count came after it goes too, uncounted below.
			kept := t.q[:0]
			for _, q := range t.q {
				if q.count == p.count && q.n > p.n {
					t.bytes -= len(q.data)
					continue
				}
				kept = append(kept, q)
			}
			t.q = kept
		}
		roomy := t.bytes < termTypeQueueMax/2
		var ask map[uint32]termRefused
		if len(t.refused) > 0 && roomy {
			ask, t.refused = t.refused, nil
		}
		t.mu.Unlock()
		if typed {
			if a.termIn.typed == nil {
				a.termIn.typed = map[uint32]uint64{}
			}
			if p.n > a.termIn.typed[p.count] {
				a.termIn.typed[p.count] = p.n
			}
			a.noteTermAck(p.from, p.stream)
		} else if a.termIn.last[p.count] >= p.n {
			// Not in the terminal: not counted, so not acknowledged; its
			// viewer sends it, and what came after it, again.
			a.termIn.last[p.count] = p.n - 1
		}
		for count, r := range ask {
			a.askTermGap(r.from, r.stream, a.termIn.typed[count], a.termIn.last[count]+1)
		}
		if roomy {
			// Held pieces that were next but found no room go on now.
			for count := range a.termIn.held {
				a.typeHeldNext(count)
			}
		}
		a.termIn.mu.Unlock()
	}
}

// typeQueued types one queued piece into the terminal: false when it is not
// typed (asleep, handed over, or the write failed). The piece is marked as
// being written (termIn.writing) with the same lock that says it is not
// handed over: a hand-over then counts it (handOverTermInput), so the next
// process is never sent it again to type a second time.
func (a *Agent) typeQueued(p termTypePiece) bool {
	if a.asleep() {
		return false // typeIn drops keys while asleep, saying they went
	}
	a.termIn.mu.Lock()
	if a.termIn.handedOver {
		a.termIn.mu.Unlock()
		return false // the next process types it, from its viewer's copy
	}
	a.termIn.writing = &termWriting{count: p.count, n: p.n, done: make(chan struct{})}
	a.termIn.mu.Unlock()
	// A fault in the write is that piece not typed: the typist goes on.
	return guardPanic("term typist", func() error { _, err := a.typeIn(p.data); return err }) == nil
}

// termWriting is the piece the typist is writing now, and closed when the
// write is over (typed or not).
type termWriting struct {
	count uint32
	n     uint64
	done  chan struct{}
}
