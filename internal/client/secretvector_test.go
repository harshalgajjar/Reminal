// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"reminal/internal/crypto"
	"reminal/internal/protocol"
)

// The viewer's test vector (made in JS from fixed keys): this side must get
// the same askHash and signed message, verify the machine signature, open
// every answer to its value, and take every proof as the viewer signs it.
func TestSecretMatchesTheViewerVector(t *testing.T) {
	raw, err := os.ReadFile("testdata/key-ask-vector.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		SessionID   string             `json:"session_id"`
		MachineSeed string             `json:"machine_seed_hex"`
		MachinePub  string             `json:"machine_pub"`
		AskPriv     string             `json:"ask_x25519_priv_hex"`
		DevicePub   string             `json:"device_pub"`
		ProofNonce  string             `json:"proof_nonce"`
		ProofUnix   int64              `json:"proof_unix"`
		Ask         protocol.SecretAsk `json:"ask"`
		Canonical   string             `json:"canonical"`
		AskHash     string             `json:"ask_hash_hex"`
		SigMsg      string             `json:"sig_msg_hex"`
		Answers     []struct {
			Value       string `json:"value"`
			ValueRepeat string `json:"value_repeat"`
			ValueLen    int    `json:"value_len"`
			Epk         string `json:"epk"`
			Ct          string `json:"ct"`
			CtSHA       string `json:"ct_sha256"`
			Action      string `json:"action"`
			DeviceSig   string `json:"device_sig"`
		} `json:"answers"`
		Decline, Seen struct {
			Action    string `json:"action"`
			DeviceSig string `json:"device_sig"`
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	// The ask as the viewer has it: every key that came, as it came (a field
	// this side added later is in its own asks, not in this one).
	var whole struct {
		Ask map[string]any `json:"ask"`
	}
	_ = json.Unmarshal(raw, &whole)
	delete(whole.Ask, "machine_sig")
	canon, _ := canonicalJSON(whole.Ask)
	if v.Canonical != "" && string(canon) != v.Canonical {
		t.Errorf("canonical JSON differs:\n go %s\n js %s", canon, v.Canonical)
	}
	sum := sha256.Sum256(canon)
	h := sum[:]
	if hex.EncodeToString(h) != v.AskHash {
		t.Fatalf("askHash %x, want %s", h, v.AskHash)
	}
	if hex.EncodeToString(secretAskSigMsg(v.SessionID, h)) != v.SigMsg {
		t.Error("signed message differs")
	}
	seed, _ := hex.DecodeString(v.MachineSeed)
	mk := ed25519.NewKeyFromSeed(seed)
	if base64.StdEncoding.EncodeToString(mk.Public().(ed25519.PublicKey)) != v.MachinePub {
		t.Error("machine pub differs")
	}
	sig, _ := base64.StdEncoding.DecodeString(v.Ask.MachineSig)
	if !ed25519.Verify(mk.Public().(ed25519.PublicKey), secretAskSigMsg(v.SessionID, h), sig) {
		t.Error("machine_sig does not verify")
	}
	if base64.StdEncoding.EncodeToString(ed25519.Sign(mk, secretAskSigMsg(v.SessionID, h))) != v.Ask.MachineSig {
		t.Error("this side signs differently")
	}
	privRaw, _ := hex.DecodeString(v.AskPriv)
	priv, err := ecdh.X25519().NewPrivateKey(privRaw)
	if err != nil {
		t.Fatal(err)
	}
	dpub, _ := base64.StdEncoding.DecodeString(v.DevicePub)
	nonce, _ := base64.StdEncoding.DecodeString(v.ProofNonce)
	verify := func(what, action, sig64 string) {
		s, _ := base64.StdEncoding.DecodeString(sig64)
		if !crypto.VerifyOwner(dpub, crypto.OwnerActionTranscript(v.SessionID, action, nonce, v.ProofUnix), s) {
			t.Errorf("%s: the device proof does not verify", what)
		}
	}
	for i, a := range v.Answers {
		epk, _ := base64.StdEncoding.DecodeString(a.Epk)
		want := a.Value
		if a.ValueRepeat != "" {
			want = strings.Repeat(a.ValueRepeat, a.ValueLen)
		}
		if a.Ct != "" {
			ct, _ := base64.StdEncoding.DecodeString(a.Ct)
			if a.CtSHA != "" {
				s := sha256.Sum256(ct)
				if hex.EncodeToString(s[:]) != a.CtSHA {
					t.Errorf("answer %d: ct_sha256 differs", i)
				}
			}
			got, err := openSecret(priv, h, epk, ct)
			if err != nil || !bytes.Equal(got, []byte(want)) {
				t.Errorf("answer %d: opened %q (%v)", i, got, err)
			}
			if act := secretAnswerAction(v.Ask.ID, h, epk, ct); act != a.Action {
				t.Errorf("answer %d: action %s, want %s", i, act, a.Action)
			}
		}
		verify("answer", a.Action, a.DeviceSig)
	}
	if secretDeclineAction(v.Ask.ID, h) != v.Decline.Action || secretSeenAction(v.Ask.ID, h) != v.Seen.Action {
		t.Error("decline or seen action differs")
	}
	verify("decline", v.Decline.Action, v.Decline.DeviceSig)
	verify("seen", v.Seen.Action, v.Seen.DeviceSig)
}
