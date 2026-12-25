// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"reminal/internal/crypto"
)

// ActWindow is how long after it was made an act is still taken, and
// ActAhead how far in the future its time may be (a device's clock running
// a little fast). The nonce set is what stops a replay; the window bounds
// how long a nonce must be remembered.
const (
	ActWindow = 30 * time.Second
	ActAhead  = 5 * time.Second
)

// maxNonces bounds the set of nonces taken in the window. Far above what an
// owner's device sends in 30 s (a frame stream is ten a second); when full,
// acts are refused, never an old nonce evicted to make room for its replay.
const maxNonces = 4096

// Why an act is refused. Every refusal is logged with one of these.
var (
	ErrMalformed   = errors.New("the act could not be read")
	ErrWrongHelper = errors.New("the act is for another helper")
	ErrStale       = errors.New("the act is too old")
	ErrFuture      = errors.New("the act is dated in the future")
	ErrBeforeStart = errors.New("the act was made before this helper started")
	ErrSignature   = errors.New("the signature did not verify")
	ErrNotOwner    = errors.New("the signing device is not an owner pinned at install")
	ErrCommand     = errors.New("the command is not one this helper takes")
	ErrOwnerOnly   = errors.New("only the owner can do this, never an agent")
	ErrAgentsOff   = errors.New("agents are not allowed to act on this machine")
	ErrAgentsOther = errors.New("agents were allowed from another device: only that device's agents may act")
	ErrReplay      = errors.New("the act has been used already")
	ErrBusy        = errors.New("too many acts at once; try again shortly")
	ErrNotPinned   = errors.New("that device is not pinned on this helper")
	ErrLastOwner   = errors.New("that is the last pinned device: re-install the helper with other owners, or uninstall it, instead")
)

// Gate decides whether to take an act. It holds the owner devices pinned at
// install (less any revoked since), the nonces taken in the window, and
// whether agents may act now.
type Gate struct {
	helperPub ed25519.PublicKey
	started   time.Time

	// mono is how long the gate has existed, on the monotonic clock: nonces
	// are kept by when they were taken in real time, so a wall clock set
	// forward and back cannot make the set forget one while its act is in
	// the window again.
	mono func() time.Duration

	mu         sync.Mutex
	owners     map[string]bool // base64 of each pinned device key
	seen       map[string]seenNonce
	agentUntil time.Time // agents may act until then; zero = never
	agentBy    string    // the full id (ID) of the device whose passkey allowed them: only its agents act
	// forgotten is the newest made time of a nonce forgotten so far: an act
	// made then or before is refused, so a wall clock set back cannot bring
	// a forgotten act into the window again.
	forgotten time.Time
}

// seenNonce is when a nonce was taken, in real (monotonic) time, and when
// its act says it was made. It is forgotten only when both are past the
// window: real time so a clock set forward cannot forget it early, the
// made time so a clock set back cannot bring its act into the window again.
type seenNonce struct {
	at   time.Duration
	made time.Time
}

// NewGate makes the gate for a helper started at started: no agent allowed,
// no nonce taken.
func NewGate(helperPub ed25519.PublicKey, owners []ed25519.PublicKey, started time.Time) *Gate {
	base := time.Now()
	g := &Gate{helperPub: helperPub, owners: map[string]bool{}, started: started, seen: map[string]seenNonce{},
		mono: func() time.Duration { return time.Since(base) }}
	for _, o := range owners {
		g.owners[base64.StdEncoding.EncodeToString(o)] = true
	}
	return g
}

// Taken is an act the gate took: its checked request, who signed it, and
// for whom.
type Taken struct {
	Request
	Device   string // the signing device's fingerprint (dv_...), as `reminal owners` shows it: for people
	DeviceID string // its full id (ID): what passkeys, sessions and pairing are keyed by
	Actor    string // "" for the owner, "agent:<name>"
}

// Take checks an act and, when it holds, spends its nonce. The checks run
// cheapest first, and the nonce is spent last, so a forged act can never use
// up a nonce or fill the set.
func (g *Gate) Take(a Act, now time.Time) (Taken, error) {
	pub, err := base64.StdEncoding.DecodeString(a.DevicePub)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return Taken{}, ErrMalformed
	}
	sig, err := base64.StdEncoding.DecodeString(a.Sig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return Taken{}, ErrMalformed
	}
	nonce, err := base64.StdEncoding.DecodeString(a.Nonce)
	// One spelling of the nonce: other spellings of the same bytes would be
	// new entries in the set for one signed act.
	if err != nil || len(nonce) < 16 || base64.StdEncoding.EncodeToString(nonce) != a.Nonce {
		return Taken{}, ErrMalformed
	}
	if !validActor(a.Actor) {
		return Taken{}, ErrMalformed
	}
	if hp, err := ParseID(a.Helper); err != nil || !hp.Equal(g.helperPub) {
		return Taken{}, ErrWrongHelper
	}
	made := time.Unix(a.Unix, 0)
	switch {
	case now.Sub(made) > ActWindow:
		return Taken{}, ErrStale
	case made.Sub(now) > ActAhead:
		return Taken{}, ErrFuture
	case a.Unix <= g.started.Unix():
		// The nonces taken before a restart are gone; acts from before it,
		// or from the second it started in, are therefore refused, so none
		// can be taken twice across one.
		return Taken{}, ErrBeforeStart
	}
	if !crypto.VerifyOwner(pub, crypto.HelperActTranscript(g.helperPub, a.Command, []byte(a.Args), a.Actor, nonce, a.Unix), sig) {
		return Taken{}, ErrSignature
	}
	if !g.IsOwner(pub) {
		return Taken{}, ErrNotOwner
	}
	req, err := ParseRequest(a.Command, a.Args)
	if err != nil {
		return Taken{}, fmt.Errorf("%w: %v", ErrCommand, err)
	}
	if req.Command == CmdAgentAllow {
		if u := time.Unix(req.Until, 0); !u.After(now) || u.Sub(now) > MaxAllow {
			return Taken{}, fmt.Errorf("%w: agents can be allowed for at most %v from now", ErrCommand, MaxAllow)
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	// Again under the lock: a revoke taken since the check above wins, so
	// no act of a revoked device is taken once Revoke has returned.
	if !g.owners[base64.StdEncoding.EncodeToString(pub)] {
		return Taken{}, ErrNotOwner
	}
	if a.Actor != "" {
		if ownerOnly[a.Command] {
			return Taken{}, ErrOwnerOnly
		}
		if !now.Before(g.agentUntil) {
			return Taken{}, ErrAgentsOff
		}
		// The allow is the allowing device's: another pinned device's key
		// (no passkey needed for an agent's act) cannot act under it.
		if ID(pub) != g.agentBy {
			return Taken{}, ErrAgentsOther
		}
	}
	at := g.mono()
	for k, s := range g.seen {
		if at-s.at > ActWindow+ActAhead && now.Sub(s.made) > ActWindow {
			delete(g.seen, k)
			if s.made.After(g.forgotten) {
				g.forgotten = s.made
			}
		}
	}
	if !made.After(g.forgotten) {
		return Taken{}, ErrStale
	}
	if _, dup := g.seen[a.Nonce]; dup {
		return Taken{}, ErrReplay
	}
	if len(g.seen) >= maxNonces {
		return Taken{}, ErrBusy
	}
	g.seen[a.Nonce] = seenNonce{at: at, made: made}
	return Taken{Request: req, Device: Fingerprint(pub), DeviceID: ID(pub), Actor: a.Actor}, nil
}

// IsOwner reports whether a device key was pinned at install.
func (g *Gate) IsOwner(pub []byte) bool {
	if len(pub) != ed25519.PublicKeySize {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.owners[base64.StdEncoding.EncodeToString(pub)]
}

// Owners are the devices pinned now, in a stable order.
func (g *Gate) Owners() []ed25519.PublicKey {
	g.mu.Lock()
	defer g.mu.Unlock()
	keys := make([]string, 0, len(g.owners))
	for k := range g.owners {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ed25519.PublicKey, 0, len(keys))
	for _, k := range keys {
		b, _ := base64.StdEncoding.DecodeString(k)
		out = append(out, ed25519.PublicKey(b))
	}
	return out
}

// Revoke unpins one device. save is given the devices left and must store
// them for good (the config) before the gate stops taking the device's
// acts; when it fails nothing changes. The last device is never revoked:
// with none left nobody could reach the helper, which is uninstall's job.
// An allow the device gave ends with it; agentsEnded says so.
func (g *Gate) Revoke(pub ed25519.PublicKey, save func(left []ed25519.PublicKey) error) (agentsEnded bool, err error) {
	k := base64.StdEncoding.EncodeToString(pub)
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.owners[k] {
		return false, ErrNotPinned
	}
	if len(g.owners) == 1 {
		return false, ErrLastOwner
	}
	var left []ed25519.PublicKey
	for o := range g.owners {
		if o != k {
			b, _ := base64.StdEncoding.DecodeString(o)
			left = append(left, ed25519.PublicKey(b))
		}
	}
	if err := save(left); err != nil {
		return false, err
	}
	delete(g.owners, k)
	if !g.agentUntil.IsZero() && g.agentBy == ID(pub) {
		g.agentUntil, g.agentBy = time.Time{}, ""
		return true, nil
	}
	return false, nil
}

// AllowAgents lets the agents of one device (its full id) act until
// until; EndAgents stops them now.
func (g *Gate) AllowAgents(until time.Time, device string) {
	g.mu.Lock()
	g.agentUntil, g.agentBy = until, device
	g.mu.Unlock()
}

// EndAgents stops agents now, and says whether they were allowed.
func (g *Gate) EndAgents() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	was := !g.agentUntil.IsZero()
	g.agentUntil, g.agentBy = time.Time{}, ""
	return was
}

// ExpireAgents reports, once, that an allow has run out by itself: true
// the first time it is asked after the allow's end, and the allow cleared.
func (g *Gate) ExpireAgents(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.agentUntil.IsZero() || now.Before(g.agentUntil) {
		return false
	}
	g.agentUntil, g.agentBy = time.Time{}, ""
	return true
}

// AgentsUntil is when agents stop being allowed; zero when they are not now.
func (g *Gate) AgentsUntil(now time.Time) time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !now.Before(g.agentUntil) {
		return time.Time{}
	}
	return g.agentUntil
}

// Fingerprint is a device key's short name, the one `reminal owners` lists.
func Fingerprint(pub []byte) string {
	h := sha256.Sum256(pub)
	return "dv_" + hex.EncodeToString(h[:4])
}

// validActor: the owner (""), or an agent with a short printable name.
func validActor(s string) bool {
	if s == "" {
		return true
	}
	name, ok := strings.CutPrefix(s, "agent:")
	if !ok || name == "" || len(name) > 64 {
		return false
	}
	// Printable ASCII only: anything else (controls, a right-to-left
	// override, line separators, combining marks, look-alike letters) can
	// make a name read as something else in a notice.
	for i := 0; i < len(name); i++ {
		if name[i] < 0x20 || name[i] > 0x7E {
			return false
		}
	}
	return true
}
