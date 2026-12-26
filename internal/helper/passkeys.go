// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// Passkeys are the registered passkeys, by owner device, in the state
// folder (SYSTEM and Administrators only). The file is read on every use:
// an administrator's `reminal-helper passkeys --remove` (another process)
// takes effect at once. Path "" keeps them in memory.
type Passkeys struct {
	mu   sync.Mutex
	path string
	mem  []Passkey
}

const maxPasskeyFile = 1 << 20

// OpenPasskeys opens the store and checks it can be read.
func OpenPasskeys(path string) (*Passkeys, error) {
	s := &Passkeys{path: path}
	if _, err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// load reads the store. A file that is there but unreadable is an error,
// never an empty store: what it would forget is whose passkey is whose, and
// each passkey's counter.
func (s *Passkeys) load() ([]Passkey, error) {
	if s.path == "" {
		return append([]Passkey(nil), s.mem...), nil
	}
	f, err := os.Open(s.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxPasskeyFile+1))
	if err != nil || len(raw) > maxPasskeyFile {
		return nil, errors.New("the passkey store is unreadable")
	}
	var list []Passkey
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, errors.New("the passkey store is unreadable")
	}
	return list, nil
}

func (s *Passkeys) save(list []Passkey) error {
	if s.path == "" {
		s.mem = list
		return nil
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return writeSynced(s.path, raw)
}

// All are every passkey (status lists them).
func (s *Passkeys) All() ([]Passkey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}

// ForDevice are the device's passkeys; none when the store cannot be read.
func (s *Passkeys) ForDevice(device string) []Passkey {
	all, _ := s.All()
	var out []Passkey
	for _, p := range all {
		if p.Device == device {
			out = append(out, p)
		}
	}
	return out
}

// Find is the device's passkey with credID.
func (s *Passkeys) Find(device, credID string) (Passkey, bool) {
	for _, p := range s.ForDevice(device) {
		if p.CredID == credID {
			return p, true
		}
	}
	return Passkey{}, false
}

// Add keeps a new passkey; one already registered (for any device) is
// refused.
func (s *Passkeys) Add(p Passkey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.load()
	if err != nil {
		return err
	}
	for _, q := range list {
		if q.CredID == p.CredID {
			return errors.New("that passkey is registered already")
		}
	}
	return s.save(append(list, p))
}

// SetCounter keeps a passkey's latest signature counter.
func (s *Passkeys) SetCounter(device, credID string, n uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.load()
	if err != nil {
		return err
	}
	for i := range list {
		if list[i].Device == device && list[i].CredID == credID {
			list[i].Counter = n
			return s.save(list)
		}
	}
	return ErrUnknownKey
}

// Remove drops the passkeys matching: a passkey's short name (PasskeyName),
// or a device, by its id or its fingerprint (all of that device's). It
// says what it dropped.
func (s *Passkeys) Remove(match string) ([]Passkey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.load()
	if err != nil {
		return nil, err
	}
	var keep, gone []Passkey
	for _, p := range list {
		if match != "" && (p.Device == match || DeviceName(p.Device) == match || PasskeyName(p) == match) {
			gone = append(gone, p)
		} else {
			keep = append(keep, p)
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	return gone, s.save(keep)
}

// Keep drops the passkeys of devices no longer pinned (a reinstall with
// fewer owners).
func (s *Passkeys) Keep(devices []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.load()
	if err != nil {
		return err
	}
	pinned := map[string]bool{}
	for _, d := range devices {
		pinned[d] = true
	}
	var keep []Passkey
	for _, p := range list {
		if pinned[p.Device] {
			keep = append(keep, p)
		}
	}
	if len(keep) == len(list) {
		return nil
	}
	return s.save(keep)
}

// DeviceName is a device id's fingerprint (dv_...), for people; the id
// itself when it is not one.
func DeviceName(id string) string {
	if k, err := ParseID(id); err == nil {
		return Fingerprint(k)
	}
	return id
}

// PasskeyName is a passkey's short name: the start of the SHA-256 of its
// public key, the same the page shows and the console printed when it was
// registered, so an administrator can tell which is which.
func PasskeyName(p Passkey) string {
	der, err := b64url.DecodeString(p.PublicKey)
	if err != nil {
		return "pk_unknown"
	}
	h := sha256.Sum256(der)
	return "pk_" + hex.EncodeToString(h[:6])
}

// Pairing: the first passkey of an owner device is registered only with a
// code an administrator was shown on the Windows machine itself (by
// install, or by `reminal-helper pair`), for one named device, within
// PairWindow, in at most PairTries tries; the first success closes the
// window. An agent holding a device's key can make a software passkey, but
// cannot read that code; one that sees it typed on the owner's device gets
// nothing once the owner has used it, and every owner is told of every
// passkey registered.
const (
	PairWindow = 10 * time.Minute
	PairTries  = 5
	pairLen    = 8
)

// pairAlphabet has no 0/O or 1/I: a code is read off one screen and typed
// into another. 32 letters, so a byte maps to one without bias.
const pairAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// Why a pairing is refused: the page says these differently.
var (
	ErrPairCode    = errors.New("the code does not match")
	ErrPairExpired = errors.New("the code has expired or was used: run reminal-helper pair on that computer for a new one")
	ErrPaired      = errors.New("this device has a passkey already: add another with that one")
)

// PairWindowFile is one open window.
type PairWindowFile struct {
	Code   string `json:"code"`
	Device string `json:"device"` // the owner device it is for (fingerprint)
	// Cred, when set, is the one passkey (its credential id, base64url) the
	// code may register: the page made it before it asked for the setup, so
	// another holder of the same device key who reads the code cannot pair
	// a passkey of its own with it. Unset for a code an administrator reads
	// at the computer (pair, or an install from a terminal).
	Cred    string `json:"cred,omitempty"`
	Expires int64  `json:"expires"` // unix
	Tries   int    `json:"tries"`   // wrong codes so far
}

// PairBook is the open window, in a file of the state folder: written by
// the administrator's install or pair, read and spent by the service.
// Path "" keeps it in memory.
type PairBook struct {
	mu   sync.Mutex
	path string
	mem  *PairWindowFile
	// Own, when set, is run on the file after each write (Windows: make
	// Administrators its owner when an administrator wrote it).
	Own func(path string) error
}

func OpenPairBook(path string) *PairBook { return &PairBook{path: path} }

// Open starts a new window for device, replacing any, and returns its code.
func (b *PairBook) Open(device string, now time.Time) (string, error) {
	return b.OpenFor(device, "", now)
}

// OpenFor is Open for one passkey of the device: cred, its credential id
// (base64url), when not "" (PairWindowFile.Cred).
func (b *PairBook) OpenFor(device, cred string, now time.Time) (string, error) {
	raw := make([]byte, pairLen)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	code := make([]byte, pairLen)
	for i, c := range raw {
		code[i] = pairAlphabet[int(c)%len(pairAlphabet)]
	}
	w := PairWindowFile{Code: string(code), Device: device, Cred: cred, Expires: now.Add(PairWindow).Unix()}
	b.mu.Lock()
	defer b.mu.Unlock()
	return w.Code, b.store(&w)
}

// IsOpen says whether a window is open now (pair waits on it).
func (b *PairBook) IsOpen(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	w := b.load()
	return w != nil && now.Unix() < w.Expires && w.Tries < PairTries
}

// Try spends a try of the open window for device: nil when code is its
// code and, for a window opened for one passkey, cred is that passkey (the
// window is then closed, so a code is used once), ErrPairCode for another
// code, device or passkey (the fifth closes it), ErrPairExpired when none
// is open or it ran out.
func (b *PairBook) Try(device, code, cred string, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	w := b.load()
	if w == nil || now.Unix() >= w.Expires || w.Tries >= PairTries {
		_ = b.store(nil)
		return ErrPairExpired
	}
	codeOK := subtle.ConstantTimeCompare([]byte(normCode(code)), []byte(w.Code)) == 1
	credOK := w.Cred == "" || subtle.ConstantTimeCompare([]byte(cred), []byte(w.Cred)) == 1
	if codeOK && credOK && subtle.ConstantTimeCompare([]byte(device), []byte(w.Device)) == 1 {
		return b.store(nil)
	}
	w.Tries++
	if w.Tries >= PairTries {
		_ = b.store(nil)
	} else {
		_ = b.store(w)
	}
	return ErrPairCode
}

// normCode reads a typed code: case, spaces and dashes do not matter.
func normCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' {
			return -1
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(s)))
}

func (b *PairBook) load() *PairWindowFile {
	if b.path == "" {
		return b.mem
	}
	f, err := os.Open(b.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return nil
	}
	var w PairWindowFile
	if json.Unmarshal(raw, &w) != nil || len(w.Code) != pairLen || w.Device == "" {
		return nil
	}
	return &w
}

func (b *PairBook) store(w *PairWindowFile) error {
	if b.path == "" {
		b.mem = w
		return nil
	}
	if w == nil {
		if err := os.Remove(b.path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	raw, err := json.Marshal(w)
	if err != nil {
		return err
	}
	if err := writeSynced(b.path, raw); err != nil {
		return err
	}
	if b.Own != nil {
		return b.Own(b.path)
	}
	return nil
}
