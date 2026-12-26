// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

// Package helper is the Windows helper: an opt-in service, installed once
// with administrator approval, that lets the machine's owner see and drive
// every desktop (the normal one, the secure desktop administrator prompts
// draw on, sign-in and lock screens) from their own devices.
//
// It takes one kind of request, an act: one command from a closed list,
// signed by an owner device whose key was pinned at install. Nothing reaches
// it any other way: it listens on no port and no named pipe, talks only to
// its own relay channel, and to its own two child processes (the session
// worker and the banner) only over anonymous pipes they inherit. This file
// is the act itself; verify.go decides whether to take one, commands.go is
// the list.
package helper

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"reminal/internal/crypto"
)

// Act is one signed request. Args is a JSON object as text: it is signed
// byte for byte and parsed from those same bytes, so there is no canonical
// form for a signer and a verifier to disagree on.
type Act struct {
	Helper    string `json:"helper"`          // the helper's id (IDPrefix + its public key)
	Command   string `json:"cmd"`             // one of the closed list (commands.go)
	Args      string `json:"args,omitempty"`  // JSON object, "" for none
	Actor     string `json:"actor,omitempty"` // "" = the owner; "agent:<name>" on an agent's behalf
	Nonce     string `json:"nonce"`           // base64, at least 16 random bytes, used once
	Unix      int64  `json:"unix"`            // when it was made, seconds
	DevicePub string `json:"device_pub"`      // base64 Ed25519 public key of the signing owner device
	Sig       string `json:"sig"`             // base64 signature over crypto.HelperActTranscript

	// Presence: start, agent_allow, passkey_add and revoke also carry an
	// assertion from one of the device's passkeys over Challenge(act).
	Presence *Assertion `json:"presence,omitempty"`
}

// Transcript is what an act's device signature is over.
func (a Act) Transcript() ([]byte, error) {
	hp, err := ParseID(a.Helper)
	if err != nil {
		return nil, err
	}
	nonce, err := base64.StdEncoding.DecodeString(a.Nonce)
	if err != nil {
		return nil, err
	}
	return crypto.HelperActTranscript(hp, a.Command, []byte(a.Args), a.Actor, nonce, a.Unix), nil
}

// Challenge is the WebAuthn challenge a passkey signs for this act: see
// crypto.HelperPresenceChallenge.
func (a Act) Challenge() ([]byte, error) {
	tr, err := a.Transcript()
	if err != nil {
		return nil, err
	}
	dev, err := base64.StdEncoding.DecodeString(a.DevicePub)
	if err != nil {
		return nil, err
	}
	return crypto.HelperPresenceChallenge(tr, dev), nil
}

// RegistrationChallenge is the challenge for navigator.credentials.create
// in a pair or passkey_add act. It cannot cover the act's args (they hold
// the credential that create makes, whose clientData holds this
// challenge), so it is the presence challenge of the act with empty args:
// the helper, the command, the actor, the nonce, the time and the device.
// The args, credential and code included, are covered by the device
// signature; passkey_add's assertion by an existing passkey covers them
// too (Challenge).
func RegistrationChallenge(helperPub ed25519.PublicKey, command, actor string, nonce []byte, unix int64, devicePub ed25519.PublicKey) []byte {
	return crypto.HelperPresenceChallenge(crypto.HelperActTranscript(helperPub, command, nil, actor, nonce, unix), devicePub)
}

// Prereg is a pair act's note that its passkey was made before the helper
// existed (Set up full control makes it first): the nonce and time of
// crypto.HelperPreregChallenge, which its attestation signed.
type Prereg struct {
	Nonce string `json:"nonce"` // base64, at least 16 bytes
	Unix  int64  `json:"unix"`  // seconds
}

// PreregMaxAge is how long before its pair act such a passkey may have been
// made: the setup's whole cap (the prompt, Enter, the download) and the
// pairing window after it.
const PreregMaxAge = 30 * time.Minute

// RegChallenge is RegistrationChallenge for this act.
func (a Act) RegChallenge() ([]byte, error) {
	hp, err := ParseID(a.Helper)
	if err != nil {
		return nil, err
	}
	nonce, err := base64.StdEncoding.DecodeString(a.Nonce)
	if err != nil {
		return nil, err
	}
	dev, err := base64.StdEncoding.DecodeString(a.DevicePub)
	if err != nil {
		return nil, err
	}
	return RegistrationChallenge(hp, a.Command, a.Actor, nonce, a.Unix, dev), nil
}

// IDPrefix is the prefix of a helper's id, as of an owner device's id: the
// raw Ed25519 public key in base64url follows it.
const IDPrefix = "rmnl_"

// ID is how a public key is written for a person and in an act.
func ID(pub ed25519.PublicKey) string {
	return IDPrefix + base64.RawURLEncoding.EncodeToString(pub)
}

// ParseID reads an id written by ID back into a key.
func ParseID(id string) (ed25519.PublicKey, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(strings.TrimSpace(id), IDPrefix))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("not a valid id (expected %s followed by a key)", IDPrefix)
	}
	return ed25519.PublicKey(raw), nil
}

// AgentActor is the actor an act made on an agent's behalf carries.
func AgentActor(name string) string { return "agent:" + name }

// Sign makes an act for helperPub, signed by an owner device key.
func Sign(device ed25519.PrivateKey, helperPub ed25519.PublicKey, command, args, actor string, now time.Time) (Act, error) {
	nonce, err := NewNonce()
	if err != nil {
		return Act{}, err
	}
	return SignAt(device, helperPub, command, args, actor, nonce, now.Unix()), nil
}

// NewNonce is a fresh act nonce.
func NewNonce() ([]byte, error) {
	nonce := make([]byte, 32)
	_, err := rand.Read(nonce)
	return nonce, err
}

// SignAt is Sign with the nonce and time chosen beforehand: a pair act's
// registration challenge is made from them before its args are known.
func SignAt(device ed25519.PrivateKey, helperPub ed25519.PublicKey, command, args, actor string, nonce []byte, unix int64) Act {
	sig := crypto.SignOwner(device, crypto.HelperActTranscript(helperPub, command, []byte(args), actor, nonce, unix))
	return Act{
		Helper:    ID(helperPub),
		Command:   command,
		Args:      args,
		Actor:     actor,
		Nonce:     base64.StdEncoding.EncodeToString(nonce),
		Unix:      unix,
		DevicePub: base64.StdEncoding.EncodeToString(device.Public().(ed25519.PublicKey)),
		Sig:       base64.StdEncoding.EncodeToString(sig),
	}
}
