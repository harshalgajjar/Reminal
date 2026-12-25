// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

// A person, not only a device key, starts full control and allows agents.
// The owner device key sits in its user's profile, where any program
// running as that user (an agent among them) can sign with it. A passkey
// needs a person's touch or PIN, so those two acts also carry a WebAuthn
// assertion whose challenge is the act itself (crypto.HelperPresenceChallenge).
// Checked here with the standard library only: ECDSA P-256 (ES256) or
// Ed25519 (EdDSA) over authenticatorData || SHA-256(clientDataJSON).

import (
	"bytes"
	gocrypto "crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
)

// COSE algorithm numbers a passkey may use.
const (
	AlgES256 = -7
	AlgEdDSA = -8
)

// authenticatorData flags.
const (
	flagUP = 0x01 // user present
	flagUV = 0x04 // user verified
	flagAT = 0x40 // attested credential data follows
	flagED = 0x80 // extension data follows
)

// AlgRS256 is RSASSA-PKCS1-v1_5 with SHA-256, which Windows Hello uses.
const AlgRS256 = -257

// Assertion is the answer to navigator.credentials.get, as the page sends
// it: each field base64url (no padding).
type Assertion struct {
	CredID     string `json:"cred_id"`
	AuthData   string `json:"auth_data"`   // response.authenticatorData
	ClientData string `json:"client_data"` // response.clientDataJSON
	Sig        string `json:"sig"`         // response.signature
}

// NewPasskey is a credential being registered, as the page sends it after
// navigator.credentials.create: each field base64url.
type NewPasskey struct {
	CredID     string `json:"cred_id"`
	PublicKey  string `json:"public_key"`  // response.getPublicKey(): SPKI DER
	Alg        int    `json:"alg"`         // response.getPublicKeyAlgorithm()
	AuthData   string `json:"auth_data"`   // response.getAuthenticatorData()
	ClientData string `json:"client_data"` // response.clientDataJSON
}

// Passkey is a registered credential, kept in the state folder.
type Passkey struct {
	Device    string `json:"device"`     // the owner device it belongs to (fingerprint)
	CredID    string `json:"cred_id"`    // base64url
	PublicKey string `json:"public_key"` // base64url SPKI DER
	Alg       int    `json:"alg"`
	Counter   uint32 `json:"counter"`
	AddedUnix int64  `json:"added_unix"`
}

// Why a passkey is refused.
var (
	ErrPresence      = errors.New("this needs the owner's passkey")
	ErrPasskeyFormat = errors.New("the passkey answer could not be read")
	ErrRPID          = errors.New("the passkey answer is for another site")
	ErrOrigin        = errors.New("the passkey answer came from another page")
	ErrNotPresent    = errors.New("the passkey answer does not show a person was there")
	ErrChallenge     = errors.New("the passkey answer is not for this act")
	ErrPasskeySig    = errors.New("the passkey signature did not verify")
	ErrCounter       = errors.New("the passkey's counter went back: it may have been copied")
	ErrUnknownKey    = errors.New("that passkey is not registered for this device")
)

var b64url = base64.RawURLEncoding

// RP is the site passkeys are made for: its rp id and its page's origin,
// pinned at install.
type RP struct {
	ID     string // e.g. live.reminal.app
	Origin string // e.g. https://live.reminal.app
}

// parsedAuthData is authenticatorData's fixed head, and the credential id
// when attested credential data follows.
type parsedAuthData struct {
	rpIDHash []byte
	flags    byte
	counter  uint32
	credID   []byte
}

func parseAuthData(raw []byte, wantAT bool) (parsedAuthData, error) {
	if len(raw) < 37 {
		return parsedAuthData{}, ErrPasskeyFormat
	}
	p := parsedAuthData{rpIDHash: raw[:32], flags: raw[32], counter: binary.BigEndian.Uint32(raw[33:37])}
	if !wantAT {
		// An assertion carries no credential data, and nothing after the
		// head unless it says extensions follow.
		if p.flags&flagAT != 0 || (p.flags&flagED == 0 && len(raw) != 37) {
			return parsedAuthData{}, ErrPasskeyFormat
		}
		return p, nil
	}
	{
		if p.flags&flagAT == 0 || len(raw) < 37+16+2 {
			return parsedAuthData{}, ErrPasskeyFormat
		}
		n := int(binary.BigEndian.Uint16(raw[53:55]))
		if n == 0 || n > 1023 || len(raw) < 55+n {
			return parsedAuthData{}, ErrPasskeyFormat
		}
		p.credID = raw[55 : 55+n]
	}
	return p, nil
}

// checkCommon checks what an assertion and a registration share: the rp id
// hash, a person present, and clientDataJSON's type, challenge and origin.
func (rp RP) checkCommon(ad parsedAuthData, clientData []byte, typ string, challenge []byte) error {
	want := sha256.Sum256([]byte(rp.ID))
	if subtle.ConstantTimeCompare(ad.rpIDHash, want[:]) != 1 {
		return ErrRPID
	}
	if ad.flags&flagUP == 0 {
		return ErrNotPresent
	}
	var cd struct {
		Type        string  `json:"type"`
		Challenge   string  `json:"challenge"`
		Origin      string  `json:"origin"`
		CrossOrigin bool    `json:"crossOrigin"`
		TopOrigin   *string `json:"topOrigin"`
	}
	// A key given twice could be read one way here and another by
	// whatever else reads it: refused.
	if !uniqueKeys(clientData) || json.Unmarshal(clientData, &cd) != nil || cd.Type != typ {
		return ErrPasskeyFormat
	}
	if cd.TopOrigin != nil {
		return ErrOrigin // asked for from inside another site's frame
	}
	got, err := b64url.DecodeString(cd.Challenge)
	if err != nil || subtle.ConstantTimeCompare(got, challenge) != 1 {
		return ErrChallenge
	}
	if cd.Origin != rp.Origin || cd.CrossOrigin {
		return ErrOrigin
	}
	return nil
}

// Verify checks an assertion by passkey pk for challenge, and returns the
// counter to keep and whether the person was verified (PIN, biometrics) as
// well as present.
func (rp RP) Verify(pk Passkey, a Assertion, challenge []byte) (counter uint32, uv bool, err error) {
	if id, err := b64url.DecodeString(a.CredID); err != nil || b64url.EncodeToString(id) != pk.CredID {
		return 0, false, ErrUnknownKey
	}
	rawAD, err1 := b64url.DecodeString(a.AuthData)
	cdJSON, err2 := b64url.DecodeString(a.ClientData)
	sig, err3 := b64url.DecodeString(a.Sig)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, false, ErrPasskeyFormat
	}
	ad, err := parseAuthData(rawAD, false)
	if err != nil {
		return 0, false, err
	}
	if err := rp.checkCommon(ad, cdJSON, "webauthn.get", challenge); err != nil {
		return 0, false, err
	}
	cdh := sha256.Sum256(cdJSON)
	signed := append(append([]byte{}, rawAD...), cdh[:]...)
	if !verifySig(pk, signed, sig) {
		return 0, false, ErrPasskeySig
	}
	// A counter that does not go up, when either side keeps one, is a
	// copy of the passkey being used (WebAuthn's signature-counter check).
	if (ad.counter != 0 || pk.Counter != 0) && ad.counter <= pk.Counter {
		return 0, false, ErrCounter
	}
	return ad.counter, ad.flags&flagUV != 0, nil
}

func verifySig(pk Passkey, signed, sig []byte) bool {
	der, err := b64url.DecodeString(pk.PublicKey)
	if err != nil {
		return false
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return false
	}
	switch pk.Alg {
	case AlgES256:
		k, ok := pub.(*ecdsa.PublicKey)
		if !ok || k.Curve.Params().Name != "P-256" {
			return false
		}
		d := sha256.Sum256(signed)
		return ecdsa.VerifyASN1(k, d[:], sig)
	case AlgEdDSA:
		k, ok := pub.(ed25519.PublicKey)
		return ok && ed25519.Verify(k, signed, sig)
	case AlgRS256:
		k, ok := pub.(*rsa.PublicKey)
		if !ok || k.N.BitLen() < 2048 {
			return false
		}
		d := sha256.Sum256(signed)
		return rsa.VerifyPKCS1v15(k, gocrypto.SHA256, d[:], sig) == nil
	}
	return false
}

// uniqueKeys says whether raw is one JSON object whose keys are each given
// once (nested values are not looked into: clientDataJSON's fields are
// flat).
func uniqueKeys(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		tok, err := d.Token()
		if err != nil {
			return false
		}
		k, ok := tok.(string)
		if !ok || seen[k] {
			return false
		}
		seen[k] = true
		var skip json.RawMessage
		if d.Decode(&skip) != nil {
			return false
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

// Register checks a new credential made for challenge and returns it as
// the passkey to keep for device. With "none" attestation nothing proves
// the credential lives in real hardware; what makes registering it safe is
// who may ask (a pairing code, or an existing passkey), checked by the
// caller.
func (rp RP) Register(n NewPasskey, device string, challenge []byte, now int64) (Passkey, error) {
	credID, err1 := b64url.DecodeString(n.CredID)
	der, err2 := b64url.DecodeString(n.PublicKey)
	rawAD, err3 := b64url.DecodeString(n.AuthData)
	cdJSON, err4 := b64url.DecodeString(n.ClientData)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || len(credID) == 0 {
		return Passkey{}, ErrPasskeyFormat
	}
	ad, err := parseAuthData(rawAD, true)
	if err != nil {
		return Passkey{}, err
	}
	if !bytes.Equal(ad.credID, credID) {
		return Passkey{}, ErrPasskeyFormat
	}
	if err := rp.checkCommon(ad, cdJSON, "webauthn.create", challenge); err != nil {
		return Passkey{}, err
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return Passkey{}, ErrPasskeyFormat
	}
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		if n.Alg != AlgES256 || k.Curve.Params().Name != "P-256" {
			return Passkey{}, ErrPasskeyFormat
		}
	case ed25519.PublicKey:
		if n.Alg != AlgEdDSA {
			return Passkey{}, ErrPasskeyFormat
		}
	case *rsa.PublicKey:
		if n.Alg != AlgRS256 || k.N.BitLen() < 2048 {
			return Passkey{}, ErrPasskeyFormat
		}
	default:
		return Passkey{}, ErrPasskeyFormat
	}
	return Passkey{Device: device, CredID: b64url.EncodeToString(credID), PublicKey: b64url.EncodeToString(der), Alg: n.Alg, Counter: ad.counter, AddedUnix: now}, nil
}
