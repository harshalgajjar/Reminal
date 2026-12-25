// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	gocrypto "crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"reminal/internal/crypto"
	"reminal/internal/helper/softpasskey"
)

var testRP = RP{ID: "live.example", Origin: "https://live.example"}

func softAuth(t *testing.T) *softpasskey.Authenticator {
	t.Helper()
	a, err := softpasskey.New(testRP.ID, testRP.Origin)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// conv moves a softpasskey value into the helper's type of the same shape.
func conv[T any](t *testing.T, v any) T {
	t.Helper()
	b, _ := json.Marshal(v)
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func registered(t *testing.T, a *softpasskey.Authenticator, ch []byte) Passkey {
	t.Helper()
	pk, err := testRP.Register(conv[NewPasskey](t, a.Create(ch)), "dv_test", ch, 1)
	if err != nil {
		t.Fatal(err)
	}
	return pk
}

func TestPasskeyAssertionVerifies(t *testing.T) {
	a := softAuth(t)
	ch := []byte("challenge-for-this-act-32-bytes!")
	pk := registered(t, a, ch)
	counter, uv, err := testRP.Verify(pk, conv[Assertion](t, a.Get(ch)), ch)
	if err != nil || counter != 0 || !uv {
		t.Fatalf("counter %d uv %v err %v", counter, uv, err)
	}
	a.UV = false
	if _, uv, err := testRP.Verify(pk, conv[Assertion](t, a.Get(ch)), ch); err != nil || uv {
		t.Fatalf("presence without verification: uv %v err %v", uv, err)
	}
}

func TestPasskeyAssertionRefusals(t *testing.T) {
	ch := []byte("challenge-for-this-act-32-bytes!")
	cases := map[string]struct {
		spoil func(a *softpasskey.Authenticator, pk *Passkey) (Assertion, []byte)
		want  error
	}{
		"another site": {func(a *softpasskey.Authenticator, pk *Passkey) (Assertion, []byte) {
			a.RPID = "evil.example"
			return conv[Assertion](t, a.Get(ch)), ch
		}, ErrRPID},
		"no person": {func(a *softpasskey.Authenticator, pk *Passkey) (Assertion, []byte) {
			a.UP, a.UV = false, false
			return conv[Assertion](t, a.Get(ch)), ch
		}, ErrNotPresent},
		"another act": {func(a *softpasskey.Authenticator, pk *Passkey) (Assertion, []byte) {
			return conv[Assertion](t, a.Get([]byte("another"))), ch
		}, ErrChallenge},
		"another page": {func(a *softpasskey.Authenticator, pk *Passkey) (Assertion, []byte) {
			a.Origin = "https://evil.example"
			return conv[Assertion](t, a.Get(ch)), ch
		}, ErrOrigin},
		"another key": {func(a *softpasskey.Authenticator, pk *Passkey) (Assertion, []byte) {
			b := softAuth(t)
			b.CredID = a.CredID // same id, a different key
			return conv[Assertion](t, b.Get(ch)), ch
		}, ErrPasskeySig},
		"unregistered id": {func(a *softpasskey.Authenticator, pk *Passkey) (Assertion, []byte) {
			return conv[Assertion](t, softAuth(t).Get(ch)), ch
		}, ErrUnknownKey},
		"a create, not a get": {func(a *softpasskey.Authenticator, pk *Passkey) (Assertion, []byte) {
			as := conv[Assertion](t, a.Get(ch))
			as.ClientData = conv[NewPasskey](t, a.Create(ch)).ClientData
			return as, ch
		}, ErrPasskeyFormat},
		"short authenticator data": {func(a *softpasskey.Authenticator, pk *Passkey) (Assertion, []byte) {
			as := conv[Assertion](t, a.Get(ch))
			as.AuthData = b64url.EncodeToString([]byte("short"))
			return as, ch
		}, ErrPasskeyFormat},
		"counter went back": {func(a *softpasskey.Authenticator, pk *Passkey) (Assertion, []byte) {
			pk.Counter = 10
			a.Counter = 9 // Get counts to 10: not past what is kept
			return conv[Assertion](t, a.Get(ch)), ch
		}, ErrCounter},
		"counter stopped": {func(a *softpasskey.Authenticator, pk *Passkey) (Assertion, []byte) {
			pk.Counter = 10 // kept a count; this authenticator now says 0
			return conv[Assertion](t, a.Get(ch)), ch
		}, ErrCounter},
	}
	for name, c := range cases {
		a := softAuth(t)
		pk := registered(t, a, ch)
		as, use := c.spoil(a, &pk)
		if _, _, err := testRP.Verify(pk, as, use); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
}

func TestPasskeyCounterMustRise(t *testing.T) {
	a := softAuth(t)
	a.Counter = 5
	ch := []byte("c")
	pk := registered(t, a, ch) // registered at 5
	n, _, err := testRP.Verify(pk, conv[Assertion](t, a.Get(ch)), ch)
	if err != nil || n != 6 {
		t.Fatalf("counter %d err %v", n, err)
	}
	pk.Counter = n
	if n, _, err := testRP.Verify(pk, conv[Assertion](t, a.Get(ch)), ch); err != nil || n != 7 {
		t.Fatalf("next: %d %v", n, err)
	}
}

func TestPasskeyRegistrationRefusals(t *testing.T) {
	ch := []byte("pair-challenge")
	cases := map[string]func(a *softpasskey.Authenticator, n *NewPasskey){
		"a get, not a create": func(a *softpasskey.Authenticator, n *NewPasskey) {
			n.ClientData = conv[Assertion](t, a.Get(ch)).ClientData
		},
		"no attested data": func(a *softpasskey.Authenticator, n *NewPasskey) {
			n.AuthData = conv[Assertion](t, a.Get(ch)).AuthData
		},
		"another id": func(a *softpasskey.Authenticator, n *NewPasskey) {
			n.CredID = b64url.EncodeToString([]byte("not the one in authData"))
		},
		"another site": func(a *softpasskey.Authenticator, n *NewPasskey) {
			a.RPID = "evil.example"
			*n = conv[NewPasskey](t, a.Create(ch))
		},
		"another page": func(a *softpasskey.Authenticator, n *NewPasskey) {
			a.Origin = "https://evil.example"
			*n = conv[NewPasskey](t, a.Create(ch))
		},
		"another challenge": func(a *softpasskey.Authenticator, n *NewPasskey) {
			*n = conv[NewPasskey](t, a.Create([]byte("other")))
		},
		"no person": func(a *softpasskey.Authenticator, n *NewPasskey) {
			a.UP = false
			*n = conv[NewPasskey](t, a.Create(ch))
		},
		"algorithm not the key's": func(a *softpasskey.Authenticator, n *NewPasskey) { n.Alg = AlgEdDSA },
		"unknown algorithm":       func(a *softpasskey.Authenticator, n *NewPasskey) { n.Alg = -257 },
		"not a key":               func(a *softpasskey.Authenticator, n *NewPasskey) { n.PublicKey = b64url.EncodeToString([]byte("x")) },
	}
	for name, spoil := range cases {
		a := softAuth(t)
		n := conv[NewPasskey](t, a.Create(ch))
		spoil(a, &n)
		if _, err := testRP.Register(n, "dv_test", ch, 1); err == nil {
			t.Errorf("%s: registered", name)
		}
	}
}

// An Ed25519 passkey (COSE -8) verifies over the same bytes, without the
// pre-hash ES256 takes.
func TestPasskeyEd25519(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	spki, _ := x509.MarshalPKIXPublicKey(pub)
	pk := Passkey{Device: "dv_test", CredID: b64url.EncodeToString([]byte("ed-cred")), PublicKey: b64url.EncodeToString(spki), Alg: AlgEdDSA}
	ch := []byte("c")
	rp := sha256.Sum256([]byte(testRP.ID))
	ad := append(append([]byte{}, rp[:]...), flagUP)
	ad = binary.BigEndian.AppendUint32(ad, 0)
	cd, _ := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": b64url.EncodeToString(ch), "origin": testRP.Origin})
	cdh := sha256.Sum256(cd)
	sig := ed25519.Sign(priv, append(append([]byte{}, ad...), cdh[:]...))
	as := Assertion{CredID: pk.CredID, AuthData: b64url.EncodeToString(ad), ClientData: b64url.EncodeToString(cd), Sig: b64url.EncodeToString(sig)}
	if _, _, err := testRP.Verify(pk, as, ch); err != nil {
		t.Fatal(err)
	}
	as.Sig = b64url.EncodeToString(make([]byte, 64))
	if _, _, err := testRP.Verify(pk, as, ch); !errors.Is(err, ErrPasskeySig) {
		t.Fatalf("bad Ed25519 signature: %v", err)
	}
}

// handAssertion signs authData||sha256(clientData) with sign, for the
// branches a well-behaved authenticator never takes.
func handAssertion(pk Passkey, ad, cd []byte, sign func([]byte) []byte) Assertion {
	cdh := sha256.Sum256(cd)
	return Assertion{CredID: pk.CredID, AuthData: b64url.EncodeToString(ad), ClientData: b64url.EncodeToString(cd),
		Sig: b64url.EncodeToString(sign(append(append([]byte{}, ad...), cdh[:]...)))}
}

func edPasskey(t *testing.T) (Passkey, func([]byte) []byte) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	spki, _ := x509.MarshalPKIXPublicKey(pub)
	return Passkey{Device: "dv_test", CredID: b64url.EncodeToString([]byte("ed")), PublicKey: b64url.EncodeToString(spki), Alg: AlgEdDSA},
		func(m []byte) []byte { return ed25519.Sign(priv, m) }
}

func headAD(flags byte) []byte {
	rp := sha256.Sum256([]byte(testRP.ID))
	return binary.BigEndian.AppendUint32(append(append([]byte{}, rp[:]...), flags), 0)
}

func TestPasskeyAssertionIsParsedStrictly(t *testing.T) {
	pk, sign := edPasskey(t)
	ch := []byte("c")
	good := []byte(`{"type":"webauthn.get","challenge":"` + b64url.EncodeToString(ch) + `","origin":"https://live.example"}`)
	if _, _, err := testRP.Verify(pk, handAssertion(pk, headAD(flagUP), good, sign), ch); err != nil {
		t.Fatalf("the plain case: %v", err)
	}
	cases := map[string]struct {
		ad, cd []byte
		want   error
	}{
		"a key twice":              {headAD(flagUP), []byte(`{"type":"webauthn.get","challenge":"` + b64url.EncodeToString(ch) + `","origin":"https://live.example","origin":"https://evil.example"}`), ErrPasskeyFormat},
		"in another's frame":       {headAD(flagUP), []byte(`{"type":"webauthn.get","challenge":"` + b64url.EncodeToString(ch) + `","origin":"https://live.example","topOrigin":"https://evil.example"}`), ErrOrigin},
		"cross origin":             {headAD(flagUP), []byte(`{"type":"webauthn.get","challenge":"` + b64url.EncodeToString(ch) + `","origin":"https://live.example","crossOrigin":true}`), ErrOrigin},
		"credential data on a get": {append(headAD(flagUP|flagAT), make([]byte, 18)...), good, ErrPasskeyFormat},
		"bytes past the head":      {append(headAD(flagUP), 0xA0), good, ErrPasskeyFormat},
		"not an object":            {headAD(flagUP), []byte(`["webauthn.get"]`), ErrPasskeyFormat},
	}
	for name, c := range cases {
		if _, _, err := testRP.Verify(pk, handAssertion(pk, c.ad, c.cd, sign), ch); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
	// Extensions said to follow: the bytes after the head are theirs.
	if _, _, err := testRP.Verify(pk, handAssertion(pk, append(headAD(flagUP|flagED), 0xA0), good, sign), ch); err != nil {
		t.Fatalf("with extensions: %v", err)
	}
}

// RS256, which Windows Hello uses.
func TestPasskeyRS256(t *testing.T) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	spki, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	pk := Passkey{Device: "dv_test", CredID: b64url.EncodeToString([]byte("rsa")), PublicKey: b64url.EncodeToString(spki), Alg: AlgRS256}
	sign := func(m []byte) []byte {
		d := sha256.Sum256(m)
		s, _ := rsa.SignPKCS1v15(rand.Reader, k, gocrypto.SHA256, d[:])
		return s
	}
	ch := []byte("c")
	cd := []byte(`{"type":"webauthn.get","challenge":"` + b64url.EncodeToString(ch) + `","origin":"https://live.example"}`)
	if _, _, err := testRP.Verify(pk, handAssertion(pk, headAD(flagUP|flagUV), cd, sign), ch); err != nil {
		t.Fatal(err)
	}
	pk.Alg = AlgES256 // only the stored algorithm
	if _, _, err := testRP.Verify(pk, handAssertion(pk, headAD(flagUP|flagUV), cd, sign), ch); !errors.Is(err, ErrPasskeySig) {
		t.Fatalf("under another algorithm: %v", err)
	}
}

// The challenge's exact bytes, for the page that makes them: built here by
// hand from helper-plan.md's description, and pinned as a vector.
func TestPresenceChallengeBytes(t *testing.T) {
	lp := func(fields ...[]byte) []byte {
		h := sha256.New()
		for _, f := range fields {
			var l [4]byte
			binary.BigEndian.PutUint32(l[:], uint32(len(f)))
			h.Write(l[:])
			h.Write(f)
		}
		return h.Sum(nil)
	}
	helperPub := make([]byte, 32)
	devicePub := make([]byte, 32)
	nonce := make([]byte, 32)
	for i := range helperPub {
		helperPub[i], devicePub[i], nonce[i] = byte(i), byte(0x40+i), byte(0x80+i)
	}
	var unix [8]byte
	binary.BigEndian.PutUint64(unix[:], 1800000000)
	tr := lp([]byte("reminal-helper-act-v1:"), nil, helperPub, []byte("start"), []byte(`{"session_key":"AAAA"}`), nil, nonce, unix[:])
	want := lp([]byte("reminal-helper-presence-v1:"), nil, tr, devicePub)
	if got := crypto.HelperActTranscript(helperPub, "start", []byte(`{"session_key":"AAAA"}`), "", nonce, 1800000000); hex.EncodeToString(got) != hex.EncodeToString(tr) {
		t.Fatalf("transcript %x, by hand %x", got, tr)
	}
	got := crypto.HelperPresenceChallenge(tr, devicePub)
	if hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Fatalf("challenge %x, by hand %x", got, want)
	}
	t.Logf("vector: transcript %x challenge %x (base64url %s)", tr, got, b64url.EncodeToString(got))
	if !strings.HasPrefix(hex.EncodeToString(got), presenceVectorPrefix) {
		t.Fatalf("challenge %x is not the pinned vector %s...", got, presenceVectorPrefix)
	}
}
