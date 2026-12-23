// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"strings"
	"sync"
	"time"
)

// Telling the session the moment Windows puts up a prompt that blocks remote
// control.
//
// An administrator prompt (UAC), a "Windows Security" sign-in box, or the
// passkey dialog a browser opens for "Sign in with a passkey" each holds the
// desktop until someone answers it, and none of them takes our input: the
// administrator prompt runs above us (or on its own secure desktop), and the
// credential dialogs ignore injected clicks. From the viewer the machine just
// stops responding. Waiting for a click to fail before saying so (see
// noteInputBlocked) is too late, and names nothing; so the agent watches for
// the prompts themselves and says, once, which kind is up, which app asked for
// it, and that the desktop is blocked, then once more when it is gone.
//
// Detection only: nothing here answers, closes or ends a prompt, and it needs
// no more rights than the agent already has. This file is the part with no
// operating system in it (what a prompt is called, once per prompt, cleared);
// sysprompt_windows.go finds them.

// promptKind is which Windows prompt is up.
type promptKind int

const (
	promptAdmin      promptKind = iota // UAC consent (consent.exe)
	promptCredential                   // a "Windows Security" sign-in box (CredentialUIBroker.exe)
	promptPasskey                      // the passkey / Windows Hello dialog of a WebAuthn request (CredentialUIBroker.exe)
)

// sysPrompt is one prompt that is up: the process drawing it (its identity,
// so it is told once) and, when it can be named, the app that asked for it.
type sysPrompt struct {
	PID  uint32
	Kind promptKind
	App  string // plain name of the requesting app; "" when it cannot be known
}

// promptHost is what the operating system shows about a process that may be
// drawing a prompt, before it is judged one.
type promptHost struct {
	PID uint32
	Exe string // image base name, e.g. "consent.exe"
	// Window: it has a visible top-level window on our desktop.
	Window bool
	// OtherDesktop: input is on a desktop other than ours (the secure desktop),
	// where its window cannot be seen from here.
	OtherDesktop bool
	// OwnerExe is the image of the process owning the dialog's owner window,
	// the app it was raised for ("" when the dialog has no owner).
	OwnerExe string
	// OwnerWebAuthn: that process has the Windows WebAuthn library loaded, so
	// what it asked for is a passkey.
	OwnerWebAuthn bool
}

// classifyPrompt says whether h is drawing a prompt that blocks the desktop,
// and which.
//
// consent.exe exists only while an administrator prompt is up, so its process
// is the whole answer, and it is seen even on the secure desktop. The
// credential broker can outlive its dialog, so it counts only while it shows a
// window, or while input has gone to a desktop we cannot see into (a sign-in
// box on the secure desktop).
func classifyPrompt(h promptHost) (sysPrompt, bool) {
	p := sysPrompt{PID: h.PID, App: requesterName(h.OwnerExe)}
	switch strings.ToLower(h.Exe) {
	case "consent.exe":
		p.Kind = promptAdmin
	case "credentialuibroker.exe":
		if !h.Window && !h.OtherDesktop {
			return sysPrompt{}, false
		}
		p.Kind = promptCredential
		if h.OwnerWebAuthn {
			p.Kind = promptPasskey
		}
	default:
		return sysPrompt{}, false
	}
	return p, true
}

// requesterNames are the plain names of apps that commonly raise these
// prompts. Anything else is called by its program name.
var requesterNames = map[string]string{
	"chrome":                 "Chrome",
	"msedge":                 "Microsoft Edge",
	"firefox":                "Firefox",
	"brave":                  "Brave",
	"opera":                  "Opera",
	"vivaldi":                "Vivaldi",
	"explorer":               "File Explorer",
	"powershell":             "PowerShell",
	"pwsh":                   "PowerShell",
	"cmd":                    "Command Prompt",
	"windowsterminal":        "Windows Terminal",
	"outlook":                "Outlook",
	"olk":                    "Outlook",
	"ms-teams":               "Teams",
	"teams":                  "Teams",
	"onedrive":               "OneDrive",
	"git-credential-manager": "Git Credential Manager",
	"code":                   "Visual Studio Code",
}

// notRequesters are Windows' own go-betweens: a prompt "from" one of them says
// nothing about which app asked, so it is called unknown instead.
var notRequesters = map[string]bool{
	"svchost": true, "dllhost": true, "rundll32": true, "runtimebroker": true,
	"consent": true, "credentialuibroker": true, "applicationframehost": true,
}

// requesterName turns an image name ("chrome.exe", or a full path) into the
// app's plain name, or "" when it is empty or one of Windows' go-betweens.
func requesterName(exe string) string {
	exe = strings.TrimSpace(exe)
	if i := strings.LastIndexAny(exe, `\/`); i >= 0 {
		exe = exe[i+1:]
	}
	base := exe
	if strings.HasSuffix(strings.ToLower(base), ".exe") {
		base = base[:len(base)-4]
	}
	low := strings.ToLower(base)
	if low == "" || notRequesters[low] {
		return ""
	}
	if n, ok := requesterNames[low]; ok {
		return n
	}
	return base
}

// title is the prompt as a person would call it, with the app that asked.
func (p sysPrompt) title() string {
	var kind string
	switch p.Kind {
	case promptAdmin:
		kind = "Windows administrator prompt (UAC)"
	case promptPasskey:
		kind = "Windows passkey dialog"
	default:
		kind = "Windows sign-in prompt"
	}
	if p.App == "" {
		return kind + " from an unknown app"
	}
	return kind + " from " + p.App
}

// upWords is the notice for a prompt that just appeared.
func (p sysPrompt) upWords() string {
	return p.title() + ": the desktop is blocked until it's answered or cancelled."
}

// goneWords is the notice for a prompt that has closed.
func (p sysPrompt) goneWords() string {
	return p.title() + " closed: the desktop can be used again."
}

// promptClearGrace is how long a prompt must be missing before it is called
// closed, so a dialog redrawing (its window hidden for a moment) is not told
// as closed and up again.
const promptClearGrace = time.Second

// promptPollEvery is the fallback scan: a prompt appearing with no window
// event we hear of is still told within about this long.
const promptPollEvery = time.Second

// promptWatcher turns scans into notices: once when a prompt appears, once when
// it is gone.
type promptWatcher struct {
	scan   func() []sysPrompt
	notify func(string)
	now    func() time.Time

	mu sync.Mutex
	up map[uint32]promptSeen
}

type promptSeen struct {
	p    sysPrompt
	last time.Time
}

func newPromptWatcher(scan func() []sysPrompt, notify func(string)) *promptWatcher {
	return &promptWatcher{scan: scan, notify: notify, now: time.Now, up: map[uint32]promptSeen{}}
}

// step scans once and tells what changed.
func (w *promptWatcher) step() {
	found := w.scan()
	w.mu.Lock()
	now := w.now()
	var say []string
	for _, p := range found {
		if _, known := w.up[p.PID]; !known {
			say = append(say, p.upWords())
		}
		w.up[p.PID] = promptSeen{p: p, last: now}
	}
	for pid, s := range w.up {
		if now.Sub(s.last) >= promptClearGrace {
			delete(w.up, pid)
			say = append(say, s.p.goneWords())
		}
	}
	w.mu.Unlock()
	for _, s := range say {
		w.notify(s)
	}
}

// run scans at start, on every kick (a window event that may be a prompt), and
// every poll, until stop closes.
func (w *promptWatcher) run(stop <-chan struct{}, kick <-chan struct{}, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	w.step()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		case <-kick:
		}
		w.step()
	}
}

// promptSource is a platform's way to find prompts. A nil scan means the
// platform has none to find.
type promptSource struct {
	scan func() []sysPrompt
	kick <-chan struct{}
}

// watchSystemPrompts tells this session's viewers about blocking system
// prompts until stop closes. A no-op where the platform has none.
func (a *Agent) watchSystemPrompts(stop <-chan struct{}) {
	src := systemPromptSource()
	if src.scan == nil {
		return
	}
	newPromptWatcher(src.scan, a.tellSystemPrompt).run(stop, src.kick, promptPollEvery)
}

// tellSystemPrompt reaches whoever is watching this session at once: a
// notification to every viewer (a browser notification, or the bell in a
// terminal viewer), and the same line in the session, where a viewer who
// joins later still reads it. No viewer connected is not an error here.
func (a *Agent) tellSystemPrompt(text string) {
	_ = a.notifyViewers(text)
	a.broadcastNotice(text)
}
