// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"reminal/internal/config"
	"reminal/internal/crypto"
	"reminal/internal/protocol"
	"reminal/internal/session"
)

// A request_secret rig: a real session agent (its reader, its control
// socket) on a local relay, and a test viewer that connects as an enrolled
// owner device over the owner handshake with sealed frames, as the web
// viewer does, and answers asks.

type secretRig struct {
	t       *testing.T
	a       *Agent
	dev     ed25519.PrivateKey
	machine ed25519.PublicKey
	v       *secretViewer
	lastEph *ecdh.PrivateKey
}

type secretViewer struct {
	t     *testing.T
	conn  *websocket.Conn
	box   *crypto.Box
	seal  viewerSeal
	sid   string
	mu    sync.Mutex
	asks  chan protocol.SecretAsk
	dones chan protocol.SecretDone
	// doneRaw is each secret_done as it came (decrypted from the session key).
	doneRaw chan []byte
	// pending is the last ask's outcome (rig.ask), read when no ask came,
	// to say why.
	pending chan SecretResult
	raw     chan []byte // every sealed frame this viewer wrote, for replays
}

// secretRigHome isolates HOME as isolateHome does, in a folder with a short
// name: the session's control socket is ~/.reminal/agent-<pid>.sock, and a
// unix socket's path may be at most 104-108 bytes. Under t.TempDir() (the
// test's whole name, then a long TMPDIR such as a CI's) it was past that:
// the session could not listen and no ask could be made.
func secretRigHome(t *testing.T) {
	t.Helper()
	home, err := os.MkdirTemp("", "rs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv("REMINAL_OWNERS_DIR", filepath.Join(home, "etc-reminal"))
	forgetSessionCount(t)
}

func newSecretRig(t *testing.T) *secretRig {
	t.Helper()
	secretRigHome(t)
	startTestRelay(t)
	pub, dev, _ := ed25519.GenerateKey(rand.Reader)
	if _, _, err := AddOwner(ownerID(pub), "test phone"); err != nil {
		t.Skipf("cannot enrol an owner here: %v", err)
	}
	machine, err := MachinePub()
	if err != nil {
		t.Fatal(err)
	}
	key, err := crypto.NewSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	box, _ := crypto.NewBox(key)
	sid := "SECRT234"
	cwd := t.TempDir()
	a := &Agent{sessionID: sid, sessionKey: key, box: box, buf: newScrollback(scrollbackBytes), name: "work", cwd: cwd, startedAt: time.Now()}
	// The test process is this session's process.
	if err := session.WriteActive(session.Active{ID: sid, Name: "work", PID: os.Getpid(), Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	conn, _, err := websocket.DefaultDialer.Dial(config.SessionWS(sid, string(protocol.RoleAgent)), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.WriteJSON(protocol.Message{Type: protocol.TypeAuth, Token: "AGENT-TOKEN-SECRET"})
	var ok protocol.Message
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := conn.ReadJSON(&ok); err != nil || ok.Type != protocol.TypeAuthOK {
		t.Fatalf("agent auth: %v %q", err, ok.Type)
	}
	a.currentConnMu.Lock()
	a.currentConn = conn
	a.currentConnMu.Unlock()
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		_ = a.runReader(conn, make(chan uint64, 1))
	}()
	stop := a.listenControl()
	// listenControl says nothing when it cannot listen: the rig does.
	if sock, err := controlSockPath(os.Getpid()); err != nil {
		t.Fatal(err)
	} else if _, err := os.Stat(sock); err != nil {
		t.Fatalf("the session's control socket is not there (%d bytes: %s): %v", len(sock), sock, err)
	}
	// Registered before anything the test adds, so it runs after the test's
	// own cleanups and before the HOME folder (registered first, in
	// secretRigHome) is removed: nothing of the session writes there after.
	t.Cleanup(func() {
		// Its viewers' sockets are closed by then (their cleanups run
		// first): the session is let see them leave before it stops, as a
		// real one does ("Last viewer disconnected"). Every rig ends the
		// same way, so a test whose stdout is still swapped by then (a
		// capture given back before the session's reader stopped) races
		// every time, not now and then. Read from its record on disk, not
		// its fields: a lock the reader takes before it prints would order
		// this goroutine's earlier writes before that print, and hide the
		// race this is here to show.
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if act, err := session.ReadActiveByID(sid); err != nil || act == nil || act.Viewers == 0 {
				break
			}
		}
		conn.Close()
		<-readerDone          // no message is acted on after this
		a.secrets.work.Wait() // the answer handlers it started
		a.endSecrets()        // the open ask ended, every finish written
		stop()                // the control socket's accept loop returned, its name gone
	})
	r := &secretRig{t: t, a: a, dev: dev, machine: machine}
	r.v = r.connectViewer(dev)
	return r
}

// connectViewer joins as the owner device priv.
func (r *secretRig) connectViewer(priv ed25519.PrivateKey) *secretViewer {
	t := r.t
	sid := r.a.sessionID
	conn, _, err := websocket.DefaultDialer.Dial(config.SessionWS(sid, string(protocol.RoleViewer)), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.WriteJSON(protocol.Message{Type: protocol.TypeAuth})
	pub := priv.Public().(ed25519.PublicKey)
	eph, _ := crypto.NewEphemeralKey()
	exHex, exID, _ := crypto.NewExID()
	vEph := eph.PublicKey().Bytes()
	_ = conn.WriteJSON(protocol.Message{
		Type: protocol.TypeOwnerInit, ExID: exHex,
		Data:      base64.StdEncoding.EncodeToString(vEph),
		DevicePub: base64.StdEncoding.EncodeToString(pub),
		DeviceSig: base64.StdEncoding.EncodeToString(crypto.SignOwner(priv, crypto.OwnerClientTranscript(sid, vEph, pub))),
		FramesSig: base64.StdEncoding.EncodeToString(crypto.SignOwner(priv, crypto.OwnerClientTranscriptFor(sid, vEph, pub, true))),
		Frames:    1,
	})
	v := &secretViewer{t: t, conn: conn, sid: sid, asks: make(chan protocol.SecretAsk, 16), dones: make(chan protocol.SecretDone, 16), doneRaw: make(chan []byte, 16), raw: make(chan []byte, 64)}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_ = conn.SetReadDeadline(deadline)
		var m protocol.Message
		if err := conn.ReadJSON(&m); err != nil {
			t.Fatalf("viewer: no own_resp: %v", err)
		}
		if m.Type != protocol.TypeOwnerResp {
			continue
		}
		aEph, _ := base64.StdEncoding.DecodeString(m.Data)
		mp, _ := base64.StdEncoding.DecodeString(m.MachinePub)
		ms, _ := base64.StdEncoding.DecodeString(m.MachineSig)
		bound, ok := ownerAnswerVerifies(sid, vEph, aEph, pub, mp, ms, m.Seal)
		if !ok || !bound {
			t.Fatal("viewer: machine signature")
		}
		peer, _ := crypto.PeerPublicKey(aEph)
		shared, _ := eph.ECDH(peer)
		wrapped, _ := base64.StdEncoding.DecodeString(m.Wrap)
		sk, err := crypto.UnwrapSessionKey(shared, exID, wrapped)
		if err != nil {
			t.Fatal(err)
		}
		v.box, _ = crypto.NewBox(sk)
		v.seal, err = newViewerSeal(sk, shared, exID, m.Seal)
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	_ = conn.SetReadDeadline(time.Time{})
	readDone := make(chan struct{})
	go func() { defer close(readDone); v.read() }()
	t.Cleanup(func() { conn.Close(); <-readDone })
	return v
}

func (v *secretViewer) read() {
	seen := map[string]bool{}
	for {
		var m protocol.Message
		if err := v.conn.ReadJSON(&m); err != nil {
			return
		}
		v.mu.Lock()
		in, ok, _ := v.seal.in(v.box, m)
		v.mu.Unlock()
		if !ok || m.Type != protocol.TypeSealed {
			continue
		}
		pt, err := v.box.Decrypt(in.Data)
		if err != nil {
			continue
		}
		switch in.Type {
		case protocol.TypeSecretAsk:
			var ask protocol.SecretAsk
			// An ask comes again when a viewer joins (the owner handshake
			// re-sends the open one, and under load that can land after the
			// ask was first sent): a viewer takes each id once (WIRE.md).
			if json.Unmarshal(pt, &ask) == nil && !seen[ask.ID] {
				seen[ask.ID] = true
				select { // never blocks the reader: its end is waited for
				case v.asks <- ask:
				default:
				}
			}
		case protocol.TypeSecretDone:
			var d protocol.SecretDone
			if json.Unmarshal(pt, &d) == nil {
				select {
				case v.dones <- d:
				default:
				}
				select {
				case v.doneRaw <- pt:
				default:
				}
			}
		}
	}
}

// send writes payload as a sealed message of type t (sealed false: the
// unsealed earlier form) and returns the frame.
func (v *secretViewer) send(t protocol.MessageType, payload any, sealed bool) []byte {
	b, _ := json.Marshal(payload)
	enc, _ := v.box.Encrypt(b)
	msg := protocol.Message{Type: t, Data: enc}
	var frame []byte
	if sealed {
		v.mu.Lock()
		frame, _ = v.seal.out(v.box, msg)
		v.mu.Unlock()
	} else {
		frame, _ = json.Marshal(msg)
	}
	_ = v.conn.WriteMessage(websocket.TextMessage, frame)
	return frame
}

func (v *secretViewer) nextAsk() protocol.SecretAsk {
	select {
	case a := <-v.asks:
		return a
	case <-time.After(5 * time.Second):
		select {
		case res := <-v.pending:
			v.t.Fatalf("no secret_ask reached the viewer; the ask returned %+v", res)
		default:
			v.t.Fatal("no secret_ask reached the viewer; the ask is still waiting")
		}
	}
	return protocol.SecretAsk{}
}

func (v *secretViewer) nextDone(d time.Duration) (protocol.SecretDone, bool) {
	select {
	case x := <-v.dones:
		return x, true
	case <-time.After(d):
		return protocol.SecretDone{}, false
	}
}

// checkAsk verifies an ask as the viewer must (machine signature over its
// hash) and returns the hash.
func (r *secretRig) checkAsk(ask protocol.SecretAsk) []byte {
	sig, _ := base64.StdEncoding.DecodeString(ask.MachineSig)
	h, err := secretAskHash(ask)
	if err != nil || !ed25519.Verify(r.machine, secretAskSigMsg(r.a.sessionID, h), sig) {
		r.t.Fatal("the ask's machine signature does not verify")
	}
	return h
}

func (r *secretRig) proof(priv ed25519.PrivateKey, action string) protocol.SecretProof {
	p := signAction(r.t, priv, r.a.sessionID, action, time.Now().Unix())
	return protocol.SecretProof(p)
}

// answer encrypts value to ask and sends it with the owner's proof.
func (r *secretRig) answer(v *secretViewer, ask protocol.SecretAsk, value []byte) protocol.SecretAnswer {
	h := r.checkAsk(ask)
	pub, _ := base64.StdEncoding.DecodeString(ask.Pub)
	eph, _ := ecdhGen()
	r.lastEph = eph // what this device reads its output_ct with
	epk, ct, err := sealSecretFrom(eph, pub, h, value)
	if err != nil {
		r.t.Fatal(err)
	}
	ans := protocol.SecretAnswer{ID: ask.ID, Epk: base64.StdEncoding.EncodeToString(epk), Ct: base64.StdEncoding.EncodeToString(ct),
		Proof: r.proof(r.dev, secretAnswerAction(ask.ID, h, epk, ct))}
	v.send(protocol.TypeSecretAnswer, ans, true)
	return ans
}

// ask runs RequestSecret on its own goroutine, as an agent's call does.
func (r *secretRig) ask(req SecretReq) chan SecretResult {
	out := make(chan SecretResult, 1)
	go func() {
		res, err := RequestSecret(r.a.sessionID, req)
		if err != nil {
			res = SecretResult{Status: "error", Message: err.Error()}
		}
		out <- res
	}()
	r.v.pending = out
	return out
}

func waitResult(t *testing.T, ch chan SecretResult) SecretResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(20 * time.Second):
		t.Fatal("the ask never returned")
	}
	return SecretResult{}
}

func canary(t *testing.T) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "CANARY" + strings.ToUpper(base64.RawURLEncoding.EncodeToString(b[:]))
}

func ecdhGen() (*ecdh.PrivateKey, error) { return ecdh.X25519().GenerateKey(rand.Reader) }
