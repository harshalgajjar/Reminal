// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

// Package softpasskey is a software WebAuthn authenticator for tests and
// the test rig: it makes the same bytes a browser hands a page for
// navigator.credentials.create and .get (authenticatorData,
// clientDataJSON, signature, the SPKI public key) with an ES256 key in
// memory. The helper never imports it. It is not a passkey: anyone can
// make one, which is why the helper only registers a passkey inside a
// pairing window an administrator opened, or with an existing passkey.
package softpasskey

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
)

// Authenticator is one credential.
type Authenticator struct {
	Key     *ecdsa.PrivateKey
	CredID  []byte
	Counter uint32 // signCount; 0 = an authenticator that keeps none
	RPID    string
	Origin  string
	UP, UV  bool // flags set in what it makes (UP is what a person's touch sets)
}

// New makes a credential for rpID, used from origin.
func New(rpID, origin string) (*Authenticator, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	return &Authenticator{Key: k, CredID: id, RPID: rpID, Origin: origin, UP: true, UV: true}, nil
}

var b64 = base64.RawURLEncoding

type saved struct {
	Key     []byte `json:"key"` // PKCS#8
	CredID  []byte `json:"cred_id"`
	Counter uint32 `json:"counter"`
	RPID    string `json:"rp_id"`
	Origin  string `json:"origin"`
}

// Save is the authenticator as JSON, private key included (a test rig's
// file; nothing real).
func (a *Authenticator) Save() ([]byte, error) {
	k, err := x509.MarshalPKCS8PrivateKey(a.Key)
	if err != nil {
		return nil, err
	}
	return json.Marshal(saved{Key: k, CredID: a.CredID, Counter: a.Counter, RPID: a.RPID, Origin: a.Origin})
}

// Load reads what Save wrote.
func Load(raw []byte) (*Authenticator, error) {
	var s saved
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	k, err := x509.ParsePKCS8PrivateKey(s.Key)
	if err != nil {
		return nil, err
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, x509.ErrUnsupportedAlgorithm
	}
	return &Authenticator{Key: ek, CredID: s.CredID, Counter: s.Counter, RPID: s.RPID, Origin: s.Origin, UP: true, UV: true}, nil
}

// Registration is what a page sends of a new credential: the id,
// getPublicKey() (SPKI), getPublicKeyAlgorithm(), getAuthenticatorData(),
// and clientDataJSON, each base64url.
type Registration struct {
	CredID     string `json:"cred_id"`
	PublicKey  string `json:"public_key"`
	Alg        int    `json:"alg"`
	AuthData   string `json:"auth_data"`
	ClientData string `json:"client_data"`
}

// Assertion is what a page sends of navigator.credentials.get's answer.
type Assertion struct {
	CredID     string `json:"cred_id"`
	AuthData   string `json:"auth_data"`
	ClientData string `json:"client_data"`
	Sig        string `json:"sig"`
}

func (a *Authenticator) flags(at bool) byte {
	var f byte
	if a.UP {
		f |= 0x01
	}
	if a.UV {
		f |= 0x04
	}
	if at {
		f |= 0x40
	}
	return f
}

func (a *Authenticator) authData(at bool) []byte {
	h := sha256.Sum256([]byte(a.RPID))
	out := append([]byte{}, h[:]...)
	out = append(out, a.flags(at))
	var c [4]byte
	binary.BigEndian.PutUint32(c[:], a.Counter)
	out = append(out, c[:]...)
	if at {
		out = append(out, make([]byte, 16)...) // AAGUID: zero, as for "none" attestation
		var l [2]byte
		binary.BigEndian.PutUint16(l[:], uint16(len(a.CredID)))
		out = append(out, l[:]...)
		out = append(out, a.CredID...)
		out = append(out, a.coseKey()...)
	}
	return out
}

// coseKey is the credential key as COSE_Key in CBOR: {1:2, 3:-7, -1:1,
// -2:x, -3:y}.
func (a *Authenticator) coseKey() []byte {
	x := a.Key.PublicKey.X.FillBytes(make([]byte, 32))
	y := a.Key.PublicKey.Y.FillBytes(make([]byte, 32))
	out := []byte{0xA5, 0x01, 0x02, 0x03, 0x26, 0x20, 0x01, 0x21, 0x58, 0x20}
	out = append(out, x...)
	out = append(out, 0x22, 0x58, 0x20)
	return append(out, y...)
}

func (a *Authenticator) clientData(typ string, challenge []byte) []byte {
	b, _ := json.Marshal(map[string]any{
		"type":        typ,
		"challenge":   b64.EncodeToString(challenge),
		"origin":      a.Origin,
		"crossOrigin": false,
	})
	return b
}

// Create answers navigator.credentials.create for challenge.
func (a *Authenticator) Create(challenge []byte) Registration {
	spki, _ := x509.MarshalPKIXPublicKey(&a.Key.PublicKey)
	return Registration{
		CredID:     b64.EncodeToString(a.CredID),
		PublicKey:  b64.EncodeToString(spki),
		Alg:        -7,
		AuthData:   b64.EncodeToString(a.authData(true)),
		ClientData: b64.EncodeToString(a.clientData("webauthn.create", challenge)),
	}
}

// Get answers navigator.credentials.get for challenge, counting up first
// when the authenticator keeps a count.
func (a *Authenticator) Get(challenge []byte) Assertion {
	if a.Counter != 0 {
		a.Counter++
	}
	ad := a.authData(false)
	cd := a.clientData("webauthn.get", challenge)
	cdh := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), cdh[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, a.Key, digest[:])
	return Assertion{
		CredID:     b64.EncodeToString(a.CredID),
		AuthData:   b64.EncodeToString(ad),
		ClientData: b64.EncodeToString(cd),
		Sig:        b64.EncodeToString(sig),
	}
}
