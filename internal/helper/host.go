// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"reminal/internal/crypto"
	"reminal/internal/protocol"
)

// Executor does what an act asks on the machine itself (executor_windows.go;
// a fake in tests). Hello, frame, pointer, key, text and sas reach it; the
// host answers the rest itself.
type Executor interface {
	Do(r Request) (Result, error)
}

// Result is what the machine says back. Desktop and Session are set on
// every answer: which desktop the act met.
type Result struct {
	Desktop  string `json:"desktop,omitempty"`   // Default, Winlogon, Screen-saver...
	Session  uint32 `json:"session,omitempty"`   // the console session
	SignedIn bool   `json:"signed_in,omitempty"` // hello: someone is signed in to it
	Frame    string `json:"frame,omitempty"`     // frame: base64 JPEG, maybe scaled down
	Width    int    `json:"width,omitempty"`     // frame: the screen's size in pixels, which is
	Height   int    `json:"height,omitempty"`    // what a pointer's x and y are given in
}

// Reply is the helper's answer to one act, or a notice to every owner on
// the channel (Notice, Book and Seq set, no ReqID).
type Reply struct {
	ReqID       string       `json:"req_id,omitempty"`
	OK          bool         `json:"ok,omitempty"`
	Error       string       `json:"error,omitempty"`
	Notice      string       `json:"notice,omitempty"`
	Event       *Event       `json:"event,omitempty"`        // a notice, structured
	Book        string       `json:"book,omitempty"`         // a notice's book: with Seq, which notice it is
	Seq         int64        `json:"seq,omitempty"`          // a notice's number in its book
	NoticeUnix  int64        `json:"notice_unix,omitempty"`  // when it happened
	Version     string       `json:"version,omitempty"`      // hello
	Host        string       `json:"host,omitempty"`         // hello
	SAS         bool         `json:"sas,omitempty"`          // hello: Ctrl+Alt+Del was turned on at install
	Control     *Control     `json:"control,omitempty"`      // hello: who is in control now; nil for nobody
	Devices     []Device     `json:"devices,omitempty"`      // hello, to an owner (not an agent): the devices pinned
	AgentsUntil int64        `json:"agents_until,omitempty"` // hello, agent_allow: unix; 0 = agents off
	Started     *SessionOpen `json:"started,omitempty"`      // start: the session's sealed key
	Ended       string       `json:"ended,omitempty"`        // an act came in this session, which has ended
	Result
}

// ErrSessionEnded answers an act sent in a control session that has ended
// (end, idle, its cap, the banner's Stop): start again.
var ErrSessionEnded = errors.New("this control session has ended: start full control again")

// SessionOpen answers a start: the session's own key, wrapped for the key
// the page made for it (crypto.WrapSessionKey over an X25519 exchange with
// the page's session_key, the same wrap the owner handshake uses), so only
// that page can read what the session sends and send in it.
type SessionOpen struct {
	ID      string `json:"id"`
	Eph     string `json:"eph"`     // base64 X25519 public key of the helper's side
	ExID    string `json:"ex_id"`   // hex, as in the owner handshake
	Wrap    string `json:"wrap"`    // base64 wrapped session key
	Expires int64  `json:"expires"` // unix: the session ends then whatever is done in it
}

// Envelope is what a device sends inside the channel's box. An act in a
// control session goes as Session plus Sealed: the inner Envelope
// encrypted with that session's key.
type Envelope struct {
	ReqID   string `json:"req_id,omitempty"`
	Act     Act    `json:"act"`
	Session string `json:"session,omitempty"`
	Sealed  string `json:"sealed,omitempty"`
}

// sealedReply is an answer in a control session: inside the channel's box
// so the relay sees nothing, and sealed to the session so other owners'
// devices (and anything holding a device key) see nothing either.
type sealedReply struct {
	Session string `json:"session"`
	Sealed  string `json:"sealed"`
}

// Entry is one line of the helper's log: what was asked, by whom, and what
// came of it. Never the text typed, a key, a position or a picture.
type Entry struct {
	Time    time.Time
	Command string
	Device  string // fingerprint, "" when the act did not get that far
	Actor   string
	Desktop string
	Session uint32
	Err     error // nil = done
	Note    string
}

// String is the log line.
func (e Entry) String() string {
	if e.Note != "" {
		return fmt.Sprintf("%s note %s", e.Time.UTC().Format(time.RFC3339), e.Note)
	}
	who := e.Device
	if who == "" {
		who = "-"
	}
	if e.Actor != "" {
		who += " for " + e.Actor
	}
	cmd := e.Command
	if !knownCommand(cmd) {
		cmd = "unknown" // not echoed: it came off the wire
	}
	out := "ok"
	if e.Err != nil {
		out = "refused: " + e.Err.Error()
	}
	desk := e.Desktop
	if desk == "" {
		desk = "-"
	}
	return fmt.Sprintf("%s %s by %s session=%d desktop=%s %s", e.Time.UTC().Format(time.RFC3339), cmd, who, e.Session, desk, out)
}

func knownCommand(c string) bool {
	switch c {
	case CmdHello, CmdFrame, CmdPointer, CmdKey, CmdText, CmdSAS, CmdEnd, CmdAgentAllow, CmdAgentEnd, CmdStart, CmdPair, CmdPasskeyAdd, CmdRevoke:
		return true
	}
	return false
}

// maxMessage bounds what the relay may hand us in one message, and MaxWire
// what we send: both relays and a device read at most 1 MiB a message.
const (
	maxMessage = 1 << 20
	MaxWire    = 1<<20 - 4<<10
)

// actQueue is how many acts may wait while one is being done. The relay
// socket keeps being read meanwhile (pings, handshakes); past this an act is
// answered busy.
const actQueue = 16

// Host serves the helper's relay channel: the owner handshake, then acts.
type Host struct {
	Key      ed25519.PrivateKey // the helper's own identity, minted at install
	Gate     *Gate
	Exec     Executor
	Notices  *NoticeBook // nil = memory only
	Passkeys *Passkeys   // the owner devices' passkeys
	Pairs    *PairBook   // the pairing window an administrator opened
	RP       RP          // the site passkeys are made for, pinned at install
	Relay    string      // ws(s) base URL
	Version  string
	Hostname string
	SAS      bool // Ctrl+Alt+Del turned on at install
	Log      func(Entry)
	Now      func() time.Time // nil = time.Now

	// Banner is shown while a control session is on; nil = none (tests).
	Banner Banner
	// Labels name pinned devices by fingerprint (Config.DeviceLabels).
	Labels map[string]string
	// SaveOwners stores the devices left after a revoke (SaveOwners on the
	// config); nil = revoke is refused, as nothing would keep it.
	SaveOwners func(left []ed25519.PublicKey) error

	acts chan queued

	mu         sync.Mutex
	sessionKey []byte      // the channel's key, given to each owner at the handshake
	box        *crypto.Box // under sessionKey
	rekey      bool        // a revoke was taken: new channel key once its answer is sent
	conn       *websocket.Conn
	ctl        control     // the live control session, its sessions, its counts
	shakes     []time.Time // owner handshakes in the last second

	bannerMu    sync.Mutex // orders Banner calls
	bannerShown string     // what the Banner was last told; "" = hidden

	sent      func(Reply) // tests: sees each reply and notice sent
	afterGate func()      // tests: runs after an act is taken, before it is done
}

// queued is an act waiting to be done, with the control session it came
// in ("" for none).
type queued struct {
	env     Envelope
	session string
	stop    chan struct{} // not an act: the banner's Stop, closed once done
}

// Channel is the helper's relay channel id, derived from its key the way a
// machine channel's is from the machine key.
func (h *Host) Channel() string {
	return crypto.DeriveDirectoryID(h.Key.Public().(ed25519.PublicKey))
}

func (h *Host) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Host) log(e Entry) {
	if e.Time.IsZero() {
		e.Time = h.now()
	}
	if h.Log != nil {
		h.Log(e)
	}
}

func (h *Host) book() *NoticeBook {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Notices == nil {
		h.Notices = OpenNotices("", nil)
	}
	return h.Notices
}

// Run serves until stop closes, reconnecting with a growing pause. It
// returns an error only when it cannot serve at all.
func (h *Host) Run(stop <-chan struct{}) error {
	if err := h.newChannelKey(); err != nil {
		return err
	}
	h.acts = make(chan queued, actQueue)
	go h.doActs(stop)
	// Sessions end on their own clock, connected or not, so the banner
	// never outlives a session because the relay went away; and the
	// session ends when the helper stops.
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				h.endSession(EvEnded, "(the helper stopped)", h.now())
				return
			case <-t.C:
				h.Expire()
			}
		}
	}()
	pause := time.Second
	for {
		started := time.Now()
		err := h.serveOnce(stop)
		select {
		case <-stop:
			return nil
		default:
		}
		if time.Since(started) > time.Minute {
			pause = time.Second
		}
		h.log(Entry{Note: "relay connection ended: " + errText(err)})
		select {
		case <-stop:
			return nil
		case <-time.After(pause):
		}
		pause = min(2*pause, 30*time.Second)
	}
}

// newChannelKey makes the channel's key: at start, and after a revoke.
func (h *Host) newChannelKey() error {
	key, err := crypto.NewSessionKey()
	if err != nil {
		return err
	}
	box, err := crypto.NewBox(key)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.sessionKey, h.box, h.rekey = key, box, false
	h.mu.Unlock()
	return nil
}

func errText(err error) string {
	if err == nil {
		return "closed"
	}
	return err.Error()
}

// serveOnce holds one relay connection until it drops or stop closes.
func (h *Host) serveOnce(stop <-chan struct{}) error {
	d := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	conn, _, err := d.Dial(RelayChannelURL(h.Relay, h.Channel()), nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetReadLimit(maxMessage)
	if err := conn.WriteJSON(protocol.Message{Type: protocol.TypeAuth, Token: crypto.DirectoryToken(h.Key)}); err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	var ok protocol.Message
	if err := conn.ReadJSON(&ok); err != nil {
		return err
	}
	if ok.Type != protocol.TypeAuthOK {
		return fmt.Errorf("relay refused the helper: %s", ok.Type)
	}
	_ = conn.SetReadDeadline(time.Time{})
	h.mu.Lock()
	h.conn = conn
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.conn = nil
		h.mu.Unlock()
	}()

	done := make(chan struct{})
	defer close(done)
	go h.tick(conn, stop, done)
	for {
		var msg protocol.Message
		if err := conn.ReadJSON(&msg); err != nil {
			return err
		}
		switch msg.Type {
		case protocol.TypeOwnerInit:
			h.ownerInit(msg)
		case protocol.TypeHelperAct:
			h.queue(msg.Data)
		}
		// Anything else (presence, pongs, other types) is not for the
		// helper: ignored.
	}
}

// tick keeps the socket alive, ends what has run out, and closes the
// socket when stop closes.
func (h *Host) tick(conn *websocket.Conn, stop, done <-chan struct{}) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	pinged := time.Now()
	for {
		select {
		case <-done:
			return
		case <-stop:
			_ = conn.Close()
			return
		case <-t.C:
			if time.Since(pinged) >= 20*time.Second {
				h.write(protocol.Message{Type: protocol.TypePing})
				pinged = time.Now()
			}
		}
	}
}

func (h *Host) write(msg protocol.Message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conn == nil {
		return
	}
	_ = h.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = h.conn.WriteJSON(msg)
}

func (h *Host) channelBox() *crypto.Box {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.box
}

// wire seals a reply into the message that goes to the relay: in the
// channel's box, and first in the session's when it answers an act of a
// control session.
func (h *Host) wire(r Reply, session string) ([]byte, error) {
	box := h.channelBox()
	if box == nil {
		return nil, errors.New("not serving")
	}
	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	if session != "" {
		sbox := h.sessionBox(session)
		if sbox == nil {
			return nil, errors.New("the session has ended")
		}
		sealed, err := sbox.Encrypt(b)
		if err != nil {
			return nil, err
		}
		if b, err = json.Marshal(sealedReply{Session: session, Sealed: sealed}); err != nil {
			return nil, err
		}
	}
	data, err := box.Encrypt(b)
	if err != nil {
		return nil, err
	}
	return json.Marshal(protocol.Message{Type: protocol.TypeHelperAct, Data: data})
}

var errTooBig = errors.New("the answer is too large to send")

// send writes a reply, and says whether it was written.
func (h *Host) send(r Reply, session string) error {
	if h.sent != nil {
		h.sent(r)
	}
	raw, err := h.wire(r, session) // not serving yet: an error, and nobody to tell
	if err == nil && len(raw) > MaxWire {
		// Over the relay's limit the relay would drop us: say so instead.
		raw, err = h.wire(Reply{ReqID: r.ReqID, Error: errTooBig.Error(), Result: Result{Desktop: r.Desktop, Session: r.Session}}, session)
	}
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conn == nil {
		return errors.New("not connected")
	}
	_ = h.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return h.conn.WriteMessage(websocket.TextMessage, raw)
}

// ownerInit answers an owner handshake from a pinned device only: the same
// exchange as the machine channel's (handleOwnerInit in the client), over
// the plain transcript, signed with the helper's key. Silent on every
// failure. Then the device is sent the notices it has not had.
func (h *Host) ownerInit(msg protocol.Message) {
	exID, err := crypto.ParseExID(msg.ExID)
	if err != nil {
		return
	}
	viewerEph, err := base64.StdEncoding.DecodeString(msg.Data)
	if err != nil || len(viewerEph) != crypto.PubKeyBytes {
		return
	}
	devicePub, err := base64.StdEncoding.DecodeString(msg.DevicePub)
	if err != nil || len(devicePub) != ed25519.PublicKeySize {
		return
	}
	sig, err := base64.StdEncoding.DecodeString(msg.DeviceSig)
	if err != nil {
		return
	}
	channel := h.Channel()
	if !crypto.VerifyOwner(devicePub, crypto.OwnerClientTranscript(channel, viewerEph, devicePub), sig) {
		return
	}
	if !h.Gate.IsOwner(devicePub) {
		return
	}
	// Counted only once the signature is a pinned owner's: anyone can join
	// the channel and send handshakes, and a stranger's must not use up
	// the owners' allowance. What it bounds is the work after this point.
	if !h.takeShake() {
		return
	}
	peer, err := crypto.PeerPublicKey(viewerEph)
	if err != nil {
		return
	}
	eph, err := crypto.NewEphemeralKey()
	if err != nil {
		return
	}
	shared, err := eph.ECDH(peer)
	if err != nil {
		return
	}
	agentEph := eph.PublicKey().Bytes()
	helperPub := h.Key.Public().(ed25519.PublicKey)
	machineSig := crypto.SignOwner(h.Key, crypto.OwnerServerTranscript(channel, viewerEph, agentEph, devicePub, helperPub))
	h.mu.Lock()
	sessionKey := h.sessionKey
	h.mu.Unlock()
	wrapped, err := crypto.WrapSessionKey(shared, exID, sessionKey)
	if err != nil {
		return
	}
	h.write(protocol.Message{
		Type:       protocol.TypeOwnerResp,
		ExID:       msg.ExID,
		Data:       base64.StdEncoding.EncodeToString(agentEph),
		MachinePub: base64.StdEncoding.EncodeToString(helperPub),
		MachineSig: base64.StdEncoding.EncodeToString(machineSig),
		Wrap:       base64.StdEncoding.EncodeToString(wrapped),
	})
	h.tellUntold(ID(devicePub))
}

// takeShake allows 16 pinned owners' handshakes a second: each costs an
// ECDH, a signature and a key wrap.
func (h *Host) takeShake() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	keep := h.shakes[:0]
	for _, t := range h.shakes {
		if now.Sub(t) < time.Second {
			keep = append(keep, t)
		}
	}
	h.shakes = keep
	if len(h.shakes) >= 16 {
		return false
	}
	h.shakes = append(h.shakes, now)
	return true
}

// queue opens an act and hands it to doActs, so the relay socket is read on
// while the machine does it. Something that does not open under the channel
// key (and, in a control session, under the session's) gets no answer: the
// relay can carry a message, not write one.
func (h *Host) queue(data string) {
	box := h.channelBox()
	if box == nil || data == "" {
		return
	}
	plain, err := box.Decrypt(data)
	if err != nil {
		return
	}
	var env Envelope
	if err := json.Unmarshal(plain, &env); err != nil {
		return
	}
	q, ok := h.open(env)
	if !ok {
		if env.Session != "" && h.sessionBox(env.Session) == nil {
			// Said, rather than left to time out: the page starts again.
			// Nothing else is in it (the act itself could not be opened).
			_ = h.send(Reply{Ended: env.Session, Error: ErrSessionEnded.Error()}, "")
		}
		return
	}
	select {
	case h.acts <- q:
	default:
		_ = h.send(Reply{ReqID: q.env.ReqID, Error: ErrBusy.Error()}, q.session)
	}
}

// open takes a control session's act out of its seal; an act outside any
// session is as it came.
func (h *Host) open(env Envelope) (queued, bool) {
	if env.Session == "" {
		return queued{env: env}, true
	}
	sbox := h.sessionBox(env.Session)
	if sbox == nil {
		return queued{}, false // ended, or never was: nothing to answer in
	}
	plain, err := sbox.Decrypt(env.Sealed)
	if err != nil {
		return queued{}, false
	}
	var inner Envelope
	if err := json.Unmarshal(plain, &inner); err != nil || inner.Session != "" {
		return queued{}, false
	}
	return queued{env: inner, session: env.Session}, true
}

// doActs does queued acts one at a time, in order.
func (h *Host) doActs(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case q := <-h.acts:
			if q.stop != nil {
				h.stopLocal()
				close(q.stop)
				continue
			}
			reply := h.Handle(q.env.Act, q.session)
			reply.ReqID = q.env.ReqID
			s := q.session
			if s != "" && h.sessionBox(s) == nil {
				// The act ended its session (end, or it ran out): the answer
				// carries nothing of the screen, and the session's key is gone.
				s, reply.Result = "", Result{}
			}
			_ = h.send(reply, s)
			h.afterReply()
		}
	}
}
