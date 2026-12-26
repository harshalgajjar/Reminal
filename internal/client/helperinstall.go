// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"reminal/internal/crypto"
	"reminal/internal/protocol"
)

// helperInstallStage is one step of a full-control setup as the Host
// panel's card is told it (protocol.TypeHelperInstall): asking (the PC asks
// the person there to allow it), done (CodeWrap: the pairing code the setup
// ends with, for the card to pair with by itself), declined (No at that
// prompt, or its window closed), busy (a setup already waits here), failed
// (Error says why), unsupported (no full control on this OS) or installed
// (full control is set up here already and no code waits for this device:
// no setup is run); to a pending ask, done or none (no code waits). ReqID
// is the request's, so the page that asked knows its own among every
// owner's on the channel.
type helperInstallStage struct {
	ReqID string `json:"req_id,omitempty"`
	Stage string `json:"stage"`
	// CodeWrap is the code, wrapped for the request's seal_pub alone (every
	// viewer of the channel hears each step, and so would anything else
	// holding the same device key).
	CodeWrap *codeWrap `json:"code_wrap,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// codeWrap is a pairing code wrapped for an X25519 key the page made for
// one request: crypto.WrapSessionKey over an exchange with that key (the
// owner handshake's wrap), of the code padded with NULs to 32 bytes.
type codeWrap struct {
	Eph  string `json:"eph"`   // base64 X25519 public key of this side
	ExID string `json:"ex_id"` // hex
	Wrap string `json:"wrap"`  // base64
}

// wrapCode wraps code for sealPub (base64 X25519 public key).
func wrapCode(code, sealPub string) (*codeWrap, error) {
	raw, err := base64.StdEncoding.DecodeString(sealPub)
	if err != nil {
		return nil, err
	}
	peer, err := crypto.PeerPublicKey(raw)
	if err != nil {
		return nil, err
	}
	if len(code) > 32 {
		return nil, errors.New("pairing code too long")
	}
	eph, err := crypto.NewEphemeralKey()
	if err != nil {
		return nil, err
	}
	shared, err := eph.ECDH(peer)
	if err != nil {
		return nil, err
	}
	exHex, exID, err := crypto.NewExID()
	if err != nil {
		return nil, err
	}
	var padded [32]byte
	copy(padded[:], code)
	w, err := crypto.WrapSessionKey(shared, exID, padded[:])
	if err != nil {
		return nil, err
	}
	return &codeWrap{Eph: base64.StdEncoding.EncodeToString(eph.PublicKey().Bytes()), ExID: exHex, Wrap: base64.StdEncoding.EncodeToString(w)}, nil
}

var (
	// helperInstallOS is the OS the setup is for (tests stand in another).
	helperInstallOS = runtime.GOOS
	// helperInstallCap ends a setup nobody at the PC answers.
	helperInstallCap = 10 * time.Minute
	// helperSetup runs the setup (HelperSetup; tests stand in another).
	helperSetup = HelperSetup
	// helperTakePending takes a code a setup left (TakePendingHelperCode).
	helperTakePending = TakePendingHelperCode
	// helperInstalled says whether full control is set up here already.
	helperInstalled = func() bool { return HelperInstalledID() != "" }
	// helperInstalling is set while a setup runs on this machine.
	helperInstalling atomic.Bool
)

// handleHelperInstall runs full control's setup on this PC for an owner
// who pressed the Host panel's "Set up full control", and tells the
// machine channel each step. It runs long (until the person at the PC
// answers the administrator prompt), so its caller puts it on its own
// goroutine.
func (a *Agent) handleHelperInstall(conn *websocket.Conn, data string) {
	if a.box == nil {
		return
	}
	a.helperInstall(data, func(s helperInstallStage) { a.sendWindowMsg(conn, protocol.TypeHelperInstall, s) })
}

// helperInstall is handleHelperInstall's work, each step given to say.
//
// The setup changes the PC as its administrator, and its last step carries
// the pairing code, so it is the machine channel's alone (dirChannelOnly):
// that channel's key is held only by this machine's owners, where a
// session's is shared with every PIN guest, and a step is told to every
// viewer of the channel. The request must prove, too, that it is an owner
// device's, for this action, once. The page gives nothing else: the setup
// is this binary's own, and it asks the person at the PC before it changes
// anything.
func (a *Agent) helperInstall(data string, say func(helperInstallStage)) {
	var req struct {
		ReqID string     `json:"req_id"`
		Proof ownerProof `json:"proof"`
		// Pending asks only for a code a setup run here (an elevated
		// `reminal add owner`) left for the page: answered done or none,
		// and never a setup.
		Pending bool `json:"pending"`
		// CredID is the passkey the page made before it asked (its
		// credential id, base64url): the code a setup makes may register
		// that one only. SealPub is an X25519 key the page made for this
		// request: the code goes back wrapped for it alone.
		CredID  string `json:"cred_id"`
		SealPub string `json:"seal_pub"`
	}
	if data != "" {
		if pt, err := a.box.Decrypt(data); err == nil {
			_ = json.Unmarshal(pt, &req)
		}
	}
	tell := say
	say = func(s helperInstallStage) { s.ReqID = req.ReqID; tell(s) }
	if why := a.verifyOwnerAction(req.Proof, "helper_install"); why != "" {
		say(helperInstallStage{Stage: "failed", Error: why})
		return
	}
	// The passkey first, and a key to wrap the code for: a page without
	// them is an older one, and gets no code in the clear.
	if !validCredID(req.CredID) {
		say(helperInstallStage{Stage: "failed", Error: "update this page: it must make its passkey before it asks"})
		return
	}
	if raw, err := base64.StdEncoding.DecodeString(req.SealPub); err != nil || len(raw) != 32 {
		say(helperInstallStage{Stage: "failed", Error: "update this page: it gave no key for the code"})
		return
	}
	done := func(code string) {
		w, err := wrapCode(code, req.SealPub)
		if err != nil {
			say(helperInstallStage{Stage: "failed", Error: "the code could not be wrapped for this page: " + err.Error()})
			return
		}
		say(helperInstallStage{Stage: "done", CodeWrap: w})
	}
	// The code is for the device that asked: verified just above, so its
	// key reads.
	pub, _ := base64.StdEncoding.DecodeString(req.Proof.DevicePub)
	asker := ownerID(ed25519.PublicKey(pub))
	// A setup already run here left its code for this device: that is the
	// answer, to a press too (no second setup).
	if code, ok := helperTakePending(asker); ok {
		done(code)
		return
	}
	if req.Pending {
		say(helperInstallStage{Stage: "none"})
		return
	}
	if helperInstallOS != "windows" {
		say(helperInstallStage{Stage: "unsupported"})
		return
	}
	// Set up already: no second setup (its code is made at the computer,
	// with reminal helper pair).
	if helperInstalled() {
		say(helperInstallStage{Stage: "installed"})
		return
	}
	if !helperInstalling.CompareAndSwap(false, true) {
		say(helperInstallStage{Stage: "busy"})
		return
	}
	defer helperInstalling.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), helperInstallCap)
	defer cancel()
	code, err := helperSetup(ctx, true, asker, req.CredID, func() { say(helperInstallStage{Stage: "asking"}) })
	switch {
	case errors.Is(err, ErrHelperSetupDeclined):
		say(helperInstallStage{Stage: "declined"})
	case errors.Is(err, ErrHelperSetupBusy):
		say(helperInstallStage{Stage: "busy"}) // another setup, run by hand here
	case errors.Is(err, ErrHelperWindowsOnly):
		say(helperInstallStage{Stage: "unsupported"})
	case ctx.Err() != nil:
		say(helperInstallStage{Stage: "failed", Error: "nobody answered on this computer in time"})
	case err != nil:
		say(helperInstallStage{Stage: "failed", Error: err.Error()})
	default:
		done(code)
	}
}

// validCredID: a WebAuthn credential id as base64url without padding,
// 16 to 1023 bytes.
func validCredID(s string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && len(raw) >= 16 && len(raw) < 1024
}
