// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"reminal/internal/helper"
)

// Full control (the Windows helper, internal/helper) is set up and run from
// reminal itself, with one administrator prompt that names reminal:
//
//  1. as the person: this build's own release's helper is downloaded the way
//     an upgrade downloads a build (updater.HelperBuild, updater.FetchHelper:
//     the channel's place, its digest when it publishes one), and its
//     Authenticode signer checked against this reminal.exe's own;
//  2. reminal.exe itself is started elevated (ShellExecute "runas") for an
//     internal step, `reminal helper elevated`, which holds the downloaded
//     file so it cannot change, checks its signature again, and runs the
//     helper's own install from it (every check of that install stands:
//     admin-only folders, --sas, the pairing code). The helper's other
//     administrator verbs run the installed helper the same way;
//  3. the install writes its pairing code to a file only this person can
//     read and delete (its DACL names their SID, passed in), in a fresh
//     folder the elevated step makes and an administrator owns
//     (helper.SetupDir, named by a random nonce this side passes, never a
//     path: a folder of the person's could be swapped for a link by any
//     program of theirs); it is read here once and removed. The elevated
//     step leaves its output and any error the same way, so they are told
//     here too.

var (
	// ErrHelperSetupDeclined: the administrator prompt was declined (or
	// closed); nothing was changed.
	ErrHelperSetupDeclined = errors.New("the administrator prompt was declined, so nothing was changed")
	// ErrHelperSetupBusy: a setup is already running on this computer.
	ErrHelperSetupBusy = errors.New("full control is already being set up on this computer")
	// ErrHelperSetupNoCode: installed, but no pairing code came back (the
	// helper shows one only at the computer itself, not over a remote
	// session).
	ErrHelperSetupNoCode = errors.New("full control is set up, but its pairing code could not be shown here: at the computer, run reminal helper pair for one")
	// ErrHelperWindowsOnly is every setup's answer off Windows.
	ErrHelperWindowsOnly = errors.New("Full control is for Windows computers") //nolint:staticcheck // a sentence a person reads
)

// errElevationDeclined is what an elevate says when the person said no.
var errElevationDeclined = errors.New("elevation declined")

// errSetupWindowClosed: the elevated window was closed (or Ctrl+C) before
// Enter: the person at the computer said no there.
var errSetupWindowClosed = errors.New("the setup window was closed")

// statusControlCExit is the exit code of a console program its window's
// closing (or Ctrl+C) ended: STATUS_CONTROL_C_EXIT.
const statusControlCExit = 0xC000013A

// notConfirmedWords is what the helper's install ends with when the person
// did not press Enter (or did not type yes): nothing was changed.
const notConfirmedWords = "not installed: nothing was changed"

// helperSetupCap bounds a whole setup: the download, the prompt left
// unanswered, the install.
const helperSetupCap = 10 * time.Minute

// HelperSetupOptions are a setup's choices.
type HelperSetupOptions struct {
	SAS bool // let full control press Ctrl+Alt+Del
	// Owners to pin ("<id>[=<label>]"); none = this machine's owners.
	Owners        []string
	Relay, Origin string // the helper install's --relay and --origin, when given
	Pair          string // the owner device the pairing code is for (--pair)
	// PairCred is the one passkey of Pair the code may register (--pair-cred,
	// its credential id, base64url): the page made it before it asked.
	PairCred string
	// From is a reminal-helper.exe, or a release archive holding one, on
	// this computer, used instead of this release's download: a test build.
	// Its signature is checked as a download's is.
	From string
	// AllowUnsigned lets an unsigned reminal (a dev build) install an
	// unsigned helper. A signed reminal never installs one.
	AllowUnsigned bool
}

// HelperSetupResult is what a setup ends with.
type HelperSetupResult struct {
	Code   string // the pairing code for the first passkey
	Output string // what the install said, in its window
}

// HelperSetup installs the helper on this Windows machine with one UAC
// prompt and returns the pairing code the install made (read once from a
// file ACL'd to this user, then deleted). onPrompt is called when the UAC
// prompt is up. pair is the owner id (rmnl_...) of the device the code is
// for: the one that asked; cred, the one passkey of it the code may
// register (the page made it first). Non-Windows: an error saying full
// control is for Windows.
func HelperSetup(ctx context.Context, sas bool, pair, cred string, onPrompt func()) (code string, err error) {
	r, err := HelperSetupWith(ctx, HelperSetupOptions{SAS: sas, Pair: pair, PairCred: cred}, onPrompt)
	return r.Code, err
}

// HelperSetupWith is HelperSetup with every choice.
func HelperSetupWith(ctx context.Context, o HelperSetupOptions, onPrompt func()) (HelperSetupResult, error) {
	d, err := helperSystem()
	if err != nil {
		return HelperSetupResult{}, err
	}
	return runHelperSetup(ctx, d, o, onPrompt)
}

// HelperAdmin runs one of the installed helper's administrator verbs
// (uninstall, pair, passkeys) with one UAC prompt, and returns what it said.
func HelperAdmin(ctx context.Context, args []string, onPrompt func()) (string, error) {
	d, err := helperSystem()
	if err != nil {
		return "", err
	}
	return runHelperAdmin(ctx, d, args, onPrompt)
}

// signerInfo is what a program's Authenticode signature says: whether it
// verifies (WinVerifyTrust), and its signer's subject.
type signerInfo struct {
	Signed  bool
	Subject string
}

// helperDeps is what a setup does to the machine, as functions, so its order
// and its refusals are tested on any system.
type helperDeps struct {
	lock    func() (unlock func(), ok bool)                                             // one setup at a time, machine-wide
	owners  func() ([]string, error)                                                    // this machine's owner devices, "<id>[=<label>]"
	fetch   func(ctx context.Context, o HelperSetupOptions, dir string) (string, error) // the helper's program, into dir
	signer  func(path string) (signerInfo, error)
	self    func() (string, error)                         // this reminal's program
	userSID func() (string, error)                         // the person running this, for the result files' DACL
	elevate func(ctx context.Context, args []string) error // this reminal, elevated, with args; errElevationDeclined
	inPlace func(args []string) error                      // the elevated step, run in this (already elevated) process
	// writeUser writes a new file only the user sid may read.
	writeUser func(path, sid string, data []byte) error
	// findSetup is an elevated step's setup folder, by its nonce
	// (helper.FindSetupDir), to take what it left.
	findSetup func(nonce string) (string, error)
}

// helperBusy is the in-process half of helperDeps.lock.
var helperBusy atomic.Bool

func lockInProcess() (func(), bool) {
	if !helperBusy.CompareAndSwap(false, true) {
		return nil, false
	}
	return func() { helperBusy.Store(false) }, true
}

// checkHelperSigner: a signed reminal installs only a helper signed by the
// same signer; an unsigned one (a dev build) a signed helper, or an unsigned
// one when asked to (allowUnsigned).
func checkHelperSigner(self, h signerInfo, allowUnsigned bool) error {
	switch {
	case self.Signed && !h.Signed:
		return errors.New("the full-control helper is not signed, and this reminal is: nothing was installed")
	case self.Signed && h.Subject != self.Subject:
		return fmt.Errorf("the full-control helper is signed by %q, not by %q as this reminal is: nothing was installed", h.Subject, self.Subject)
	case !self.Signed && !h.Signed && !allowUnsigned:
		return errors.New("the full-control helper is not signed: nothing was installed (an unsigned test build takes one only with --allow-unsigned)")
	}
	return nil
}

func verifyHelper(signer func(string) (signerInfo, error), self, exe string, allowUnsigned bool) error {
	s, err := signer(self)
	if err != nil {
		return err
	}
	h, err := signer(exe)
	if err != nil {
		return err
	}
	return checkHelperSigner(s, h, allowUnsigned)
}

// helperResult is what the elevated step leaves in its result file.
type helperResult struct {
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

// takeFile reads a file the elevated step left, once, and removes it; nil
// when there is none.
func takeFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	_ = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// setupCodeName and setupResultName are the files an elevated step leaves in
// its setup folder (helper.SetupDir): the helper install's pairing code, and
// what happened.
const (
	setupCodeName   = "code"
	setupResultName = "result.json"
)

// newSetupNonce names one elevated step's setup folder: 16 random bytes, in
// hex (validSetupNonce).
func newSetupNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// validSetupNonce: exactly 32 lowercase hex digits, so it is a folder's
// name and never a path.
func validSetupNonce(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// takeSetupFiles takes what the elevated step left in its setup folder: the
// result and the code, each read once and removed, and the folder too when
// this process may (the person may delete the files, not the
// administrator's folder; the next elevated step removes it once stale).
func takeSetupFiles(d helperDeps, nonce string) (raw, code []byte, err error) {
	dir, err := d.findSetup(nonce)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	raw, err = takeFile(filepath.Join(dir, setupResultName))
	code, _ = takeFile(filepath.Join(dir, setupCodeName))
	_ = os.Remove(dir)
	return raw, code, err
}

// runElevated runs one elevated step, `reminal helper elevated --sid <sid>
// --result <nonce> <pre...> -- <helper args...>`, and takes what it left in
// its setup folder (named by the nonce, made and owned by the elevated
// step): its output and the pairing code, if any. prepare, when set, puts
// what the step needs in a fresh folder of this person's, gone afterwards,
// and gives the arguments before "--".
func runElevated(ctx context.Context, d helperDeps, helperArgs []string, onPrompt func(), prepare func(dir string) ([]string, error)) (helperResult, string, error) {
	sid, err := d.userSID()
	if err != nil {
		return helperResult{}, "", err
	}
	nonce, err := newSetupNonce()
	if err != nil {
		return helperResult{}, "", err
	}
	dir, err := os.MkdirTemp("", "reminal-helper-")
	if err != nil {
		return helperResult{}, "", err
	}
	defer os.RemoveAll(dir)
	args := []string{"helper", "elevated", "--sid", sid, "--result", nonce}
	if prepare != nil {
		pre, err := prepare(dir)
		if err != nil {
			return helperResult{}, "", err
		}
		args = append(args, pre...)
	}
	args = append(append(args, "--"), helperArgs...)
	if onPrompt != nil {
		onPrompt()
	}
	err = d.elevate(ctx, args)
	raw, code, rerr := takeSetupFiles(d, nonce)
	// No at the prompt, the window closed before Enter, or no Enter: each
	// is the person at the computer saying no.
	if errors.Is(err, errElevationDeclined) || errors.Is(err, errSetupWindowClosed) {
		return helperResult{}, "", ErrHelperSetupDeclined
	}
	var r helperResult
	if raw != nil {
		if jerr := json.Unmarshal(raw, &r); jerr != nil && rerr == nil {
			rerr = fmt.Errorf("the elevated step's result could not be read: %v", jerr)
		}
	}
	if strings.Contains(r.Error, notConfirmedWords) {
		return r, "", ErrHelperSetupDeclined
	}
	if r.Error != "" {
		return r, "", errors.New(r.Error)
	}
	if err != nil {
		return r, "", err
	}
	return r, strings.TrimSpace(string(code)), rerr
}

// installArgs are the helper's install arguments for a setup: the owners
// and the choices given. Never --yes: the owners come from this unelevated
// process, so the elevated window lists the devices and the person at the
// computer gives them full control with Enter (--enter), or closes it.
func installArgs(o HelperSetupOptions, owners []string) []string {
	a := []string{"install"}
	for _, ow := range owners {
		a = append(a, "--owner", ow)
	}
	if o.Relay != "" {
		a = append(a, "--relay", o.Relay)
	}
	if o.Origin != "" {
		a = append(a, "--origin", o.Origin)
	}
	if o.Pair != "" {
		a = append(a, "--pair", o.Pair)
	}
	if o.PairCred != "" {
		a = append(a, "--pair-cred", o.PairCred)
	}
	if o.SAS {
		a = append(a, "--sas")
	}
	return append(a, "--enter")
}

// rigHelperArchive is the helper archive's URL a test rig names
// (REMINAL_HELPER_ARCHIVE_URL, its .sha256 beside it) in a helperrig build
// only: there, the click-through runs in the daemon, where no --from can be
// passed. Every other build ignores the variable.
func rigHelperArchive() string {
	if !helperRig {
		return ""
	}
	return strings.TrimSpace(os.Getenv("REMINAL_HELPER_ARCHIVE_URL"))
}

func runHelperSetup(ctx context.Context, d helperDeps, o HelperSetupOptions, onPrompt func()) (HelperSetupResult, error) {
	if o.From == "" && rigHelperArchive() != "" {
		o.AllowUnsigned = true // a rig's own build of the helper
	}
	ctx, cancel := context.WithTimeout(ctx, helperSetupCap)
	defer cancel()
	unlock, ok := d.lock()
	if !ok {
		return HelperSetupResult{}, ErrHelperSetupBusy
	}
	defer unlock()
	owners := o.Owners
	if len(owners) == 0 {
		var err error
		if owners, err = d.owners(); err != nil {
			return HelperSetupResult{}, err
		}
	}
	if len(owners) == 0 {
		return HelperSetupResult{}, errors.New("this computer has no owner devices yet, so full control would answer to no one: add one with reminal add owner, then set it up")
	}
	r, code, err := runElevated(ctx, d, installArgs(o, owners), onPrompt, func(dir string) ([]string, error) {
		exe, err := d.fetch(ctx, o, dir)
		if err != nil {
			return nil, err
		}
		self, err := d.self()
		if err != nil {
			return nil, err
		}
		if err := verifyHelper(d.signer, self, exe, o.AllowUnsigned); err != nil {
			return nil, err
		}
		pre := []string{"--exe", exe}
		if o.AllowUnsigned {
			pre = append(pre, "--allow-unsigned")
		}
		return pre, nil
	})
	out := HelperSetupResult{Code: code, Output: r.Output}
	if err != nil {
		return out, err
	}
	if code == "" {
		return out, ErrHelperSetupNoCode
	}
	return out, nil
}

// adminVerbs are the installed helper's verbs that need an administrator,
// which reminal runs elevated.
var adminVerbs = map[string]bool{"uninstall": true, "pair": true, "passkeys": true}

func runHelperAdmin(ctx context.Context, d helperDeps, args []string, onPrompt func()) (string, error) {
	if len(args) == 0 || !adminVerbs[args[0]] {
		return "", fmt.Errorf("not one of full control's administrator steps: %q", strings.Join(args, " "))
	}
	ctx, cancel := context.WithTimeout(ctx, helperSetupCap)
	defer cancel()
	unlock, ok := d.lock()
	if !ok {
		return "", ErrHelperSetupBusy
	}
	defer unlock()
	r, _, err := runElevated(ctx, d, args, onPrompt, nil)
	return r.Output, err
}

// machineOwnerArgs are this machine's owner devices as the helper's install
// pins them: "<owner id>=<label>". The helper never reads owners.json itself
// (its folder is not an administrator's word); the person who says yes to
// the administrator prompt vouches for this list, which the elevated window
// shows device by device.
func machineOwnerArgs() ([]string, error) {
	list, err := ListOwners()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, o := range list {
		if o.Pubkey == "" {
			continue
		}
		l := strings.TrimSpace(strings.NewReplacer("=", " ", "\n", " ", "\r", " ").Replace(o.Label))
		if l != "" {
			out = append(out, o.Pubkey+"="+l)
		} else {
			out = append(out, o.Pubkey)
		}
	}
	return out, nil
}

// elevatedStep is what `reminal helper elevated` was given.
type elevatedStep struct {
	SID      string
	Result   string // the setup folder's nonce (validSetupNonce): helper.SetupDir(Result)
	Exe      string // a downloaded helper to install from; "" = the installed one
	Unsigned bool
	Helper   []string // the helper's own arguments
}

var errNotElevatedStep = errors.New("this step is reminal's own, started by reminal helper")

func parseElevatedStep(args []string) (elevatedStep, error) {
	var e elevatedStep
	i := 0
	for ; i < len(args) && args[i] != "--"; i++ {
		has := i+1 < len(args) && args[i+1] != "--"
		switch {
		case args[i] == "--sid" && has:
			i++
			e.SID = args[i]
		case args[i] == "--result" && has:
			i++
			e.Result = args[i]
		case args[i] == "--exe" && has:
			i++
			e.Exe = args[i]
		case args[i] == "--allow-unsigned":
			e.Unsigned = true
		default:
			return elevatedStep{}, errNotElevatedStep
		}
	}
	if i < len(args) {
		e.Helper = args[i+1:]
	}
	// The result is a nonce naming a folder the elevated step makes, never a
	// path of the caller's choosing.
	if e.SID == "" || !validSetupNonce(e.Result) || len(e.Helper) == 0 {
		return elevatedStep{}, errNotElevatedStep
	}
	// install only from a download checked here; the rest only of the
	// installed helper, and only its administrator verbs.
	if (e.Exe != "") != (e.Helper[0] == "install") || (e.Exe == "" && !adminVerbs[e.Helper[0]]) {
		return elevatedStep{}, errNotElevatedStep
	}
	// The yes is the person's at the computer, in this window: an install
	// asks for Enter (--enter) and a step that says yes for them, or a code
	// file of the caller's choosing, is refused.
	for _, a := range e.Helper[1:] {
		if a == "--yes" || a == "--code-file" || a == "--code-sid" {
			return elevatedStep{}, errNotElevatedStep
		}
	}
	if e.Helper[0] == "install" && !slices.Contains(e.Helper[1:], "--enter") {
		return elevatedStep{}, errNotElevatedStep
	}
	return e, nil
}

// childArgs are the helper's arguments as the elevated step runs it: an
// install also writes its pairing code for the person, in dir, the step's
// setup folder.
func (e elevatedStep) childArgs(dir string) []string {
	a := append([]string(nil), e.Helper...)
	if a[0] == "install" {
		a = append(a, "--code-file", filepath.Join(dir, setupCodeName), "--code-sid", e.SID)
	}
	return a
}

// uninstallHere says whether the step is an uninstall, which this reminal
// runs itself (helper.Uninstall) rather than the installed helper: run
// from its own program folder, the helper cannot remove that folder and
// leaves its program behind until the next restart. keepLog is its
// --keep-log.
func (e elevatedStep) uninstallHere() (keepLog, ok bool) {
	if e.Exe != "" || len(e.Helper) == 0 || e.Helper[0] != "uninstall" {
		return false, false
	}
	for _, a := range e.Helper[1:] {
		if a == "--keep-log" {
			keepLog = true
		}
	}
	return keepLog, true
}

// resultBytes is the elevated step's result file.
func resultBytes(output string, err error) []byte {
	r := helperResult{Output: output}
	if err != nil {
		r.Error = err.Error()
	}
	b, _ := json.Marshal(r)
	return b
}

// HelperSetupInPlace sets the helper up from a process that is already
// elevated (`reminal add owner` in an administrator terminal): the same
// download, signature check and helper install as HelperSetup, run here with
// no second prompt. The pairing code is for pair, the owner just added, and
// is left for that owner's page (TakePendingHelperCode), and returned.
func HelperSetupInPlace(ctx context.Context, sas bool, pair string) (string, error) {
	d, err := helperSystem()
	if err != nil {
		return "", err
	}
	return runHelperSetupInPlace(ctx, d, sas, pair)
}

func runHelperSetupInPlace(ctx context.Context, d helperDeps, sas bool, pair string) (string, error) {
	d.elevate = func(_ context.Context, args []string) error { return d.inPlace(args[2:]) }
	r, err := runHelperSetup(ctx, d, HelperSetupOptions{SAS: sas, Pair: pair}, nil)
	if err != nil {
		return "", err
	}
	if err := savePendingHelperCode(d, pair, r.Code); err != nil {
		return r.Code, fmt.Errorf("the pairing code could not be left for your browser: %v", err)
	}
	return r.Code, nil
}

// pendingHelperCodeLife is how long a left code is good for: the helper's
// pairing window (helper.PairWindow).
const pendingHelperCodeLife = 10 * time.Minute

// pendingHelperCodePath is where a setup leaves the pairing code for this
// person's session agent: the code file in their pending setup folder,
// %ProgramData%\reminal-helper-setup\pending-<SID>, which an administrator
// makes and owns (helper.PendingCodeDir): the setup that leaves it runs
// elevated, and never writes in a folder of the person's. create makes the
// folder (elevated); else it is only found. A variable so tests can move
// it.
var pendingHelperCodePath = func(create bool) (string, error) {
	dir, err := helper.PendingCodeDir(create)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, setupCodeName), nil
}

// savePendingHelperCode leaves code, with the owner it is for on the line
// before it, where TakePendingHelperCode finds it, in a file only this
// person may read (d.writeUser), never over another.
func savePendingHelperCode(d helperDeps, owner, code string) error {
	p, err := pendingHelperCodePath(true)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	sid, err := d.userSID()
	if err != nil {
		return err
	}
	return d.writeUser(p, sid, []byte(owner+"\n"+code))
}

// TakePendingHelperCode is the pairing code a setup in an administrator
// terminal left for owner's page (owner: the asking device's owner id),
// read once and removed. The code works only for the owner it was made
// for, so another owner's page is not given it and it stays for its own.
// A code older than its life is removed and not given.
func TakePendingHelperCode(owner string) (code string, ok bool) {
	p, err := pendingHelperCodePath(false)
	if err != nil {
		return "", false
	}
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	if time.Since(fi.ModTime()) > pendingHelperCodeLife {
		_ = os.Remove(p)
		return "", false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	for_, code, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	if owner == "" || strings.TrimSpace(for_) != owner {
		return "", false
	}
	if _, err := takeFile(p); err != nil {
		return "", false // taken by another ask meanwhile
	}
	code = strings.TrimSpace(code)
	return code, code != ""
}

// HelperStatusLine is what `reminal helper status` says for the helper id
// this computer records ("" for none).
func HelperStatusLine(id string) string {
	if id == "" {
		return "Full control isn't set up on this computer. Set it up with: reminal helper install --sas"
	}
	return "Full control is set up on this computer (" + id + ")"
}
