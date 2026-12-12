// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"

	"reminal/internal/protocol"
)

// The crypto of request_secret, as the wire contract states it: the ask's
// hash over its canonical JSON, the machine's signature over it, the owner
// proofs' action strings, and the value sealed to the ask's one-time X25519
// key (HKDF-SHA256, AES-256-GCM, padded to 1, 4 or 16 KiB).

const (
	secretAskSigTag  = "reminal-secret-ask-v1"
	secretHKDFInfo   = "reminal-secret-v1"
	secretMaxValue   = 16384
	secretNonceBytes = 12
)

// secretBuckets are the padded sizes a value is sent in, so the relay learns
// only which bucket an answer fell in.
var secretBuckets = []int{1024, 4096, 16384}

// canonicalJSON is v as JSON with object keys sorted at every depth and no
// whitespace: what JSON.stringify of a key-sorted object writes, for the
// strings the machine puts in an ask (no controls, U+2028/9, bidi or
// zero-width characters: secretCleanText).
func canonicalJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(generic); err != nil { // maps encode with sorted keys
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// secretAskHash is SHA-256 of the ask's canonical JSON without machine_sig.
func secretAskHash(ask protocol.SecretAsk) ([]byte, error) {
	ask.MachineSig = ""
	b, err := canonicalJSON(ask)
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(b)
	return h[:], nil
}

// secretAskSigMsg is what the machine key signs for an ask.
func secretAskSigMsg(sessionID string, askHash []byte) []byte {
	m := append([]byte(secretAskSigTag), sessionID...)
	return append(m, askHash...)
}

// The owner-proof actions, bound to one ask (and, for a value, to its exact
// ciphertext).
func secretSeenAction(id string, askHash []byte) string {
	return "secret-seen:" + id + ":" + hex.EncodeToString(askHash)
}

func secretAnswerAction(id string, askHash, epk, ct []byte) string {
	h := sha256.New()
	h.Write(epk)
	h.Write(ct)
	return "secret-answer:" + id + ":" + hex.EncodeToString(askHash) + ":" + hex.EncodeToString(h.Sum(nil))
}

func secretDeclineAction(id string, askHash []byte) string {
	return "secret-decline:" + id + ":" + hex.EncodeToString(askHash)
}

func secretKey(shared, askHash []byte) ([]byte, error) {
	return hkdf.Key(sha256.New, shared, askHash, secretHKDFInfo, 32)
}

func secretPad(value []byte) ([]byte, error) {
	if len(value) < 1 || len(value) > secretMaxValue {
		return nil, errors.New("the value is empty or too long")
	}
	for _, b := range secretBuckets {
		if len(value) <= b {
			out := make([]byte, 4+b)
			binary.BigEndian.PutUint32(out, uint32(len(value)))
			copy(out[4:], value)
			return out, nil
		}
	}
	return nil, errors.New("the value is too long")
}

func secretUnpad(p []byte) ([]byte, error) {
	ok := false
	for _, b := range secretBuckets {
		if len(p) == 4+b {
			ok = true
		}
	}
	if !ok {
		return nil, errors.New("bad padding")
	}
	n := int(binary.BigEndian.Uint32(p))
	if n < 1 || n > len(p)-4 {
		return nil, errors.New("bad padding")
	}
	for _, c := range p[4+n:] {
		if c != 0 {
			return nil, errors.New("bad padding")
		}
	}
	return p[4 : 4+n], nil
}

// sealSecret encrypts value to an ask's public key, as a viewer does. Used
// by the test answerer; the web viewer does the same in JS.
func sealSecret(askPub, askHash, value []byte) (epk, ct []byte, err error) {
	peer, err := ecdh.X25519().NewPublicKey(askPub)
	if err != nil {
		return nil, nil, err
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	shared, err := eph.ECDH(peer)
	if err != nil {
		return nil, nil, err
	}
	key, err := secretKey(shared, askHash)
	if err != nil {
		return nil, nil, err
	}
	padded, err := secretPad(value)
	if err != nil {
		return nil, nil, err
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, secretNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	ct = gcm.Seal(append([]byte(nil), nonce...), nonce, padded, askHash)
	wipe(padded)
	return eph.PublicKey().Bytes(), ct, nil
}

// openSecret decrypts an answer with the ask's private key. The caller
// wipes the returned value when done.
func openSecret(priv *ecdh.PrivateKey, askHash, epk, ct []byte) ([]byte, error) {
	peer, err := ecdh.X25519().NewPublicKey(epk)
	if err != nil {
		return nil, errors.New("bad answer key")
	}
	shared, err := priv.ECDH(peer)
	if err != nil {
		return nil, errors.New("bad answer key")
	}
	key, err := secretKey(shared, askHash)
	wipe(shared)
	if err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(key)
	wipe(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	if len(ct) < secretNonceBytes+gcm.Overhead() {
		return nil, errors.New("answer too short")
	}
	padded, err := gcm.Open(nil, ct[:secretNonceBytes], ct[secretNonceBytes:], askHash)
	if err != nil {
		return nil, errors.New("the answer did not open")
	}
	v, err := secretUnpad(padded)
	if err != nil {
		wipe(padded)
		return nil, err
	}
	out := append([]byte(nil), v...)
	wipe(padded)
	return out, nil
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
