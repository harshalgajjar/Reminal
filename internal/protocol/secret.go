// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package protocol

// Payloads of the request_secret messages (TypeSecretAsk, TypeSecretSeen,
// TypeSecretAnswer, TypeSecretDone). Each is JSON encrypted with the session
// key, carried in a sealed frame only.

// SecretAsk is what the person is shown. Every field is always written (the
// viewer hashes the object as it came, so none may come and go): askHash is
// the SHA-256 of its canonical JSON without MachineSig, and MachineSig the
// machine key's signature over "reminal-secret-ask-v1" || session id ||
// askHash.
type SecretAsk struct {
	ID         string     `json:"id"`
	Pub        string     `json:"pub"`     // base64 X25519 public key, one-time
	Expires    int64      `json:"expires"` // unix seconds
	Session    string     `json:"session"`
	Machine    string     `json:"machine"`
	Harness    string     `json:"harness"`
	Name       string     `json:"name"`
	Why        string     `json:"why"`
	Dest       SecretDest `json:"dest"`
	Warnings   []string   `json:"warnings"`
	Confirm    bool       `json:"confirm"` // the person must tick "I understand"
	MaxLen     int        `json:"max_len"`
	MachineSig string     `json:"machine_sig,omitempty"`
}

// SecretDest is where the value goes: a file or one command's stdin.
type SecretDest struct {
	Kind      string   `json:"kind"`      // "file" or "command"
	Path      string   `json:"path"`      // file: absolute path as asked
	Argv      []string `json:"argv"`      // command: exactly as given
	Resolved  string   `json:"resolved"`  // file: real path; command: program
	Cwd       string   `json:"cwd"`       // command: where it runs
	Overwrite bool     `json:"overwrite"` // file: replaces one that is there
}

// SecretProof is an owner device's signature over an action (the same shape
// as every other owner-action proof).
type SecretProof struct {
	DevicePub string `json:"device_pub"`
	DeviceSig string `json:"device_sig"`
	Nonce     string `json:"nonce"`
	Unix      int64  `json:"unix"`
}

// SecretSeen says an owner device has the ask on screen.
type SecretSeen struct {
	ID    string      `json:"id"`
	Proof SecretProof `json:"proof"`
}

// SecretAnswer is the value encrypted to the ask's key (Epk, Ct), or a
// decline.
type SecretAnswer struct {
	ID      string      `json:"id"`
	Epk     string      `json:"epk,omitempty"`
	Ct      string      `json:"ct,omitempty"`
	Decline bool        `json:"decline,omitempty"`
	Proof   SecretProof `json:"proof"`
}

// SecretDone says how an ask ended. Outcome is one of the SecretOutcome*
// words.
type SecretDone struct {
	ID       string `json:"id"`
	Outcome  string `json:"outcome"`
	Exit     *int   `json:"exit,omitempty"`
	Withheld bool   `json:"withheld,omitempty"`
	Path     string `json:"path,omitempty"`
	// Output is a command's output (at most 4 KiB), only when it did not
	// show the key.
	Output string `json:"output,omitempty"`
	// Failed says which failure a "failed" outcome with no exit was:
	// SecretFailedFile, SecretFailedStart or SecretFailedTimeout.
	Failed string `json:"failed,omitempty"`
	// Reason is the system's short error text (at most 200 characters),
	// never anything made from the value.
	Reason string `json:"reason,omitempty"`
}

// Which failure a "failed" ask with no exit was.
const (
	SecretFailedFile    = "file"    // the file could not be written
	SecretFailedStart   = "start"   // the command did not start
	SecretFailedTimeout = "timeout" // the command ran past 60 s and was killed
)

// How an ask ends.
const (
	SecretOutcomeStored    = "stored"
	SecretOutcomeRan       = "ran"
	SecretOutcomeFailed    = "failed"
	SecretOutcomeDeclined  = "declined"
	SecretOutcomeExpired   = "expired"
	SecretOutcomeCancelled = "cancelled"
	SecretOutcomeEnded     = "ended"
)
