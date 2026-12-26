// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeHelperMachine is a Windows machine as a setup sees it: what it was
// asked to elevate, and what the elevated step leaves behind.
type fakeHelperMachine struct {
	mu        sync.Mutex
	selfSign  signerInfo
	helpSign  signerInfo
	declined  bool
	installed bool
	code      string // what the helper's install leaves; "" = none
	stepError string // what the elevated step reports
	elevated  [][]string
	codePath  string
	wait      chan struct{} // when set, elevate waits on it
	inElevate chan struct{}
}

func (m *fakeHelperMachine) deps() helperDeps {
	return helperDeps{
		lock:   lockInProcess,
		owners: func() ([]string, error) { return []string{"rmnl_owner=Laptop"}, nil },
		fetch: func(_ context.Context, _ HelperSetupOptions, dir string) (string, error) {
			p := filepath.Join(dir, "reminal-helper.exe")
			return p, os.WriteFile(p, []byte("MZ"), 0o600)
		},
		signer: func(p string) (signerInfo, error) {
			if strings.HasSuffix(p, "reminal-helper.exe") {
				return m.helpSign, nil
			}
			return m.selfSign, nil
		},
		self:    func() (string, error) { return `C:\reminal\reminal.exe`, nil },
		userSID: func() (string, error) { return "S-1-5-21-1-2-3-1001", nil },
		elevate: func(_ context.Context, args []string) error {
			m.mu.Lock()
			m.elevated = append(m.elevated, args)
			m.mu.Unlock()
			if m.inElevate != nil {
				close(m.inElevate)
			}
			if m.wait != nil {
				<-m.wait
			}
			if m.declined {
				return errElevationDeclined
			}
			e, err := parseElevatedStep(args[2:])
			if err != nil {
				return err
			}
			dir := fakeSetupDir(e.Result)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			result := filepath.Join(dir, setupResultName)
			if m.stepError != "" {
				return os.WriteFile(result, resultBytes("", errors.New(m.stepError)), 0o600)
			}
			m.installed = true
			if m.code != "" {
				m.codePath = filepath.Join(dir, setupCodeName)
				if err := os.WriteFile(m.codePath, []byte(m.code), 0o600); err != nil {
					return err
				}
			}
			return os.WriteFile(result, resultBytes("installed\n", nil), 0o600)
		},
		findSetup: func(nonce string) (string, error) { return fakeSetupDir(nonce), nil },
	}
}

// fakeSetupDir stands for helper.SetupDir(nonce): the elevated step's own
// folder, which the fake elevated step makes.
func fakeSetupDir(nonce string) string {
	return filepath.Join(os.TempDir(), "reminal-setup-test-"+nonce)
}

var signed = signerInfo{Signed: true, Subject: "CN=Harshal Gajjar, O=Harshal Gajjar, C=US"}

// The whole setup: one elevated step of reminal itself, the code read once
// and the file it came in removed.
func TestHelperSetupReturnsThePairingCodeOnceAndRemovesIt(t *testing.T) {
	m := &fakeHelperMachine{selfSign: signed, helpSign: signed, code: "ABCD-EFGH"}
	prompted := false
	r, err := runHelperSetup(context.Background(), m.deps(), HelperSetupOptions{SAS: true}, func() { prompted = true })
	if err != nil {
		t.Fatal(err)
	}
	if r.Code != "ABCD-EFGH" || r.Output != "installed\n" || !prompted {
		t.Fatalf("got %+v, prompted %v", r, prompted)
	}
	if len(m.elevated) != 1 {
		t.Fatalf("%d elevations, want one", len(m.elevated))
	}
	a := m.elevated[0]
	if a[0] != "helper" || a[1] != "elevated" {
		t.Fatalf("elevated %v: not reminal's own step", a)
	}
	e, _ := parseElevatedStep(a[2:])
	if want := []string{"install", "--owner", "rmnl_owner=Laptop", "--sas", "--enter"}; !slices.Equal(e.Helper, want) || e.SID != "S-1-5-21-1-2-3-1001" {
		t.Fatalf("step %+v, want helper args %v", e, want)
	}
	if _, err := os.Stat(m.codePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the code file is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(m.codePath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the setup's folder is still there: %v", err)
	}
}

// A declined administrator prompt changes nothing, and says so.
func TestHelperSetupDeclinedChangesNothing(t *testing.T) {
	m := &fakeHelperMachine{selfSign: signed, helpSign: signed, code: "ABCD-EFGH", declined: true}
	_, err := runHelperSetup(context.Background(), m.deps(), HelperSetupOptions{}, nil)
	if !errors.Is(err, ErrHelperSetupDeclined) || m.installed {
		t.Fatalf("declined: err %v, installed %v", err, m.installed)
	}
	if !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("declined says %q", err)
	}
}

// The setup window lists the devices and waits for Enter: no Enter (the
// helper's install then says nothing was changed) or the window closed is
// the person at the computer saying no, as a No at the prompt is.
func TestHelperSetupNoEnterIsDeclined(t *testing.T) {
	m := &fakeHelperMachine{selfSign: signed, helpSign: signed, stepError: "not installed: nothing was changed"}
	if _, err := runHelperSetup(context.Background(), m.deps(), HelperSetupOptions{}, nil); !errors.Is(err, ErrHelperSetupDeclined) {
		t.Fatalf("no Enter: %v, want declined", err)
	}
	m2 := &fakeHelperMachine{selfSign: signed, helpSign: signed, code: "x"}
	d := m2.deps()
	d.elevate = func(context.Context, []string) error { return errSetupWindowClosed }
	if _, err := runHelperSetup(context.Background(), d, HelperSetupOptions{}, nil); !errors.Is(err, ErrHelperSetupDeclined) {
		t.Fatalf("window closed: %v, want declined", err)
	}
}

// A helper not signed as this reminal is, is never run elevated.
func TestHelperSetupRefusesAHelperNotSignedAsReminalIs(t *testing.T) {
	other := signerInfo{Signed: true, Subject: "CN=Someone Else"}
	for name, c := range map[string]struct {
		self, help signerInfo
		allow      bool
		ok         bool
	}{
		"unsigned helper, signed reminal":           {signed, signerInfo{}, false, false},
		"unsigned helper, signed reminal, flag":     {signed, signerInfo{}, true, false},
		"another signer":                            {signed, other, false, false},
		"same signer":                               {signed, signed, false, true},
		"unsigned dev build, unsigned helper":       {signerInfo{}, signerInfo{}, false, false},
		"unsigned dev build, unsigned helper, flag": {signerInfo{}, signerInfo{}, true, true},
		"unsigned dev build, signed helper":         {signerInfo{}, signed, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			m := &fakeHelperMachine{selfSign: c.self, helpSign: c.help, code: "ABCD-EFGH"}
			_, err := runHelperSetup(context.Background(), m.deps(), HelperSetupOptions{AllowUnsigned: c.allow}, nil)
			if (err == nil) != c.ok {
				t.Fatalf("err %v, want ok=%v", err, c.ok)
			}
			if !c.ok && len(m.elevated) != 0 {
				t.Fatalf("a refused helper was run elevated: %v", m.elevated)
			}
		})
	}
}

// One setup at a time: a second, while the first waits on its prompt, is
// refused at once.
func TestHelperSetupOneAtATime(t *testing.T) {
	m := &fakeHelperMachine{selfSign: signed, helpSign: signed, code: "ABCD-EFGH", wait: make(chan struct{}), inElevate: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		_, err := runHelperSetup(context.Background(), m.deps(), HelperSetupOptions{}, nil)
		done <- err
	}()
	<-m.inElevate
	m2 := &fakeHelperMachine{selfSign: signed, helpSign: signed, code: "ABCD-EFGH"}
	if _, err := runHelperSetup(context.Background(), m2.deps(), HelperSetupOptions{}, nil); !errors.Is(err, ErrHelperSetupBusy) {
		t.Fatalf("a second setup: %v", err)
	}
	if _, err := runHelperAdmin(context.Background(), m2.deps(), []string{"uninstall"}, nil); !errors.Is(err, ErrHelperSetupBusy) {
		t.Fatalf("an uninstall during a setup: %v", err)
	}
	close(m.wait)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := runHelperSetup(context.Background(), m2.deps(), HelperSetupOptions{}, nil); err != nil {
		t.Fatalf("after the first ended: %v", err)
	}
}

// What the elevated step reports is what the setup says; no code is not
// a pairing.
func TestHelperSetupTellsTheElevatedStepsError(t *testing.T) {
	m := &fakeHelperMachine{selfSign: signed, helpSign: signed, stepError: "the service did not stop"}
	if _, err := runHelperSetup(context.Background(), m.deps(), HelperSetupOptions{}, nil); err == nil || err.Error() != "the service did not stop" {
		t.Fatalf("got %v", err)
	}
	m = &fakeHelperMachine{selfSign: signed, helpSign: signed}
	if _, err := runHelperSetup(context.Background(), m.deps(), HelperSetupOptions{}, nil); err == nil || !strings.Contains(err.Error(), "pairing code") {
		t.Fatalf("no code: %v", err)
	}
}

// Full control answers to owner devices: none, no setup.
func TestHelperSetupNeedsOwners(t *testing.T) {
	m := &fakeHelperMachine{selfSign: signed, helpSign: signed, code: "x"}
	d := m.deps()
	d.owners = func() ([]string, error) { return nil, nil }
	if _, err := runHelperSetup(context.Background(), d, HelperSetupOptions{}, nil); err == nil || len(m.elevated) != 0 {
		t.Fatalf("no owners: %v, elevated %v", err, m.elevated)
	}
	r, err := runHelperSetup(context.Background(), d, HelperSetupOptions{Owners: []string{"rmnl_given"}}, nil)
	if err != nil || r.Code != "x" {
		t.Fatalf("--owner given: %v", err)
	}
	if e, _ := parseElevatedStep(m.elevated[0][2:]); !slices.Contains(e.Helper, "rmnl_given") {
		t.Fatalf("--owner not passed: %v", e.Helper)
	}
}

// The elevated step installs only from a checked download, and runs the
// installed helper only for its administrator verbs.
func TestElevatedStepTakesOnlyWhatASetupGives(t *testing.T) {
	base := []string{"--sid", "S-1-5-21-1", "--result", testNonce}
	for _, c := range []struct {
		args []string
		ok   bool
	}{
		{append(append([]string{}, base...), "--exe", `C:\u\reminal-helper.exe`, "--", "install", "--owner", "rmnl_x", "--enter"), true},
		{append(append([]string{}, base...), "--", "install", "--owner", "rmnl_x"), false}, // install, no download
		// The yes is the person's, at the computer: never given by the caller.
		{append(append([]string{}, base...), "--exe", `C:\u\reminal-helper.exe`, "--", "install", "--owner", "rmnl_x", "--yes"), false},
		{append(append([]string{}, base...), "--exe", `C:\u\reminal-helper.exe`, "--", "install", "--owner", "rmnl_x", "--enter", "--yes"), false},
		{append(append([]string{}, base...), "--exe", `C:\u\reminal-helper.exe`, "--", "install", "--owner", "rmnl_x", "--enter", "--code-file", `C:\x`), false},
		{append(append([]string{}, base...), "--", "pair", "--yes"), false},
		{append(append([]string{}, base...), "--exe", `C:\x.exe`, "--", "uninstall"), false},
		{append(append([]string{}, base...), "--", "uninstall", "--keep-log"), true},
		{append(append([]string{}, base...), "--", "pair"), true},
		{append(append([]string{}, base...), "--", "passkeys", "--remove", "pk_1"), true},
		{append(append([]string{}, base...), "--", "service"), false},
		{append(append([]string{}, base...), "--", "worker"), false},
		{[]string{"--result", "r", "--", "pair"}, false}, // no sid
		{append(append([]string{}, base...), "--bogus", "--", "pair"), false},
	} {
		if _, err := parseElevatedStep(c.args); (err == nil) != c.ok {
			t.Errorf("%v: err %v, want ok=%v", c.args, err, c.ok)
		}
	}
	e, _ := parseElevatedStep(append(append([]string{}, base...), "--exe", "h.exe", "--", "install", "--owner", "rmnl_x", "--enter"))
	dir := filepath.Join(`C:\ProgramData\reminal-helper-setup`, testNonce)
	if want := []string{"install", "--owner", "rmnl_x", "--enter", "--code-file", filepath.Join(dir, setupCodeName), "--code-sid", "S-1-5-21-1"}; !slices.Equal(e.childArgs(dir), want) {
		t.Fatalf("child args %v, want %v", e.childArgs(dir), want)
	}
}

// testNonce is a setup folder's nonce as runElevated makes one.
const testNonce = "0123456789abcdef0123456789abcdef"

// The elevated step is given a nonce, never a path: it makes the folder its
// files go in, so a caller cannot point an administrator at a place of its
// choosing (a folder of its own, which it could swap for a link).
func TestElevatedStepResultIsANonceNotAPath(t *testing.T) {
	n, err := newSetupNonce()
	if err != nil || !validSetupNonce(n) {
		t.Fatalf("a made nonce %q (%v) is not valid", n, err)
	}
	if m, _ := newSetupNonce(); m == n {
		t.Fatal("two nonces alike")
	}
	for _, c := range []struct {
		result string
		ok     bool
	}{
		{testNonce, true},
		{n, true},
		{`C:\Users\u\AppData\Local\Temp\reminal-helper-1\result.json`, false},
		{`..\..\Windows\System32`, false},
		{`C:\ProgramData\reminal-helper-setup\` + testNonce, false},
		{testNonce + `\..\x`, false},
		{strings.ToUpper(testNonce), false},
		{testNonce[:31], false},
		{testNonce + "0", false},
		{"0123456789abcdef0123456789abcdeg", false},
		{"", false},
	} {
		args := []string{"--sid", "S-1-5-21-1", "--result", c.result, "--", "pair"}
		if _, err := parseElevatedStep(args); (err == nil) != c.ok {
			t.Errorf("--result %q: err %v, want ok=%v", c.result, err, c.ok)
		}
	}
}

// What a setup leaves is taken from the elevated step's folder, found by the
// nonce it passed: none there (declined, or never made) is no result, not an
// error.
func TestTakeSetupFiles(t *testing.T) {
	d := (&fakeHelperMachine{}).deps()
	n, _ := newSetupNonce()
	if raw, code, err := takeSetupFiles(d, n); raw != nil || code != nil || err != nil {
		t.Fatalf("no folder: %q %q %v", raw, code, err)
	}
	d.findSetup = func(string) (string, error) { return "", os.ErrNotExist }
	if raw, code, err := takeSetupFiles(d, n); raw != nil || code != nil || err != nil {
		t.Fatalf("not found: %q %q %v", raw, code, err)
	}
	d.findSetup = func(string) (string, error) { return "", errors.New("not an administrator's folder") }
	if _, _, err := takeSetupFiles(d, n); err == nil {
		t.Fatal("a folder that failed its checks was read")
	}
}

// An uninstall is this reminal's own work in the elevated step, never the
// installed helper run from its program folder (which cannot remove the
// folder it runs from, and left its program for the next restart).
func TestElevatedUninstallRunsHere(t *testing.T) {
	base := []string{"--sid", "S-1-5-21-1", "--result", testNonce, "--"}
	for _, c := range []struct {
		helper   []string
		here     bool
		keepLogs bool
	}{
		{[]string{"uninstall"}, true, false},
		{[]string{"uninstall", "--keep-log"}, true, true},
		{[]string{"pair"}, false, false},
		{[]string{"passkeys", "--remove", "pk_1"}, false, false},
	} {
		e, err := parseElevatedStep(append(append([]string{}, base...), c.helper...))
		if err != nil {
			t.Fatalf("%v: %v", c.helper, err)
		}
		if keep, here := e.uninstallHere(); here != c.here || keep != c.keepLogs {
			t.Errorf("%v: here %v keep-log %v, want %v %v", c.helper, here, keep, c.here, c.keepLogs)
		}
	}
}

// The helper's administrator verbs go through one elevated step too, and
// only those.
func TestHelperAdminVerbs(t *testing.T) {
	m := &fakeHelperMachine{selfSign: signed, helpSign: signed}
	out, err := runHelperAdmin(context.Background(), m.deps(), []string{"uninstall", "--keep-log"}, nil)
	if err != nil || out != "installed\n" {
		t.Fatalf("uninstall: %q %v", out, err)
	}
	if _, err := runHelperAdmin(context.Background(), m.deps(), []string{"service"}, nil); err == nil {
		t.Fatal("a non-administrator verb was run elevated")
	}
}

func usePendingCodeDir(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "reminal-helper-setup", "pending-S-1-5-21-1-2-3-1001", setupCodeName)
	was := pendingHelperCodePath
	pendingHelperCodePath = func(create bool) (string, error) {
		if create { // as helper.SetupDir makes the folder
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return "", err
			}
		}
		return p, nil
	}
	t.Cleanup(func() { pendingHelperCodePath = was })
	return p
}

// In an administrator terminal: the same setup, the elevated step run in
// this process (no second prompt), and the code left for the session
// agent, in a file written for this person only.
func TestHelperSetupInPlaceLeavesTheCodeForThePage(t *testing.T) {
	p := usePendingCodeDir(t)
	m := &fakeHelperMachine{selfSign: signed, helpSign: signed, code: "ABCD-EFGH"}
	d := m.deps()
	var ranHere [][]string
	inner := d.elevate
	d.elevate = func(context.Context, []string) error { t.Fatal("prompted again"); return nil }
	d.inPlace = func(args []string) error {
		ranHere = append(ranHere, args)
		return inner(context.Background(), append([]string{"helper", "elevated"}, args...))
	}
	var wroteFor string
	d.writeUser = func(path, sid string, data []byte) error {
		wroteFor = sid
		return os.WriteFile(path, data, 0o600)
	}
	code, err := runHelperSetupInPlace(context.Background(), d, true, "rmnl_added")
	if err != nil || code != "ABCD-EFGH" || len(ranHere) != 1 {
		t.Fatalf("code %q err %v, ran here %v", code, err, ranHere)
	}
	e, _ := parseElevatedStep(ranHere[0])
	if !slices.Contains(e.Helper, "--sas") {
		t.Fatalf("not --sas: %v", e.Helper)
	}
	// The code is for the owner just added, not the first of the machine's
	// owners (the helper pairs the first pinned owner when not told).
	if i := slices.Index(e.Helper, "--pair"); i < 0 || i+1 >= len(e.Helper) || e.Helper[i+1] != "rmnl_added" {
		t.Fatalf("the code is not for the owner just added: %v", e.Helper)
	}
	if b, _ := os.ReadFile(p); string(b) != "rmnl_added\nABCD-EFGH" || wroteFor != "S-1-5-21-1-2-3-1001" {
		t.Fatalf("left %q for %q", b, wroteFor)
	}
}

// A setup from the page makes the code for the owner device that asked.
func TestHelperSetupPairsTheAskingDevice(t *testing.T) {
	m := &fakeHelperMachine{selfSign: signed, helpSign: signed, code: "x"}
	if _, err := runHelperSetup(context.Background(), m.deps(), HelperSetupOptions{Pair: "rmnl_asker"}, nil); err != nil {
		t.Fatal(err)
	}
	e, _ := parseElevatedStep(m.elevated[0][2:])
	if i := slices.Index(e.Helper, "--pair"); i < 0 || i+1 >= len(e.Helper) || e.Helper[i+1] != "rmnl_asker" {
		t.Fatalf("the code is not for the device that asked: %v", e.Helper)
	}
}

// The left code is given only to the owner it was made for, read once and
// removed; one past its life is removed and not given.
func TestTakePendingHelperCode(t *testing.T) {
	p := usePendingCodeDir(t)
	if _, ok := TakePendingHelperCode("rmnl_a"); ok {
		t.Fatal("a code with none left")
	}
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, []byte("rmnl_a\nABCD-EFGH\n"), 0o600)
	if code, ok := TakePendingHelperCode("rmnl_b"); ok {
		t.Fatalf("another owner was given the code: %q", code)
	}
	if code, ok := TakePendingHelperCode("rmnl_a"); !ok || code != "ABCD-EFGH" {
		t.Fatalf("its owner's take, after another asked: %q %v", code, ok)
	}
	if _, ok := TakePendingHelperCode("rmnl_a"); ok {
		t.Fatal("taken twice")
	}
	os.WriteFile(p, []byte("ABCD-EFGH"), 0o600) // no owner line: given to nobody
	if code, ok := TakePendingHelperCode(""); ok {
		t.Fatalf("a code with no owner was given: %q", code)
	}
	os.WriteFile(p, []byte("rmnl_a\nWXYZ-1234"), 0o600)
	old := time.Now().Add(-pendingHelperCodeLife - time.Minute)
	os.Chtimes(p, old, old)
	if code, ok := TakePendingHelperCode("rmnl_a"); ok {
		t.Fatalf("a stale code was given: %q", code)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a stale code was left: %v", err)
	}
}

func TestTakeFileReadsOnce(t *testing.T) {
	p := filepath.Join(t.TempDir(), "r.json")
	b, _ := json.Marshal(helperResult{Output: "x"})
	os.WriteFile(p, b, 0o600)
	if got, err := takeFile(p); err != nil || string(got) != string(b) {
		t.Fatalf("first read: %q %v", got, err)
	}
	if got, err := takeFile(p); err != nil || got != nil {
		t.Fatalf("second read: %q %v", got, err)
	}
}
