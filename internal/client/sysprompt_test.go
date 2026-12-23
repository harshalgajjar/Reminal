// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"reminal/internal/crypto"
)

// The words for the case that started this, exactly: "Sign in with a passkey"
// on a site in Chrome.
func TestAPasskeyDialogFromChromeIsToldByKindAndApp(t *testing.T) {
	p, ok := classifyPrompt(promptHost{
		PID: 3464, Exe: "CredentialUIBroker.exe", Window: true,
		OwnerExe: `C:\Program Files\Google\Chrome\Application\chrome.exe`, OwnerWebAuthn: true,
	})
	if !ok {
		t.Fatal("a broker showing a passkey dialog was not called a prompt")
	}
	want := "Windows passkey dialog from Chrome: the desktop is blocked until it's answered or cancelled."
	if got := p.upWords(); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := p.goneWords(); got != "Windows passkey dialog from Chrome closed: the desktop can be used again." {
		t.Errorf("closed words: %q", got)
	}
}

func TestClassifyPrompt(t *testing.T) {
	for _, c := range []struct {
		name string
		h    promptHost
		ok   bool
		kind promptKind
		app  string
	}{
		// consent.exe exists only while an administrator prompt is up; on the
		// secure desktop its window cannot be seen, so the process decides.
		{"admin, its window seen", promptHost{Exe: "consent.exe", Window: true}, true, promptAdmin, ""},
		{"admin on the secure desktop", promptHost{Exe: "consent.exe", OtherDesktop: true}, true, promptAdmin, ""},
		{"admin, name in any case", promptHost{Exe: "CONSENT.EXE"}, true, promptAdmin, ""},
		// A sign-in box with no parent window (Get-Credential, a CLI tool).
		{"sign-in, no owner", promptHost{Exe: "CredentialUIBroker.exe", Window: true}, true, promptCredential, ""},
		// A sign-in box an app raised over its own window, without WebAuthn.
		{"sign-in from an app", promptHost{Exe: "credentialuibroker.exe", Window: true, OwnerExe: "outlook.exe"}, true, promptCredential, "Outlook"},
		{"passkey from Edge", promptHost{Exe: "CredentialUIBroker.exe", Window: true, OwnerExe: "msedge.exe", OwnerWebAuthn: true}, true, promptPasskey, "Microsoft Edge"},
		// A sign-in box on the secure desktop ("require trusted path").
		{"sign-in on the secure desktop", promptHost{Exe: "CredentialUIBroker.exe", OtherDesktop: true}, true, promptCredential, ""},
		// The broker can outlive its dialog: no window, input ours, no prompt.
		{"broker with no dialog", promptHost{Exe: "CredentialUIBroker.exe"}, false, 0, ""},
		{"any other process", promptHost{Exe: "notepad.exe", Window: true}, false, 0, ""},
	} {
		p, ok := classifyPrompt(c.h)
		if ok != c.ok || (ok && (p.Kind != c.kind || p.App != c.app)) {
			t.Errorf("%s: got %+v ok=%v, want kind %d app %q ok=%v", c.name, p, ok, c.kind, c.app, c.ok)
		}
	}
}

// Windows' own go-betweens are never named as the app that asked: the broker's
// parent is DCOM's service host, which says nothing about who asked.
func TestRequesterName(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`: "Chrome",
		"Code.EXE":                          "Visual Studio Code",
		"MyTool.exe":                        "MyTool",
		"C:/tools/sync-agent":               "sync-agent",
		`C:\Windows\System32\svchost.exe`:   "",
		"dllhost.exe":                       "",
		"CredentialUIBroker.exe":            "",
		"":                                  "",
		"   ":                               "",
		`C:\Windows\explorer.exe`:           "File Explorer",
		"git-credential-manager.exe":        "Git Credential Manager",
		`C:\Windows\System32\RuntimeBroker`: "",
	} {
		if got := requesterName(in); got != want {
			t.Errorf("requesterName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPromptWords(t *testing.T) {
	for _, c := range []struct {
		p    sysPrompt
		want string
	}{
		{sysPrompt{Kind: promptAdmin}, "Windows administrator prompt (UAC) from an unknown app: the desktop is blocked until it's answered or cancelled."},
		{sysPrompt{Kind: promptAdmin, App: "PowerShell"}, "Windows administrator prompt (UAC) from PowerShell: the desktop is blocked until it's answered or cancelled."},
		{sysPrompt{Kind: promptCredential}, "Windows sign-in prompt from an unknown app: the desktop is blocked until it's answered or cancelled."},
		{sysPrompt{Kind: promptPasskey}, "Windows passkey dialog from an unknown app: the desktop is blocked until it's answered or cancelled."},
	} {
		if got := c.p.upWords(); got != c.want {
			t.Errorf("got  %q\nwant %q", got, c.want)
		}
	}
	if got := (sysPrompt{Kind: promptAdmin}).goneWords(); got != "Windows administrator prompt (UAC) from an unknown app closed: the desktop can be used again." {
		t.Errorf("closed words: %q", got)
	}
}

// fakePrompts is a scan the test sets, and a clock it moves.
type fakePrompts struct {
	mu   sync.Mutex
	up   []sysPrompt
	now  time.Time
	said []string
}

func (f *fakePrompts) set(p ...sysPrompt) { f.mu.Lock(); f.up = p; f.mu.Unlock() }
func (f *fakePrompts) scan() []sysPrompt  { f.mu.Lock(); defer f.mu.Unlock(); return f.up }
func (f *fakePrompts) tell(s string)      { f.mu.Lock(); f.said = append(f.said, s); f.mu.Unlock() }
func (f *fakePrompts) told() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.said...)
}

func (f *fakePrompts) watcher() *promptWatcher {
	w := newPromptWatcher(f.scan, f.tell)
	w.now = func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }
	return w
}

func (f *fakePrompts) after(d time.Duration) { f.mu.Lock(); f.now = f.now.Add(d); f.mu.Unlock() }

// Once when it appears, however many scans see it; once when it is gone; and
// only after it has stayed gone for the grace (a dialog redrawing is not
// closed and opened again).
func TestAPromptIsToldOnceAndOnceMoreWhenItCloses(t *testing.T) {
	f := &fakePrompts{now: time.Unix(1000, 0)}
	w := f.watcher()
	w.step() // nothing up: nothing said
	if n := len(f.told()); n != 0 {
		t.Fatalf("said %d things with no prompt up", n)
	}
	uac := sysPrompt{PID: 1068, Kind: promptAdmin}
	f.set(uac)
	for i := 0; i < 5; i++ {
		w.step()
		f.after(200 * time.Millisecond)
	}
	if got := f.told(); len(got) != 1 || got[0] != uac.upWords() {
		t.Fatalf("five scans of one prompt said %q", got)
	}

	// Gone for less than the grace: not yet closed.
	f.set()
	f.after(promptClearGrace / 2)
	w.step()
	if got := f.told(); len(got) != 1 {
		t.Fatalf("a prompt missing for a moment was told closed: %q", got)
	}
	// Back within the grace: still the same prompt, not told again.
	f.set(uac)
	w.step()
	f.set()
	f.after(promptClearGrace)
	w.step()
	got := f.told()
	if len(got) != 2 || got[1] != uac.goneWords() {
		t.Fatalf("after it stayed gone: %q", got)
	}
	w.step()
	if n := len(f.told()); n != 2 {
		t.Errorf("closed was told %d times", n-1)
	}

	// The same process putting it up again later is a new prompt.
	f.set(uac)
	w.step()
	if got := f.told(); len(got) != 3 || got[2] != uac.upWords() {
		t.Errorf("a prompt up again after closing: %q", got)
	}
}

// Two prompts at once are two notices each way.
func TestTwoPromptsAreToldApart(t *testing.T) {
	f := &fakePrompts{now: time.Unix(1000, 0)}
	w := f.watcher()
	uac := sysPrompt{PID: 1, Kind: promptAdmin}
	key := sysPrompt{PID: 2, Kind: promptPasskey, App: "Chrome"}
	f.set(uac)
	w.step()
	f.set(uac, key)
	w.step()
	f.set(key)
	f.after(promptClearGrace)
	w.step()
	want := []string{uac.upWords(), key.upWords(), uac.goneWords()}
	if got := f.told(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// run scans at start, on a kick, and on its own tick, and returns on stop.
func TestPromptWatcherRunsOnKickTickAndStops(t *testing.T) {
	f := &fakePrompts{now: time.Unix(1000, 0)}
	w := f.watcher()
	f.set(sysPrompt{PID: 7, Kind: promptCredential})
	stop, kick := make(chan struct{}), make(chan struct{}, 1)
	done := make(chan struct{})
	go func() { w.run(stop, kick, time.Hour); close(done) }()
	waitTold(t, f, 1) // the first scan, at start

	f.set(sysPrompt{PID: 8, Kind: promptAdmin})
	kick <- struct{}{}
	waitTold(t, f, 2) // the kick, an hour before any tick

	close(stop)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("run did not return on stop")
	}

	// And the tick alone, with no kick.
	f2 := &fakePrompts{now: time.Unix(1000, 0)}
	w2 := f2.watcher()
	stop2 := make(chan struct{})
	defer close(stop2)
	go w2.run(stop2, nil, 10*time.Millisecond)
	f2.set(sysPrompt{PID: 9, Kind: promptAdmin})
	waitTold(t, f2, 1)
}

func waitTold(t *testing.T, f *fakePrompts, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for len(f.told()) < n {
		if time.Now().After(deadline) {
			t.Fatalf("told %q, want %d notices", f.told(), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The notice reaches a connected viewer at once, as a notification, and is
// written into the session, where a viewer who comes later reads it.
func TestASystemPromptIsToldToViewersAndTheSession(t *testing.T) {
	box, _ := crypto.NewBox(make([]byte, 32))
	a := &Agent{box: box, buf: newScrollback(1 << 16)}
	localEnd, localViewer := wsPair(t)
	a.addLocalConn(localEnd)
	text := sysPrompt{Kind: promptPasskey, App: "Chrome"}.upWords()
	a.tellSystemPrompt(text)
	if got := notifyOn(t, box, localViewer); got != text {
		t.Errorf("the viewer got %q", got)
	}
	if got := sessionText(t, a); !strings.Contains(got, text) || strings.Contains(got, "notified viewers") {
		t.Errorf("the session reads %q", got)
	}
}

// No viewer connected: still written into the session, and nothing fails.
func TestASystemPromptWithNoViewerIsStillInTheSession(t *testing.T) {
	a := noticeAgent(t)
	text := sysPrompt{Kind: promptAdmin}.upWords()
	a.tellSystemPrompt(text)
	if got := sessionText(t, a); !strings.Contains(got, text) {
		t.Errorf("the session reads %q", got)
	}
}

func sessionText(t *testing.T, a *Agent) string {
	t.Helper()
	var b strings.Builder
	for _, chunk := range a.buf.From(0) {
		pt, err := a.box.Decrypt(chunk.Data)
		if err != nil {
			t.Fatalf("decrypt: %v", err)
		}
		b.Write(pt)
	}
	return b.String()
}

// Where there are no such prompts, the watcher costs nothing: it returns at
// once rather than scanning forever.
func TestNoPromptWatcherOffWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has prompts to watch")
	}
	a := noticeAgent(t)
	done := make(chan struct{})
	go func() { a.watchSystemPrompts(make(chan struct{})); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the watcher ran on a platform with nothing to watch")
	}
}
