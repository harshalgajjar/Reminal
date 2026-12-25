// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"reminal/internal/crypto"
	"reminal/internal/helper"
	"reminal/internal/protocol"
)

// The owner's side of the Windows helper (internal/helper): sign an act
// with this device's owner key and send it over the helper's own channel.
// The channel is opened with the same owner handshake as a machine's, the
// helper's key standing in for the machine key, so its answer is checked
// against the helper id the owner was given at install.
//
// Full control itself (frames, input) needs a control session, started
// with the device's passkey from the page; this side can hold one (Open)
// when given the start's answer and the page key it named.

// HelperTimeout bounds one exchange with a helper, dial included.
const HelperTimeout = 15 * time.Second

// SignHelperAct makes an act for the helper named by helperID, signed by
// this device. actor is "" for the owner, or helper.AgentActor(name).
func SignHelperAct(helperID, command, args, actor string) (helper.Act, error) {
	helperPub, err := helper.ParseID(helperID)
	if err != nil {
		return helper.Act{}, err
	}
	device, err := loadOrCreateDeviceKey()
	if err != nil {
		return helper.Act{}, err
	}
	return helper.Sign(device, helperPub, command, args, actor, time.Now())
}

// HelperRevokeArgs are a revoke's arguments for the device deviceID.
func HelperRevokeArgs(deviceID string) (string, error) {
	k, err := helper.ParseID(deviceID)
	if err != nil {
		return "", fmt.Errorf("device: %v", err)
	}
	b, err := json.Marshal(struct {
		Device string `json:"device"`
	}{helper.ID(k)})
	return string(b), err
}

// HelperDevice is this device's owner key, for acts made by hand (a pair
// act's registration challenge needs the nonce and time first).
func HelperDevice() (ed25519.PrivateKey, error) { return loadOrCreateDeviceKey() }

// HelperConn is one connection to a helper's channel.
type HelperConn struct {
	conn     *dirConn
	box      *crypto.Box
	sessions map[string]*crypto.Box
	onNotice func(string)
}

// DialHelper opens the helper's channel as this owner device. Notices the
// helper sends on the way go to onNotice.
func DialHelper(helperID string, onNotice func(string)) (*HelperConn, error) {
	helperPub, err := helper.ParseID(helperID)
	if err != nil {
		return nil, err
	}
	conn, box, err := dialDirectoryOwner(ed25519.PublicKey(helperPub), HelperTimeout)
	if err != nil {
		return nil, fmt.Errorf("helper: %w", err)
	}
	return &HelperConn{conn: conn, box: box, sessions: map[string]*crypto.Box{}, onNotice: onNotice}, nil
}

func (c *HelperConn) Close() { c.conn.Close() }

// Open keeps the control session a start answered with, opened with the
// page key the start named.
func (c *HelperConn) Open(o *helper.SessionOpen, page *ecdh.PrivateKey) error {
	if o == nil {
		return errors.New("helper: the start was not answered with a session")
	}
	eph, err1 := base64.StdEncoding.DecodeString(o.Eph)
	wrap, err2 := base64.StdEncoding.DecodeString(o.Wrap)
	exID, err3 := crypto.ParseExID(o.ExID)
	if err1 != nil || err2 != nil || err3 != nil {
		return errors.New("helper: the session could not be read")
	}
	peer, err := crypto.PeerPublicKey(eph)
	if err != nil {
		return err
	}
	shared, err := page.ECDH(peer)
	if err != nil {
		return err
	}
	key, err := crypto.UnwrapSessionKey(shared, exID, wrap)
	if err != nil {
		return errors.New("helper: the session key could not be opened")
	}
	box, err := crypto.NewBox(key)
	if err != nil {
		return err
	}
	c.sessions[o.ID] = box
	return nil
}

// Send sends one act, in session ("" for none), and waits for its answer.
func (c *HelperConn) Send(a helper.Act, session string) (helper.Reply, error) {
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return helper.Reply{}, err
	}
	reqID := hex.EncodeToString(id)
	env := helper.Envelope{ReqID: reqID, Act: a}
	if session != "" {
		sbox := c.sessions[session]
		if sbox == nil {
			return helper.Reply{}, errors.New("helper: no such session here")
		}
		inner, err := json.Marshal(env)
		if err != nil {
			return helper.Reply{}, err
		}
		sealed, err := sbox.Encrypt(inner)
		if err != nil {
			return helper.Reply{}, err
		}
		env = helper.Envelope{Session: session, Sealed: sealed}
	}
	b, err := json.Marshal(env)
	if err != nil {
		return helper.Reply{}, err
	}
	data, err := c.box.Encrypt(b)
	if err != nil {
		return helper.Reply{}, err
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(HelperTimeout))
	if err := writeDir(c.conn, protocol.Message{Type: protocol.TypeHelperAct, Data: data}); err != nil {
		return helper.Reply{}, err
	}
	for {
		var msg protocol.Message
		if err := readDir(c.conn, &msg); err != nil {
			return helper.Reply{}, fmt.Errorf("helper: no answer: %w", err)
		}
		if msg.Type != protocol.TypeHelperAct {
			continue
		}
		r, ok := c.open(msg.Data)
		if !ok {
			continue
		}
		if r.Notice != "" && r.ReqID == "" {
			if c.onNotice != nil {
				c.onNotice(r.Notice)
			}
			continue
		}
		if session != "" && r.Ended == session {
			delete(c.sessions, session)
			return r, helper.ErrSessionEnded
		}
		if r.ReqID != reqID {
			continue // another owner's answer on the same channel
		}
		return r, nil
	}
}

// open reads an answer: in the channel's box, and in a session's when it
// answers an act of a session this side holds.
func (c *HelperConn) open(data string) (helper.Reply, bool) {
	plain, err := c.box.Decrypt(data)
	if err != nil {
		return helper.Reply{}, false
	}
	var sealed struct {
		Session string `json:"session"`
		Sealed  string `json:"sealed"`
	}
	if json.Unmarshal(plain, &sealed) == nil && sealed.Session != "" {
		sbox := c.sessions[sealed.Session]
		if sbox == nil {
			return helper.Reply{}, false // another page's session
		}
		if plain, err = sbox.Decrypt(sealed.Sealed); err != nil {
			return helper.Reply{}, false
		}
	}
	var r helper.Reply
	if json.Unmarshal(plain, &r) != nil {
		return helper.Reply{}, false
	}
	return r, true
}

// SendHelperActs sends acts to a helper in order, outside any session, each
// answered before the next goes, and returns the answers.
func SendHelperActs(helperID string, acts []helper.Act, onNotice func(string)) ([]helper.Reply, error) {
	c, err := DialHelper(helperID, onNotice)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	var out []helper.Reply
	for _, a := range acts {
		r, err := c.Send(a, "")
		if err != nil {
			return out, err
		}
		out = append(out, r)
	}
	return out, nil
}

// HelperAct signs one act and sends it: the common case.
func HelperAct(helperID, command, args, actor string, onNotice func(string)) (helper.Reply, error) {
	a, err := SignHelperAct(helperID, command, args, actor)
	if err != nil {
		return helper.Reply{}, err
	}
	rs, err := SendHelperActs(helperID, []helper.Act{a}, onNotice)
	if err != nil {
		return helper.Reply{}, err
	}
	if len(rs) != 1 {
		return helper.Reply{}, errors.New("helper: no answer")
	}
	return rs[0], nil
}
