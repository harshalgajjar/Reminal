// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"reminal/internal/protocol"
	"reminal/internal/session"
)

// request_secret, the session side. An agent in this session asks (control
// verb "secret"), this process makes a one-time X25519 key, signs the ask
// with the machine key, and sends it sealed to the viewers. An enrolled
// owner device answers with the value encrypted to that key and an owner
// proof bound to the ask and the ciphertext. The value is opened here,
// written to a 0600 file or piped to one approved command's stdin, wiped,
// and the caller is told only the outcome: never the value.

const (
	secretExpiryDefault = 10 * time.Minute
	secretExpiryMax     = 30 * time.Minute
	secretWaitDefault   = 100 * time.Second
	secretWaitMax       = 110 * time.Second
	secretAsksPerHour   = 5
	secretCmdOutCap     = 64 << 10
	secretAgentOutCap   = 4 << 10
	secretDoneKeep      = 30 * time.Minute
)

// secretCallerOK: the process asking runs in this session (as the browser
// verb's check). A variable for tests.
var secretCallerOK = func(peer int) bool { return session.NearestSessionPID(peer) == os.Getpid() }

// secretCmdTimeout is how long the command may run (a test's own).
var secretCmdTimeout = 60 * time.Second

// secretExpiryMin is the shortest expiry an ask may ask for (a test's own).
var secretExpiryMin = time.Minute

// SecretReq is what an agent asks for.
type SecretReq struct {
	Name      string   `json:"name"`
	Why       string   `json:"why"`
	ToFile    string   `json:"to_file,omitempty"`
	ToCommand []string `json:"to_command,omitempty"`
	Overwrite bool     `json:"overwrite,omitempty"`
	Expires   int      `json:"expires,omitempty"` // minutes
	Wait      int      `json:"wait,omitempty"`    // seconds
	Cwd       string   `json:"cwd,omitempty"`
}

// SecretResult is all the agent is told. It never holds the value.
type SecretResult struct {
	Status         string `json:"status"`
	Handle         string `json:"handle,omitempty"`
	Ask            string `json:"ask,omitempty"`
	Length         int    `json:"length,omitempty"`
	Path           string `json:"path,omitempty"`
	Exit           *int   `json:"exit,omitempty"`
	Output         string `json:"output,omitempty"`
	OutputWithheld string `json:"output_withheld,omitempty"`
	Failed         string `json:"failed,omitempty"` // file, start or timeout
	Reason         string `json:"reason,omitempty"` // the system's words
	SeenOn         *int   `json:"seen_on,omitempty"`
	EndsIn         string `json:"ends_in,omitempty"`
	Next           string `json:"next,omitempty"`
	Message        string `json:"message,omitempty"`
}

type secretAsk struct {
	ask     protocol.SecretAsk
	hash    []byte
	privRaw []byte // the one-time private key's bytes, zeroed when the ask ends
	where   *secretWhere
	expires time.Time
	claimed bool
	seen    map[string]bool
	done    chan struct{}
	result  SecretResult
	timer   *time.Timer
}

type secretStore struct {
	mu      sync.Mutex
	open    *secretAsk
	made    []time.Time
	results map[string]secretDoneRec
	// finishing counts asks claimed and not yet finished (claim, then
	// finishSecret), so endSecrets can wait until none is mid-way.
	finishing sync.WaitGroup
	// work counts the answer handlers runReader started, so whoever ends the
	// session can wait for them.
	work sync.WaitGroup
}

// claimLocked marks s as being finished by its caller. Called with
// secrets.mu held; the caller then calls finishSecret.
func (st *secretStore) claimLocked(s *secretAsk) {
	s.claimed = true
	st.finishing.Add(1)
}

// endSecrets ends the open ask, if any, as the session ends (outcome
// "ended"), and returns once every ask claimed before it has finished:
// its viewers told and its audit line written.
func (a *Agent) endSecrets() {
	a.secrets.mu.Lock()
	s := a.secrets.open
	if s != nil && !s.claimed {
		a.secrets.claimLocked(s)
	} else {
		s = nil
	}
	a.secrets.mu.Unlock()
	if s != nil {
		a.finishSecret(s, SecretResult{Status: protocol.SecretOutcomeEnded, Handle: s.ask.ID, Message: "The session ended. Ask again if you still need the key."},
			protocol.SecretDone{ID: s.ask.ID, Outcome: protocol.SecretOutcomeEnded}, "")
	}
	a.secrets.finishing.Wait()
}

type secretDoneRec struct {
	res SecretResult
	at  time.Time
}

func secretID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "sk_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:])), nil
}

// secretControlCaller checks the peer on the control socket.
func secretControlCaller(conn net.Conn) error {
	if conn == nil {
		return nil
	}
	peer, err := peerPID(conn)
	if err != nil {
		return errors.New("cannot tell which process is asking")
	}
	if !secretCallerOK(peer) {
		return errors.New("only a program running in this session can ask for a key in it")
	}
	return nil
}

// handleSecretControl is the verb "secret <base64 json SecretReq>": make the
// ask, send it, wait up to its wait for the outcome. Replies base64 JSON of
// a SecretResult.
func (a *Agent) handleSecretControl(conn net.Conn, b64 string) (string, error) {
	if err := secretControlCaller(conn); err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return "", errors.New("bad request")
	}
	var req SecretReq
	if json.Unmarshal(raw, &req) != nil {
		return "", errors.New("bad request")
	}
	s, err := a.newSecretAsk(req)
	if err != nil {
		return "", err
	}
	a.sendSecretAsk(s)
	return encodeSecretResult(a.waitSecret(s.ask.ID, secretWaitFor(req.Wait))), nil
}

// handleSecretWaitControl is "secret-wait <id> [secs]".
func (a *Agent) handleSecretWaitControl(conn net.Conn, args string) (string, error) {
	if err := secretControlCaller(conn); err != nil {
		return "", err
	}
	f := strings.Fields(args)
	if len(f) == 0 {
		return "", errors.New("which ask?")
	}
	secs := 0
	if len(f) > 1 {
		secs, _ = strconv.Atoi(f[1])
	}
	return encodeSecretResult(a.waitSecret(f[0], secretWaitFor(secs))), nil
}

// handleSecretCancelControl is "secret-cancel <id>".
func (a *Agent) handleSecretCancelControl(conn net.Conn, id string) (string, error) {
	if err := secretControlCaller(conn); err != nil {
		return "", err
	}
	id = strings.TrimSpace(id)
	a.secrets.mu.Lock()
	s := a.secrets.open
	if s == nil || s.ask.ID != id || s.claimed {
		a.secrets.mu.Unlock()
		return encodeSecretResult(a.waitSecret(id, 0)), nil
	}
	a.secrets.claimLocked(s)
	a.secrets.mu.Unlock()
	a.finishSecret(s, SecretResult{Status: protocol.SecretOutcomeCancelled, Handle: id}, protocol.SecretDone{ID: id, Outcome: protocol.SecretOutcomeCancelled}, "")
	return encodeSecretResult(a.waitSecret(id, 0)), nil
}

func secretWaitFor(secs int) time.Duration {
	if secs < 0 {
		return 0
	}
	if secs == 0 {
		return secretWaitDefault
	}
	d := time.Duration(secs) * time.Second
	if d > secretWaitMax {
		d = secretWaitMax
	}
	return d
}

func encodeSecretResult(r SecretResult) string {
	b, _ := json.Marshal(r)
	return base64.StdEncoding.EncodeToString(b)
}

// newSecretAsk validates a request and makes the ask (one open at a time,
// secretAsksPerHour an hour).
func (a *Agent) newSecretAsk(req SecretReq) (*secretAsk, error) {
	if a.box == nil || a.frameKeys() == nil {
		return nil, errors.New("this session cannot send an ask sealed")
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Why = strings.TrimSpace(req.Why)
	if req.Name == "" || len(req.Name) > 128 || !secretTextOK(req.Name) {
		return nil, errors.New("name must be 1 to 128 characters, with no control or invisible characters")
	}
	if req.Why == "" || len(req.Why) > 500 || !secretTextOK(req.Why) {
		return nil, errors.New("why must be 1 to 500 characters, with no control or invisible characters")
	}
	if (req.ToFile == "") == (len(req.ToCommand) == 0) {
		return nil, errors.New("give exactly one of to_file or to_command")
	}
	exp := secretExpiryDefault
	if req.Expires != 0 {
		exp = time.Duration(req.Expires) * time.Minute
		if exp < secretExpiryMin || exp > secretExpiryMax {
			return nil, errors.New("expires must be 1 to 30 minutes")
		}
	}
	cwd := req.Cwd
	if cwd == "" {
		a.metaMu.Lock()
		cwd = a.cwd
		a.metaMu.Unlock()
	}
	var where *secretWhere
	var err error
	if req.ToFile != "" {
		if req.Overwrite {
			where, err = secretFileDest(req.ToFile, true, cwd)
		} else {
			where, err = secretFileDest(req.ToFile, false, cwd)
		}
	} else {
		where, err = secretCommandDest(req.ToCommand, cwd)
	}
	if err != nil {
		return nil, err
	}
	now := time.Now()
	a.secrets.mu.Lock()
	if a.secrets.open != nil {
		a.secrets.mu.Unlock()
		return nil, fmt.Errorf("an ask is already open in this session (%s): wait for it or cancel it first", a.secrets.open.ask.ID)
	}
	kept := a.secrets.made[:0]
	for _, t := range a.secrets.made {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	a.secrets.made = kept
	if len(kept) >= secretAsksPerHour {
		a.secrets.mu.Unlock()
		return nil, errors.New("this session has asked for 5 keys in the last hour: try again later")
	}
	a.secrets.mu.Unlock()

	id, err := secretID()
	if err != nil {
		return nil, err
	}
	// The one-time key is kept as its raw bytes only, so it can be zeroed:
	// the ecdh key made from them to open the answer lives for that alone.
	privRaw := make([]byte, 32)
	if _, err := rand.Read(privRaw); err != nil {
		return nil, err
	}
	priv, err := ecdh.X25519().NewPrivateKey(privRaw)
	if err != nil {
		wipe(privRaw)
		return nil, err
	}
	pubRaw := priv.PublicKey().Bytes()
	priv = nil
	a.metaMu.Lock()
	name := a.name
	a.metaMu.Unlock()
	if name == "" {
		name = a.sessionID
	}
	host, _ := os.Hostname()
	harness := ""
	if a.term != nil {
		_, harness = a.inFront()
	} else {
		a.metaMu.Lock()
		harness = a.attnFG
		a.metaMu.Unlock()
	}
	warnings := where.warnings
	if warnings == nil {
		warnings = []string{}
	}
	ask := protocol.SecretAsk{
		ID: id, Pub: base64.StdEncoding.EncodeToString(pubRaw),
		Expires: now.Add(exp).Unix(),
		Session: secretCleanText(name), Machine: secretCleanText(host), Harness: secretCleanText(strings.TrimPrefix(harness, "-")),
		Name: req.Name, Why: req.Why, Dest: where.dest, Warnings: warnings, Confirm: where.confirm, MaxLen: secretMaxValue,
		// On Linux a program of the same user can read the command's stdin
		// while it runs (/proc/<pid>/fd/0): the person is told.
		LinuxStdinNote: where.dest.Kind == "command" && runtime.GOOS == "linux",
	}
	hash, err := secretAskHash(ask)
	if err != nil {
		return nil, err
	}
	mk, err := loadOrCreateMachineKey()
	if err != nil {
		return nil, errors.New("the machine key could not be read")
	}
	ask.MachineSig = base64.StdEncoding.EncodeToString(ed25519.Sign(mk, secretAskSigMsg(a.sessionID, hash)))
	s := &secretAsk{ask: ask, hash: hash, privRaw: privRaw, where: where, expires: time.Unix(ask.Expires, 0), seen: map[string]bool{}, done: make(chan struct{})}

	a.secrets.mu.Lock()
	if a.secrets.open != nil {
		a.secrets.mu.Unlock()
		return nil, errors.New("an ask is already open in this session")
	}
	a.secrets.open = s
	a.secrets.made = append(a.secrets.made, now)
	s.timer = time.AfterFunc(time.Until(s.expires), func() { a.expireSecret(s) })
	a.secrets.mu.Unlock()
	return s, nil
}

func (a *Agent) expireSecret(s *secretAsk) {
	a.secrets.mu.Lock()
	if a.secrets.open != s || s.claimed {
		a.secrets.mu.Unlock()
		return
	}
	a.secrets.claimLocked(s)
	a.secrets.mu.Unlock()
	a.finishSecret(s, SecretResult{Status: protocol.SecretOutcomeExpired, Handle: s.ask.ID, Message: "The ask ended before it was answered. You can ask again."},
		protocol.SecretDone{ID: s.ask.ID, Outcome: protocol.SecretOutcomeExpired}, "")
}

// finishSecret ends an ask: its key dropped, viewers told, the audit line
// written, and only then waiters woken: whoever is told the outcome may
// rely on everything about the ask being done. The caller has claimed it
// (claimLocked).
func (a *Agent) finishSecret(s *secretAsk, res SecretResult, done protocol.SecretDone, device string) {
	defer a.secrets.finishing.Done()
	a.secrets.mu.Lock()
	wipe(s.privRaw) // the one-time key: nothing can open an answer to it now
	s.privRaw = nil
	if s.timer != nil {
		s.timer.Stop()
	}
	a.secrets.mu.Unlock()
	// Signed by the machine, as the ask is: a relay or a guest (who holds
	// the session key) cannot make a done up.
	if mk, err := loadOrCreateMachineKey(); err == nil {
		if msg, err := secretDoneSigMsg(a.sessionID, done); err == nil {
			done.MachineSig = base64.StdEncoding.EncodeToString(ed25519.Sign(mk, msg))
		}
	}
	a.sendSecretMsg(protocol.TypeSecretDone, done)
	a.secretAudit(s, done.Outcome, device)
	a.secrets.mu.Lock()
	if a.secrets.open == s {
		a.secrets.open = nil
	}
	if a.secrets.results == nil {
		a.secrets.results = map[string]secretDoneRec{}
	}
	for k, r := range a.secrets.results {
		if time.Since(r.at) > secretDoneKeep {
			delete(a.secrets.results, k)
		}
	}
	a.secrets.results[s.ask.ID] = secretDoneRec{res: res, at: time.Now()}
	s.result = res
	a.secrets.mu.Unlock()
	close(s.done)
}

// waitSecret waits up to d for the ask's outcome.
func (a *Agent) waitSecret(id string, d time.Duration) SecretResult {
	a.secrets.mu.Lock()
	if r, ok := a.secrets.results[id]; ok {
		a.secrets.mu.Unlock()
		return r.res
	}
	s := a.secrets.open
	if s == nil || s.ask.ID != id {
		a.secrets.mu.Unlock()
		return SecretResult{Status: protocol.SecretOutcomeEnded, Handle: id, Message: "No such ask is open in this session (it ended, or the session restarted). Ask again if you still need the key."}
	}
	a.secrets.mu.Unlock()
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-s.done:
		case <-t.C:
		}
	}
	select {
	case <-s.done:
		a.secrets.mu.Lock()
		r := s.result
		a.secrets.mu.Unlock()
		return r
	default:
	}
	a.secrets.mu.Lock()
	seen := len(s.seen)
	a.secrets.mu.Unlock()
	left := time.Until(s.expires).Round(time.Minute)
	if left < time.Minute {
		left = time.Minute
	}
	res := SecretResult{Status: "waiting", Ask: id, SeenOn: &seen, EndsIn: strings.TrimSuffix(left.String(), "0s"),
		Next: "call again with ask to keep waiting; tell the person on screen to open this session in reminal"}
	if len(a.viewerConns()) == 0 {
		res.Message = "No one has reminal open on this session right now."
	}
	return res
}

// sendSecretAsk sends the open ask (again) to every viewer.
func (a *Agent) sendSecretAsk(s *secretAsk) {
	if s == nil {
		return
	}
	a.sendSecretMsg(protocol.TypeSecretAsk, s.ask)
}

// resendSecretAsk re-sends the open ask, for a viewer that has just joined.
func (a *Agent) resendSecretAsk() {
	a.secrets.mu.Lock()
	s := a.secrets.open
	if s != nil && s.claimed {
		s = nil
	}
	a.secrets.mu.Unlock()
	a.sendSecretAsk(s)
}

// sendSecretMsg writes a secret_* message, sealed only, to every viewer.
func (a *Agent) sendSecretMsg(t protocol.MessageType, payload any) {
	if a.box == nil {
		return
	}
	k := a.frameKeys()
	if k == nil {
		return
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	enc, err := a.box.Encrypt(b)
	if err != nil {
		return
	}
	msg := protocol.Message{Type: t, Data: enc}
	for _, c := range a.viewerConns() {
		a.writeMu.Lock()
		a.seal.outCtr++
		frame, err := a.sealedFrame(k, msg, a.seal.outCtr)
		if err == nil {
			_ = a.writeRaw(c, frame)
		}
		a.writeMu.Unlock()
	}
}

// handleSecretSeen notes that an owner device has the ask on screen.
func (a *Agent) handleSecretSeen(msg protocol.Message) {
	if msg.Stream == 0 || a.box == nil {
		return
	}
	pt, err := a.box.Decrypt(msg.Data)
	if err != nil {
		return
	}
	var in protocol.SecretSeen
	if json.Unmarshal(pt, &in) != nil {
		return
	}
	a.secrets.mu.Lock()
	s := a.secrets.open
	a.secrets.mu.Unlock()
	if s == nil || s.ask.ID != in.ID {
		return
	}
	if a.verifyOwnerAction(ownerProof(in.Proof), secretSeenAction(s.ask.ID, s.hash)) != "" {
		return
	}
	a.secrets.mu.Lock()
	s.seen[in.Proof.DevicePub] = true
	a.secrets.mu.Unlock()
}

// handleSecretAnswer takes an owner's answer: sealed, to the open ask, in
// time, with an owner proof over the ask and this ciphertext. Anything else
// is dropped and the ask stays open: a guest cannot spend it.
func (a *Agent) handleSecretAnswer(msg protocol.Message) {
	if msg.Stream == 0 || a.box == nil {
		return
	}
	pt, err := a.box.Decrypt(msg.Data)
	if err != nil {
		return
	}
	var in protocol.SecretAnswer
	if json.Unmarshal(pt, &in) != nil {
		return
	}
	a.secrets.mu.Lock()
	s := a.secrets.open
	if s == nil || s.ask.ID != in.ID || s.claimed || s.privRaw == nil || !time.Now().Before(s.expires) {
		a.secrets.mu.Unlock()
		return
	}
	a.secrets.mu.Unlock()
	var epk, ct []byte
	action := secretDeclineAction(s.ask.ID, s.hash)
	if !in.Decline {
		epk, err = base64.StdEncoding.DecodeString(in.Epk)
		if err != nil {
			return
		}
		ct, err = base64.StdEncoding.DecodeString(in.Ct)
		if err != nil {
			return
		}
		action = secretAnswerAction(s.ask.ID, s.hash, epk, ct)
	}
	if a.verifyOwnerAction(ownerProof(in.Proof), action) != "" {
		return
	}
	a.secrets.mu.Lock()
	if a.secrets.open != s || s.claimed || s.privRaw == nil {
		a.secrets.mu.Unlock()
		return
	}
	a.secrets.claimLocked(s)
	// One answer: the key is taken out of the ask and zeroed as soon as
	// the answer is opened, so nothing after this one can be opened.
	privRaw := s.privRaw
	s.privRaw = nil
	a.secrets.mu.Unlock()
	priv, perr := ecdh.X25519().NewPrivateKey(privRaw)
	wipe(privRaw)
	device := deviceLabel(in.Proof.DevicePub)
	id := s.ask.ID
	if in.Decline {
		a.finishSecret(s, SecretResult{Status: protocol.SecretOutcomeDeclined, Handle: id, Message: "The person declined. Do not ask again for the same thing unless they say so."},
			protocol.SecretDone{ID: id, Outcome: protocol.SecretOutcomeDeclined}, device)
		return
	}
	var value, outKey []byte
	if perr == nil {
		value, outKey, err = openSecretOut(priv, s.hash, epk, ct)
	}
	priv = nil
	if perr != nil || err != nil {
		a.finishSecret(s, SecretResult{Status: protocol.SecretOutcomeFailed, Handle: id, Message: "The answer could not be opened. You can ask again."},
			protocol.SecretDone{ID: id, Outcome: protocol.SecretOutcomeFailed}, device)
		return
	}
	value = secretTrimValue(value)
	res, done := a.deliverSecret(s, value)
	secretLeakControl(a, value)
	wipe(value)
	// What the command printed and why it failed go back to the device that
	// answered only: every viewer, PIN guests too, reads a secret_done.
	done.OutputCt, done.OutputNonce, _ = sealForDevice(outKey, s.hash, res.Output)
	done.ReasonCt, done.ReasonNonce, _ = sealForDevice(outKey, s.hash, res.Reason)
	wipe(outKey)
	a.finishSecret(s, res, done, device)
}

func deviceLabel(pub64 string) string {
	pub, err := base64.StdEncoding.DecodeString(pub64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return ""
	}
	return ownerID(ed25519.PublicKey(pub))
}

// secretTrimValue drops a trailing CR/LF from a single-line value; a
// multi-line value is kept byte for byte.
func secretTrimValue(v []byte) []byte {
	t := bytes.TrimRight(v, "\r\n")
	if bytes.ContainsAny(t, "\r\n") {
		return v
	}
	return t
}

// deliverSecret writes or pipes the value. Results are built from fixed
// words: never from the value.
func (a *Agent) deliverSecret(s *secretAsk, value []byte) (SecretResult, protocol.SecretDone) {
	id := s.ask.ID
	n := len(value)
	if s.where.dest.Kind == "file" {
		if err := secretWriteFile(s.where, value); err != nil {
			why := secretReason(err, value)
			return SecretResult{Status: protocol.SecretOutcomeFailed, Handle: id, Failed: protocol.SecretFailedFile, Reason: why, Message: "Not stored. You can ask again."},
				protocol.SecretDone{ID: id, Outcome: protocol.SecretOutcomeFailed, Failed: protocol.SecretFailedFile}
		}
		p := s.where.dest.Resolved
		return SecretResult{Status: protocol.SecretOutcomeStored, Handle: id, Length: n, Path: p, Message: "Stored. Do not read the file back or print it."},
			protocol.SecretDone{ID: id, Outcome: protocol.SecretOutcomeStored, Path: p}
	}
	code, out, failed, ferr := runSecretCommand(s.where, value)
	if failed != "" {
		why := secretReason(ferr, value)
		msg := "The command did not start. The key was not kept. You can ask again."
		if failed == protocol.SecretFailedTimeout {
			why = ""
			msg = "The command ran past 60 seconds and was stopped. The key was not kept. You can ask again."
		}
		return SecretResult{Status: protocol.SecretOutcomeFailed, Handle: id, Failed: failed, Reason: why, Message: msg},
			protocol.SecretDone{ID: id, Outcome: protocol.SecretOutcomeFailed, Failed: failed}
	}
	c := code
	res := SecretResult{Status: protocol.SecretOutcomeRan, Handle: id, Length: n, Exit: &c}
	done := protocol.SecretDone{ID: id, Outcome: protocol.SecretOutcomeRan, Exit: &c}
	if code != 0 {
		done.Outcome = protocol.SecretOutcomeFailed
		res.Message = "The command failed. The key was not kept. You can ask again."
	}
	if secretOutputHas(out, value) {
		res.OutputWithheld = "it contained the key"
		done.Withheld = true
	} else {
		res.Output = clipUTF8(out, secretAgentOutCap)
	}
	wipe(out)
	return res, done
}

func clipUTF8(b []byte, max int) string {
	if len(b) > max {
		b = b[:max]
	}
	return strings.ToValidUTF8(string(b), "")
}

// capBuf keeps the first max bytes written to it and drops the rest.
type capBuf struct {
	mu  sync.Mutex
	b   []byte
	max int
}

func (c *capBuf) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := c.max - len(c.b); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		c.b = append(c.b, p[:room]...)
	}
	return len(p), nil
}

// runSecretCommand runs the approved program (the one checked at ask time)
// with the value on stdin only: no shell, no terminal, environment without
// REMINAL_*, output captured, 60 s at most, then its whole group killed.
// failed is "" when it ran to an exit, else SecretFailedStart (with the
// error) or SecretFailedTimeout.
func runSecretCommand(w *secretWhere, value []byte) (code int, out []byte, failed string, ferr error) {
	if id, ok := statID(w.dest.Resolved); !ok || id != w.progID {
		return 0, nil, protocol.SecretFailedStart, errors.New("the program changed after the ask")
	}
	ctx, cancel := context.WithTimeout(context.Background(), secretCmdTimeout)
	defer cancel()
	cmd := exec.Command(w.dest.Resolved)
	cmd.Args = append([]string{}, w.dest.Argv...)
	cmd.Dir = w.dest.Cwd
	for _, e := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(e), "REMINAL_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	buf := &capBuf{max: secretCmdOutCap}
	cmd.Stdout, cmd.Stderr = buf, buf
	cmd.WaitDelay = 2 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return 0, nil, protocol.SecretFailedStart, err
	}
	secretCmdAttrs(cmd)
	if err := cmd.Start(); err != nil {
		return 0, nil, protocol.SecretFailedStart, err
	}
	proc, _ := secretAfterStart(cmd)
	defer proc.close()
	in := append([]byte(nil), value...)
	go func() {
		_, _ = stdin.Write(in)
		_ = stdin.Close()
		wipe(in)
	}()
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	var werr error
	select {
	case werr = <-waited:
	case <-ctx.Done():
		proc.kill()
		<-waited
		buf.mu.Lock()
		wipe(buf.b)
		buf.mu.Unlock()
		return 0, nil, protocol.SecretFailedTimeout, nil
	}
	proc.kill() // anything it left running in its group
	buf.mu.Lock()
	out = buf.b
	buf.mu.Unlock()
	if werr != nil {
		var ee *exec.ExitError
		if errors.As(werr, &ee) {
			return ee.ExitCode(), out, "", nil
		}
		return -1, out, "", nil
	}
	return 0, out, "", nil
}

// secretAudit appends one metadata line per ask to ~/.reminal/secrets.log:
// never the value, never its length.
func (a *Agent) secretAudit(s *secretAsk, outcome, device string) {
	dir, err := reminalDir()
	if err != nil {
		return
	}
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	dest := s.ask.Dest.Resolved
	if s.ask.Dest.Kind == "command" {
		dest = strings.Join(s.ask.Dest.Argv, " ")
	}
	line, err := json.Marshal(map[string]string{
		"time": time.Now().UTC().Format(time.RFC3339), "session": a.sessionID, "ask": s.ask.ID,
		"name": s.ask.Name, "kind": s.ask.Dest.Kind, "dest": dest, "outcome": outcome, "device": device,
	})
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "secrets.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
}
