// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

// The terminal on the direct channel.
//
// A session's terminal went through the relay alone, both ways, also when
// the viewer and the machine were on one network and joined by a WebRTC
// channel that carried its window frames: every key and its echo took the
// round trip to the relay. With a viewer that asks for it (rtcHelloMsg.Term)
// the agent opens one more data channel, "term", ordered and reliable, and
// the terminal goes on it AS WELL as on the relay:
//
//   - output: each entry the sender writes to the relay is also sent on the
//     channel, with the entry's own sequence number. The viewer takes the
//     copy that comes first and drops the other by that number, as it has
//     always dropped a repeated entry.
//   - input: the viewer numbers what is typed (per handshake stream, from 1)
//     and sends each piece on the channel and, sealed as ever with the
//     number as its sequence, on the relay. typeTermInput types the first
//     copy of each number and drops the second.
//
// The relay's copy is never left out, so nothing can be lost: with the
// channel slow, closed or gone, the terminal is what it was before. What
// goes on the channel is protected as its frames and window input are: by
// the channel's own encryption, between the two ends that exchanged its
// fingerprints inside the sealed session. Input is sent encrypted with the
// session key besides, as on the relay.

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"

	"reminal/internal/protocol"
)

// termSendBudget is how many bytes may wait unsent on a peer's term channel
// before output is left to the relay's copy alone: a channel that is not
// keeping up must not grow a queue.
const termSendBudget = 256 << 10

// termStreamsKept bounds how many viewers' input counts are remembered.
const termStreamsKept = 1024

// termInMsg is one piece of input on the channel: its viewer's handshake
// stream, its number on that stream, and the bytes, encrypted with the
// session key.
type termInMsg struct {
	Stream uint32 `json:"s"`
	N      uint64 `json:"n"`
	Data   string `json:"data"`
}

// termOutMsg is one entry of output on the channel: its sequence number and
// its bytes (base64).
type termOutMsg struct {
	Seq  uint64 `json:"seq"`
	Data string `json:"data"`
}

// termOrder is the newest numbered input typed, by count. A count is a
// handshake stream's own, or the one a later stream of the same viewer was
// linked to (link): a viewer whose relay socket reconnected handshakes
// again and gets a new stream, and its input goes on with the count it had,
// so a piece numbered on the old stream (its channel copy, or a relay copy
// sent before the reconnect) and the same piece on the new one are one
// piece, typed once and in order.
type termOrder struct {
	mu   sync.Mutex
	last map[uint32]uint64
	// typed is, by count, the newest piece in the terminal: last is what
	// has been taken, typed once the typist has written it (termtypist.go).
	// Acknowledgements say typed.
	typed map[uint32]uint64
	// writing is the piece the typist is writing now, if any: a hand-over
	// counts it as typed (handOverTermInput).
	writing *termWriting
	// root maps a linked stream to the stream whose count it goes on with.
	root map[uint32]uint32
	// used is when each count was last met (tick), for forgetting the one
	// longest unused when there is no room (take).
	used map[uint32]uint64
	tick uint64
	// held is, by count, the relay copies that came past a gap (place): kept
	// by number until the pieces before them are typed (nextHeld), or for at
	// most termHoldMax (releaseHeld).
	held map[uint32]map[uint64]heldIn
	// holdGen is, by count, which hold this is: a release armed for an
	// earlier one (its gap since filled) leaves a later one alone.
	holdGen map[uint32]uint64
	// handedOver: a hot restart has handed this process's input to the next
	// (handOverTermInput): nothing more is typed or acknowledged here.
	handedOver bool
}

// termPlace is what to do with a piece of input: drop it (its other copy is
// typed, or the channel's copy waits for the relay's), type it now, or hold
// it until the pieces before it are typed.
type termPlace int

const (
	termDrop termPlace = iota
	termType
	termHeld
)

// heldIn is a relay copy held past a gap: its number, the stream it came
// on, its bytes as sent, and the path its ack goes back on.
type heldIn struct {
	n      uint64
	stream uint32
	enc    string
	from   termAckPath
}

// termHoldMax is how long pieces are held past a gap that does not fill: then
// they are typed in order, the gap gone over (releaseHeld). The viewer is
// asked for the missing piece at once (askTermGap), and keeps every piece
// until it is acked, so a gap fills as soon as a path brings it: the old
// socket when it thaws, or the copy sent again on the new one. Long enough
// to outlast a socket that freezes for seconds: released early, the late
// piece would be dropped as typed. termHeldMax bounds how many one count holds.
var termHoldMax = 30 * time.Second

const termHeldMax = 512

// count is the stream whose count stream's input is numbered on.
func (o *termOrder) count(stream uint32) uint32 {
	if r, ok := o.root[stream]; ok {
		return r
	}
	return stream
}

// link makes stream go on with from's count. Only a stream that has typed
// nothing of its own is linked (a count is never merged into another
// mid-way), and never to itself; several streams may go on with one count
// (a viewer with two relay sockets for a moment, make-before-break).
func (o *termOrder) link(stream, from uint32) bool {
	if stream == from || stream == 0 || from == 0 {
		return false
	}
	if _, typed := o.last[stream]; typed {
		return false
	}
	if _, linked := o.root[stream]; linked {
		return false
	}
	for _, r := range o.root {
		if r == stream {
			return false // others go on with this stream's count: it is not linked away
		}
	}
	r := o.count(from)
	if r == stream {
		return false
	}
	if o.root == nil {
		o.root = map[uint32]uint32{}
	}
	o.root[stream] = r
	return true
}

// take reports whether input n of stream is to be typed now, and counts it
// if so (place); one to hold is held, with no bytes (the tests' form).
func (o *termOrder) take(stream uint32, n uint64, direct bool) bool {
	p := o.place(stream, n, direct)
	if p == termHeld {
		o.keep(o.count(stream), heldIn{n: n, stream: stream})
	}
	if p == termType {
		// Typed at once, as the order alone has it (the typist types what
		// place takes, termtypist.go).
		if o.typed == nil {
			o.typed = map[uint32]uint64{}
		}
		o.typed[o.count(stream)] = n
	}
	return p == termType
}

// place says what to do with input n of stream, and counts it if it is to
// be typed now. Each number is typed once, in order: one already typed is
// the other path's copy. One ahead of the next on the channel is left for
// the relay to bring (both paths keep their order, and the relay's copy is
// never left out). One ahead of the next on the relay, on a count already
// typed on, is held: two relay sockets can feed one count (a reconnect's new
// stream linked to the old), and the new socket's piece can come before the
// old one's last. Typed ahead, it would have that late piece dropped as
// typed. A count's first piece may begin anywhere (a count forgotten for
// room, or a stream not linked that goes on with an old count's numbers): it
// is typed.
func (o *termOrder) place(stream uint32, n uint64, direct bool) termPlace {
	if o.last == nil {
		o.last = map[uint32]uint64{}
	}
	if o.used == nil {
		o.used = map[uint32]uint64{}
	}
	stream = o.count(stream)
	last, known := o.last[stream]
	if known {
		// Met, typed or not: a count whose copies are being dropped is in use.
		o.tick++
		o.used[stream] = o.tick
	}
	if n <= last || (direct && n != last+1) {
		return termDrop
	}
	if known && n > last+1 {
		return termHeld
	}
	if !known && len(o.last) >= termStreamsKept {
		// No room: the count longest unused is forgotten, with the links to
		// it — one at a time, never all together. Forgetting everyone at
		// once forgot viewers still typing, and a late relay copy of a piece
		// one of them had typed on the channel was then typed again. One
		// forgotten that types again starts from the number it is at (its
		// relay copy is typed).
		o.forgetOldest()
	}
	o.tick++
	o.last[stream] = n
	o.used[stream] = o.tick
	return termType
}

// keep holds p on count, and reports whether it was not held already and
// how many count holds now.
func (o *termOrder) keep(count uint32, p heldIn) (fresh bool, held int) {
	if o.held == nil {
		o.held = map[uint32]map[uint64]heldIn{}
	}
	h := o.held[count]
	if h == nil {
		h = map[uint64]heldIn{}
		o.held[count] = h
	}
	_, had := h[p.n]
	h[p.n] = p
	return !had, len(h)
}

// nextHeld hands back count's held piece that is next now, out of the hold
// and counted as typed; false when the next is not held.
func (o *termOrder) nextHeld(count uint32) (heldIn, bool) {
	h := o.held[count]
	p, ok := h[o.last[count]+1]
	if !ok {
		return heldIn{}, false
	}
	delete(h, p.n)
	if len(h) == 0 {
		delete(o.held, count)
	}
	o.last[count] = p.n
	o.tick++
	o.used[count] = o.tick
	return p, true
}

// releaseHeld hands back every piece count holds past what is typed, in
// order, all counted as typed: the gap before them never filled.
func (o *termOrder) releaseHeld(count uint32) []heldIn {
	h := o.held[count]
	delete(o.held, count)
	var out []heldIn
	for _, p := range h {
		if p.n > o.last[count] {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].n < out[j].n })
	if len(out) > 0 {
		o.last[count] = out[len(out)-1].n
		o.tick++
		o.used[count] = o.tick
	}
	return out
}

// forgetOldest forgets the count longest unused, and the streams linked to it.
func (o *termOrder) forgetOldest() {
	var oldest uint32
	at := ^uint64(0)
	for s := range o.last {
		if u := o.used[s]; u < at {
			oldest, at = s, u
		}
	}
	delete(o.last, oldest)
	delete(o.held, oldest)
	delete(o.holdGen, oldest)
	delete(o.used, oldest)
	for s, r := range o.root {
		if r == oldest {
			delete(o.root, s)
		}
	}
}

// linkTermInput takes a viewer's TypeTermLink (sealed, on its new stream):
// the new stream goes on with the input count of the stream it names, if
//   - both are streams a handshake of this agent issued (the new one is
//     proven by the sealed frame it came in);
//   - both are the same viewer's: the same per-tab tag was carried, sealed,
//     on each (its size, its WebRTC hello), so another holder of the key
//     cannot link its stream to someone else's and take its keystrokes;
//   - the new stream has never typed on its own count (streamTyped, kept
//     with the stream, so forgetting counts does not undo it).
//
// The answer, sealed, is a TypeTermLink back: {"stream", "from", "ok"}. A
// viewer relies on the link only once it is told ok (a relay that predates
// term_link drops it, and then nothing is answered).
func (a *Agent) linkTermInput(conn *websocket.Conn, stream uint32, data string) {
	if stream == 0 {
		return // not sealed: only a sealed frame names its stream
	}
	raw := []byte(data)
	if pt, err := a.box.Decrypt(data); err == nil {
		raw = pt
	}
	var m struct {
		From uint32 `json:"from"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	ok := a.mayLinkTermInput(stream, m.From)
	if ok {
		a.termIn.mu.Lock()
		ok = a.termIn.link(stream, m.From)
		a.termIn.mu.Unlock()
	}
	if conn == nil {
		return
	}
	reply, err := json.Marshal(struct {
		Stream uint32   `json:"stream"`
		From   uint32   `json:"from"`
		OK     bool     `json:"ok"`
		Epoch  string   `json:"e"`
		Prev   []string `json:"f,omitempty"`
	}{stream, m.From, ok, termEpoch, termFrom})
	if err != nil {
		return
	}
	if enc, err := a.box.Encrypt(reply); err == nil {
		_ = a.writeMsg(conn, protocol.Message{Type: protocol.TypeTermLink, Data: enc})
	}
}

// mayLinkTermInput reports whether stream may go on with from's count: see
// linkTermInput.
func (a *Agent) mayLinkTermInput(stream, from uint32) bool {
	if !a.streamKnown(from) || !a.streamKnown(stream) || a.streamTyped(stream) {
		return false
	}
	v := a.streamViewer(from)
	return v != "" && v == a.streamViewer(stream)
}

// typeTermInput types one numbered piece of input, from the relay (direct
// false) or the channel, unless its other copy was typed already. The lock
// is held while it is typed, so the two paths cannot type out of order.
func (a *Agent) typeTermInput(stream uint32, n uint64, enc string, from termAckPath) error {
	data, err := a.box.Decrypt(enc)
	if err != nil {
		return nil
	}
	if a.asleep() {
		// Asleep, typeIn drops keys while saying they went: so a piece is
		// neither counted nor acknowledged now, and its viewer keeps it
		// (and shows it held) instead of taking it for typed.
		return nil
	}
	a.termIn.mu.Lock()
	defer a.termIn.mu.Unlock()
	if a.termIn.handedOver {
		// A hot restart handed this process's input to the next: what it
		// carries says what is typed, so nothing is typed or acknowledged
		// here any more. The viewer keeps the piece for the next process.
		return nil
	}
	count := a.termIn.count(stream)
	if !a.termTypeRoom() {
		// The typist's queue is full: refused before it is counted, so
		// neither taken nor acknowledged. Its viewer keeps it, and is asked
		// for it again once there is room (termtypist.go).
		a.refuseTermInput(count, stream, from)
		return nil
	}
	before := a.termIn.last[count]
	switch a.termIn.place(stream, n, from.peer != nil) {
	case termDrop:
		// Every copy that got this far is acknowledged on the path it came
		// on, typed or not (a copy already typed, or one the channel brought
		// ahead of the relay): the ack says how far this count is typed, so
		// the viewer knows what is confirmed and sends again only the rest.
		// One typed is acknowledged only once it is in the terminal.
		a.noteTermAck(from, stream)
		return nil
	case termHeld:
		// Past a gap: held, never typed ahead of it. The viewer is asked for
		// what is missing at once; what fills the gap types this after it
		// (typeHeldNext). Should the gap never fill, it is typed after
		// termHoldMax all the same (releaseTermHeld).
		fresh, held := a.termIn.keep(count, heldIn{n: n, stream: stream, enc: enc, from: from})
		if held > termHeldMax {
			a.typeTermPieces(count, a.termIn.releaseHeld(count))
			return nil
		}
		if fresh && held == 1 {
			a.askTermGap(from, stream, a.termIn.typed[count], before+1)
			a.armTermRelease(count)
		}
		return nil
	}
	// This stream has typed on a count: it is never linked to another.
	a.markStreamTyped(stream)
	a.noteInput(data)
	// Typed by the typist, in the order taken; acknowledged once it is in
	// the terminal (termtypist.go).
	a.queueTermType(termTypePiece{count: count, n: n, stream: stream, data: data, from: from})
	a.typeHeldNext(count)
	return nil
}

// typeHeldNext types count's held pieces that are next now, in order: the
// gap before them is filled. Called with termIn.mu held.
func (a *Agent) typeHeldNext(count uint32) {
	for {
		p, ok := a.termIn.nextHeld(count)
		if !ok {
			return
		}
		if !a.typeTermPiece(p) {
			// Not in the terminal: back in the hold, uncounted, for the
			// viewer's copy again or a release armed anew.
			a.termIn.last[count] = p.n - 1
			a.termIn.keep(count, p)
			a.armTermRelease(count)
			return
		}
	}
}

// armTermRelease starts a new hold on count, with its own release after
// termHoldMax (holdGen: one armed for an earlier hold leaves it alone).
// termIn.mu held.
func (a *Agent) armTermRelease(count uint32) {
	if a.termIn.holdGen == nil {
		a.termIn.holdGen = map[uint32]uint64{}
	}
	a.termIn.holdGen[count]++
	gen := a.termIn.holdGen[count]
	time.AfterFunc(termHoldMax, func() { a.releaseTermHeld(count, gen) })
}

// releaseTermHeld types what count holds past a gap that did not fill in
// termHoldMax, in order, the gap gone over: a viewer that cannot send the
// missing piece again must not have every key after it held for good.
func (a *Agent) releaseTermHeld(count uint32, gen uint64) {
	a.termIn.mu.Lock()
	defer a.termIn.mu.Unlock()
	if a.termIn.holdGen[count] != gen {
		return // that hold is over; this is a later one, with its own release
	}
	if a.termIn.handedOver {
		// Handed over: typed by the next process, from its viewer's copies.
		// Armed again for a restart that does not happen (resumeTermInput).
		a.armTermRelease(count)
		return
	}
	if ps := a.termIn.releaseHeld(count); len(ps) > 0 {
		log.Printf("typed %d piece(s) of input past a gap that did not fill (from %d)", len(ps), ps[0].n)
		a.typeTermPieces(count, ps)
	}
}

// typeTermPieces types pieces already counted, in order. At the first that
// cannot be typed (the session asleep, or the terminal refusing a write),
// it and the rest go back in the hold, uncounted from it, with a release
// armed anew: counted but never typed, the next ack would confirm them to
// the viewer, and they would leave its chip unsaid. termIn.mu held.
func (a *Agent) typeTermPieces(count uint32, ps []heldIn) {
	for i, p := range ps {
		if a.typeTermPiece(p) {
			continue
		}
		a.termIn.last[count] = p.n - 1
		for _, q := range ps[i:] {
			a.termIn.keep(count, q)
		}
		a.armTermRelease(count)
		return
	}
}

// typeTermPiece gives one held piece, counted, to the typist (its ack owed
// once it is typed); false when it cannot be typed now (asleep, handed over,
// or the typist's queue full). termIn.mu held.
func (a *Agent) typeTermPiece(p heldIn) bool {
	if a.asleep() || a.termIn.handedOver || !a.termTypeRoom() {
		return false
	}
	data, err := a.box.Decrypt(p.enc)
	if err != nil {
		return true // nothing to type: counted, as a copy that cannot be read
	}
	a.markStreamTyped(p.stream)
	a.noteInput(data)
	a.queueTermType(termTypePiece{count: a.termIn.count(p.stream), n: p.n, stream: p.stream, data: data, from: p.from})
	return true
}

// askTermGap asks the viewer, on the path a held copy came on, for what is
// missing before it: an ack saying how far the count is typed (n) and that
// the piece want is wanted (w): the one after what is taken, which may be
// past n while the typist has pieces queued. A viewer that knows w sends its unacked
// pieces from there again; one from before w takes it as an ack, and the
// hold is released after termHoldMax. Only to a viewer that takes acks.
// termIn.mu held.
func (a *Agent) askTermGap(from termAckPath, stream uint32, n, want uint64) {
	if from.peer != nil {
		if !from.peer.termAck {
			return
		}
	} else if from.conn == nil || !a.streamWantsAcks(stream) {
		return
	}
	raw, err := json.Marshal(termAckMsg{Stream: stream, N: n, Epoch: termEpoch, From: termFrom, Want: want})
	if err != nil {
		return
	}
	if p := from.peer; p != nil {
		if p.term != nil && p.term.ReadyState() == webrtc.DataChannelStateOpen {
			_ = p.term.SendText(`{"ack":` + string(raw) + `}`)
		}
		return
	}
	if enc, err := a.box.Encrypt(raw); err == nil {
		// Written outside termIn.mu: a slow relay socket's write must not hold
		// up the typing of input from every other path.
		go func() { _ = a.writeMsg(from.conn, protocol.Message{Type: protocol.TypeTermAck, Data: enc}) }()
	}
}

// onRTCTerm takes one message off a peer's term channel: input, from a
// viewer whose handshake stream this agent issued.
func (a *Agent) onRTCTerm(peer *rtcPeer, data []byte) {
	// Runs in pion's read goroutine on viewer-supplied bytes: a crafted
	// message must not crash the agent.
	defer func() {
		if r := recover(); r != nil {
			recoverLog("term.OnMessage", r)
		}
	}()
	var in termInMsg
	if json.Unmarshal(data, &in) != nil {
		return
	}
	// A round trip timed by the viewer (its Host menu, the offer's rtt):
	// {"p": nonce}, answered {"pong": nonce} at once. Never input: nothing
	// in it is typed.
	var ping termPing
	if json.Unmarshal(data, &ping) == nil && ping.P != "" {
		if nonce := ping.nonce(); nonce != "" && peer != nil && peer.term != nil && peer.term.ReadyState() == webrtc.DataChannelStateOpen {
			if out, err := json.Marshal(struct {
				Pong string `json:"pong"`
			}{nonce}); err == nil {
				_ = peer.term.SendText(string(out))
			}
		}
		return
	}
	if in.N == 0 || in.Data == "" || !a.streamKnown(in.Stream) {
		return
	}
	// A restored session's replay still under way: input waits for it, as
	// the relay's does.
	if !a.waitReplayed(nil) {
		return
	}
	_ = a.typeTermInput(in.Stream, in.N, in.Data, termAckPath{peer: peer})
}

// termAckEvery is how often at most a count is acknowledged on one path:
// what was typed meanwhile goes in the next ack.
var termAckEvery = 50 * time.Millisecond

// termAckPath is the path a copy of numbered input came on: a peer's term
// channel (peer), or the relay (conn, the agent's socket it came in on).
type termAckPath struct {
	peer *rtcPeer
	conn *websocket.Conn
}

type termAckKey struct {
	path   termAckPath
	stream uint32
}

// termAcks are the acknowledgements owed: by path and stream, sent at most
// every termAckEvery. Which streams asked for them on the relay is kept with
// each stream (streamUse.wantAck, forgotten only with the stream itself); a
// peer asks in its hello (rtcPeer.termAck).
type termAcks struct {
	mu    sync.Mutex
	owed  map[termAckKey]bool
	armed bool
}

// termEpoch is this agent process's own random tag, on every acknowledgement
// and link answer (and the WebRTC offer): a viewer can tell an answer from
// this process from one by a process before it, whose stream numbers this
// one may issue again.
var termEpoch = func() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}()

// termFrom are the tags of the processes this one carries the typed input
// of, newest first: those a hot restart handed it over from (restart_term.go),
// at most termFromMax. Said with termEpoch, so a viewer that knew one of them
// goes on with its count; one that knows nothing of this (a page from before
// it) sees only a new tag, and takes it as another process, as it always has.
var termFrom []string

// termAckMsg is an acknowledgement, on the channel or (encrypted) on the
// relay: input of stream s is typed up to n (its count's), said by the
// process e (termEpoch), which carries the input of the processes f.
type termAckMsg struct {
	Stream uint32   `json:"s"`
	N      uint64   `json:"n"`
	Epoch  string   `json:"e"`
	From   []string `json:"f,omitempty"`
	// Want, on an ack that asks for what is missing (askTermGap): the
	// number of the piece wanted, after n. Zero on a plain ack.
	Want uint64 `json:"w,omitempty"`
	// P, on the answer to a request that carried a nonce (onTermAckRequest):
	// that nonce, so the viewer can time the round trip. Empty otherwise.
	P string `json:"p,omitempty"`
	// RR, on that same answer: this computer's own round trip to the relay
	// the answer goes out on, in ms (relayLink.recentMillis), so the viewer
	// can tell the two legs of its round trip apart. Left out while it is
	// not known (no link watches the socket, or none of its pings has been
	// answered yet).
	RR int64 `json:"rr,omitempty"`
}

// termPingMax is the longest nonce answered: a viewer's is a few
// characters, and nothing longer is echoed back.
const termPingMax = 64

// termPing is the nonce a viewer's request or channel message carries
// (its "p"), or "" for none or one too long.
type termPing struct {
	P string `json:"p"`
}

func (p termPing) nonce() string {
	if len(p.P) > termPingMax {
		return ""
	}
	return p.P
}

// onTermAckRequest takes a viewer's TypeTermAck on the relay. Its data,
// sealed, may carry a nonce ({"p": nonce}): the viewer is timing a round
// trip to this computer (its Host menu), so the request is answered at
// once, outside the batch of acks (termAckEvery), with the usual ack
// fields and the nonce. Without one it is today's request (wantTermAcks).
func (a *Agent) onTermAckRequest(conn *websocket.Conn, stream uint32, data string) {
	var p termPing
	if data != "" {
		if pt, err := a.box.Decrypt(data); err == nil {
			_ = json.Unmarshal(pt, &p)
		}
	}
	nonce := p.nonce()
	if nonce == "" || stream == 0 || conn == nil || !a.streamKnown(stream) {
		a.wantTermAcks(conn, stream)
		return
	}
	a.seal.mu.Lock()
	u, ok := a.seal.streams[stream]
	if ok {
		u.wantAck = true
	}
	a.seal.mu.Unlock()
	// One answer in flight per stream (streamUse.answering): one asked
	// while the last is still being written gets none, and the viewer just
	// has no sample for that round.
	if !ok || !u.answering.CompareAndSwap(false, true) {
		return
	}
	a.termIn.mu.Lock()
	n := a.termIn.last[a.termIn.count(stream)]
	a.termIn.mu.Unlock()
	var rr int64
	if l := a.relayLinkFor(conn); l != nil {
		rr = l.recentMillis()
	}
	raw, err := json.Marshal(termAckMsg{Stream: stream, N: n, Epoch: termEpoch, From: termFrom, P: nonce, RR: rr})
	if err != nil {
		u.answering.Store(false)
		return
	}
	enc, err := a.box.Encrypt(raw)
	if err != nil {
		u.answering.Store(false)
		return
	}
	// Written outside the reader: a slow relay socket's write must not hold
	// up what comes in after it.
	go func() {
		defer u.answering.Store(false)
		_ = a.writeMsg(conn, protocol.Message{Type: protocol.TypeTermAck, Data: enc})
	}()
}

// wantTermAcks takes a viewer's TypeTermAck on the relay: its stream (the
// sealed frame's) is acknowledged from now on, and is answered at once with
// how far its count is typed. That answer is also how the viewer knows its
// requests reach this agent at all: a relay that predates these types drops
// them (and a term_link with them), so a viewer that is answered here can
// wait for a link's answer as long as its socket is up. A viewer from before
// acks never asks, and is sent none.
func (a *Agent) wantTermAcks(conn *websocket.Conn, stream uint32) {
	if stream == 0 || !a.streamKnown(stream) {
		return
	}
	a.seal.mu.Lock()
	if u, ok := a.seal.streams[stream]; ok {
		u.wantAck = true
	}
	a.seal.mu.Unlock()
	a.noteTermAck(termAckPath{conn: conn}, stream)
}

// streamWantsAcks reports whether stream's viewer asked for acknowledgements
// on the relay.
func (a *Agent) streamWantsAcks(stream uint32) bool {
	a.seal.mu.Lock()
	defer a.seal.mu.Unlock()
	u, ok := a.seal.streams[stream]
	return ok && u.wantAck
}

// noteTermAck owes an acknowledgement of stream on the path a copy came on,
// if its viewer takes them, and arms the send.
func (a *Agent) noteTermAck(from termAckPath, stream uint32) {
	if from.peer != nil {
		if !from.peer.termAck {
			return
		}
	} else if from.conn == nil || !a.streamWantsAcks(stream) {
		return
	}
	a.termAck.mu.Lock()
	defer a.termAck.mu.Unlock()
	if a.termAck.owed == nil {
		a.termAck.owed = map[termAckKey]bool{}
	}
	a.termAck.owed[termAckKey{from, stream}] = true
	if !a.termAck.armed {
		a.termAck.armed = true
		time.AfterFunc(termAckEvery, a.sendTermAcks)
	}
}

// sendTermAcks sends the acknowledgements owed, each with how far its
// count is typed now.
func (a *Agent) sendTermAcks() {
	a.termAck.mu.Lock()
	owed := a.termAck.owed
	a.termAck.owed, a.termAck.armed = nil, false
	a.termAck.mu.Unlock()
	for k := range owed {
		a.termIn.mu.Lock()
		n := a.termIn.typed[a.termIn.count(k.stream)] // in the terminal, not only taken (termtypist.go)
		a.termIn.mu.Unlock()
		raw, err := json.Marshal(termAckMsg{Stream: k.stream, N: n, Epoch: termEpoch, From: termFrom})
		if err != nil {
			continue
		}
		if p := k.path.peer; p != nil {
			if p.term != nil && p.term.ReadyState() == webrtc.DataChannelStateOpen {
				_ = p.term.SendText(`{"ack":` + string(raw) + `}`)
			}
			continue
		}
		enc, err := a.box.Encrypt(raw)
		if err != nil {
			continue
		}
		_ = a.writeMsg(k.path.conn, protocol.Message{Type: protocol.TypeTermAck, Data: enc})
	}
}

// streamKnown reports whether stream is one a handshake of this agent's
// issued.
func (a *Agent) streamKnown(stream uint32) bool {
	a.seal.mu.Lock()
	defer a.seal.mu.Unlock()
	_, ok := a.seal.streams[stream]
	return ok
}

// termPeers are the peers whose term channel is open, and that are sent the
// terminal's output (sentTermOutput).
func (a *Agent) termPeers() []*rtcPeer {
	a.rtcMu.Lock()
	defer a.rtcMu.Unlock()
	return termOutputPeers(a.rtcPeers, termChannelOpen)
}

func termChannelOpen(p *rtcPeer) bool {
	t := p.term
	return t != nil && t.ReadyState() == webrtc.DataChannelStateOpen
}

// termOutputPeers are the peers among peers whose term channel is open (open)
// and that are sent the terminal's output (sentTermOutput).
func termOutputPeers(peers map[string]*rtcPeer, open func(*rtcPeer) bool) []*rtcPeer {
	var out []*rtcPeer
	for _, p := range peers {
		if open(p) && p.sentTermOutput() {
			out = append(out, p)
		}
	}
	return out
}

// sentTermOutput is the rule for whether a peer whose term channel is open is
// sent the terminal's output: always, one in its grace too. The relay drops a
// count, not whose socket closed, so a grace may be another tab's leaving
// while this channel's own viewer is still there with its relay socket
// stalled (a phone): the channel is then all that carries its terminal.
// Output is what the session's viewers see anyway; frames (rtcSinks) and
// desktop input (onRTCInput) stay refused in the grace, and the grace still
// ends the channel unless its viewer is seen again.
func (p *rtcPeer) sentTermOutput() bool {
	return true // in its grace too
}

// sendTerm sends one output entry (enc: its bytes under the session key, as
// the scrollback holds it) on every open term channel that is keeping up.
// Best effort: the relay has the entry too.
func (a *Agent) sendTerm(seq uint64, enc string) {
	peers := a.termPeers()
	if len(peers) == 0 {
		return
	}
	data, err := a.box.Decrypt(enc)
	if err != nil {
		return
	}
	raw, err := json.Marshal(termOutMsg{Seq: seq, Data: base64.StdEncoding.EncodeToString(data)})
	if err != nil {
		return
	}
	for _, p := range peers {
		if p.term.BufferedAmount() > termSendBudget {
			continue
		}
		_ = p.term.SendText(string(raw))
	}
}
