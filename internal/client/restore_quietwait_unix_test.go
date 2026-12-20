// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"reminal/internal/crypto"
	"reminal/internal/pty"
)

// quietShell is a restored session whose shell is the script body (it
// prints its prompt, then echoes what is typed: cat on a terminal), its
// output pumped into the session as a real one's is.
func quietShell(t *testing.T, body string) *Agent {
	t.Helper()
	sh := filepath.Join(t.TempDir(), "sh")
	if err := os.WriteFile(sh, []byte("#!/bin/sh\n"+body+"\nexec cat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	term, err := pty.Start(sh)
	if err != nil {
		t.Fatal(err)
	}
	key, err := crypto.NewSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	box, err := crypto.NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{box: box, buf: newScrollback(1 << 20), term: term, restoreRun: "echo resumed-42", screen: testScreen(t, 80, 24)}
	pumped := make(chan struct{})
	go func() { a.pumpPTY(); close(pumped) }()
	// Hung up first: a close alone does not end the read under way
	// (Session.Hangup), and the pump is this test's to end.
	// Its restore-record saves under way off their caller's goroutine
	// (saveRestoreSoon) waited for too: one that wrote after the test's home
	// was being removed failed its cleanup ("directory not empty").
	t.Cleanup(func() { term.Hangup(); _ = term.Close(); <-pumped; a.bgSaves.Wait() })
	return a
}

// shown is what the session has recorded, in order, as text.
func (a *Agent) shown(t *testing.T) string {
	t.Helper()
	a.buf.mu.Lock()
	entries := append([]scrollEntry(nil), a.buf.entries...)
	a.buf.mu.Unlock()
	var b strings.Builder
	for _, e := range entries {
		p, err := a.box.Decrypt(e.Data)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(p)
	}
	return b.String()
}

func waitShown(t *testing.T, a *Agent, s string, within time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < within {
		if strings.Contains(a.shown(t), s) {
			return time.Since(start)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%q not shown within %v; shown: %q", s, within, a.shown(t))
	return 0
}

// restoreInBackground starts a's restore and has the test end it: the
// restore is released (signalRegistered) and waited for, by end or else by
// a cleanup that runs before the shell is closed. Released, it still waits
// for the prompt and types its resume (up to 10 s, a look every 100 ms):
// left running, that outlived the test.
func restoreInBackground(t *testing.T, a *Agent) (end func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); a.restoreStart() }()
	var once sync.Once
	end = func() { once.Do(func() { a.signalRegistered(); <-done }) }
	t.Cleanup(end)
	return end
}

// The new shell's prompt is usually drawn while the restore waits for the
// session's first try at the relay, so it is already there when the resume
// looks for it: the resume is typed once the screen is quiet, not after the
// wait's 10 s deadline.
func TestARestoreTypesItsResumeSoonWhenThePromptIsAlreadyDrawn(t *testing.T) {
	a := quietShell(t, `printf 'ready$ '`)
	waitShown(t, a, "ready$ ", 5*time.Second)
	time.Sleep(500 * time.Millisecond) // drawn well before the restore looks
	a.signalRegistered()
	began := time.Now()
	a.restoreStart()
	if took := time.Since(began); took > 3*time.Second {
		t.Fatalf("the resume was typed %v after the restore began (the prompt was already drawn)", took.Round(10*time.Millisecond))
	}
	waitShown(t, a, "echo resumed-42", 2*time.Second)
}

// Control: a shell still starting (its profile running, nothing printed
// yet) is not typed into: the resume waits for its prompt.
func TestARestoreWaitsForTheShellsPromptBeforeTypingItsResume(t *testing.T) {
	a := quietShell(t, `sleep 1.5; printf 'ready$ '`)
	a.signalRegistered()
	a.restoreStart()
	waitShown(t, a, "echo resumed-42", 2*time.Second)
	out := a.shown(t)
	if p, r := strings.Index(out, "ready$ "), strings.Index(out, "echo resumed-42"); p < 0 || r < p {
		t.Fatalf("the resume was typed before the shell's prompt: %q", out)
	}
}

// A shell that prints a line, then goes on starting (an nvm, conda or pyenv
// set-up after "Last login: …") before it draws its prompt: quiet for a
// moment, but no prompt yet. The resume waits for the prompt.
func TestARestoreWaitsForThePromptPastALineAndAPause(t *testing.T) {
	a := quietShell(t, `printf 'Last login: Tue Oct 27 on ttys001\n'; sleep 1.5; printf 'ready$ '`)
	a.signalRegistered()
	a.restoreStart()
	waitShown(t, a, "echo resumed-42", 2*time.Second)
	out := a.shown(t)
	if p, r := strings.Index(out, "ready$ "), strings.Index(out, "echo resumed-42"); p < 0 || r < p {
		t.Fatalf("the resume was typed before the shell's prompt: %q", out)
	}
}

// What a person types while the resume waits for the prompt (a viewer who
// opened the session at once) is kept, and typed after the resume, never
// into the middle of it. (Its agent up at once here: the wait for it has its
// own test.)
func TestWhatIsTypedWhileARestoreWaitsIsTypedAfterItsResume(t *testing.T) {
	a := quietShell(t, `sleep 1.5; printf 'ready$ '`)
	a.resumeUpFor = func(*Agent, time.Time, time.Duration) bool { return true }
	t.Cleanup(func() { waitResumeHold(t, a) })
	a.holdTyped() // as Run does for a restored session
	a.signalRegistered()
	go func() {
		time.Sleep(200 * time.Millisecond)
		_, _ = a.typeIn([]byte("zq-typed")) // a viewer's keys, as serveConn types them
	}()
	a.restoreStart()
	waitShown(t, a, "zq-typed", 2*time.Second)
	out := a.shown(t)
	// First on the shell's line, the resume; then what was typed (cat then
	// echoes the resume's line after them, as a shell would run it).
	r, h := strings.Index(out, "echo resumed-42"), strings.Index(out, "zq-typed")
	if r < 0 || h < r {
		t.Fatalf("what was typed meanwhile was not typed after the resume: %q", out)
	}
}

// Held no longer than typedHoldMax: a restored session whose relay is slow
// to answer its first try (the resume waits on it) does not keep a person's
// keys from the shell. Shortened here; it is 12 s.
func TestKeysHeldWhileTheRelayIsSlowAreTypedWithinTheHoldsBound(t *testing.T) {
	if typedHoldMax != 12*time.Second {
		t.Fatalf("typedHoldMax is %v", typedHoldMax)
	}
	old := typedHoldMax
	typedHoldMax = time.Second
	t.Cleanup(func() { typedHoldMax = old }) // after the restore has ended
	a := quietShell(t, `printf 'ready$ '`)
	a.holdTyped()
	end := restoreInBackground(t, a) // its relay never answers here: the resume waits
	time.Sleep(200 * time.Millisecond)
	_, _ = a.typeIn([]byte("zq-typed"))
	took := waitShown(t, a, "zq-typed", 3*time.Second)
	if took > 2*time.Second {
		t.Fatalf("a held key reached the shell %v after it was typed", took)
	}
	if strings.Contains(a.shown(t), "echo resumed-42") {
		t.Fatal("the resume was typed without its relay's answer")
	}
	end()
}

// An agent's keys (the keys control: MCP send_keys) sent while a restored
// session waits to type its resume are typed after it, not into it.
func TestAnAgentsKeysWhileARestoreWaitsAreTypedAfterItsResume(t *testing.T) {
	a := quietShell(t, `printf 'ready$ '`)
	a.holdTyped()
	a.signalRegistered()
	sent := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		sent <- a.handleKeysControl(base64.StdEncoding.EncodeToString([]byte("zq-agent")))
	}()
	a.restoreStart()
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	waitShown(t, a, "zq-agent", 2*time.Second)
	out := a.shown(t)
	if r, k := strings.Index(out, "echo resumed-42"), strings.Index(out, "zq-agent"); r < 0 || k < r {
		t.Fatalf("the agent's keys were not typed after the resume: %q", out)
	}
}

// The keys verb, through the control socket as MCP send_keys and the CLI
// send it, is given long enough for a restored session's hold: its caller
// is not told it timed out while its keys are still to be typed (and so
// types them again).
func TestTheKeysVerbWaitsOutARestoresHoldThroughTheControlSocket(t *testing.T) {
	home, err := os.MkdirTemp("", "h") // short: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	old := typedHoldMax
	typedHoldMax = 4 * time.Second           // past the 3 s the other verbs are given
	t.Cleanup(func() { typedHoldMax = old }) // after the restore has ended
	a := quietShell(t, `printf 'ready$ '`)
	t.Cleanup(a.listenControl())
	a.holdTyped()
	end := restoreInBackground(t, a) // its relay never answers here: the hold lasts
	began := time.Now()
	if err := InjectAgentKeys(os.Getpid(), []byte("zq-agent")); err != nil {
		t.Fatalf("the keys verb failed after %v: %v", time.Since(began).Round(100*time.Millisecond), err)
	}
	waitShown(t, a, "zq-agent", 2*time.Second)
	if n := strings.Count(a.shown(t), "zq-agent"); n != 1 {
		t.Fatalf("its keys shown %d times", n)
	}
	end()
}

// waitResumeHold waits until a's wait for its resumed agent is over (its
// goroutine ended), so nothing of it outlives the test. Registered after
// quietShell, it runs before the shell is closed.
func waitResumeHold(t *testing.T, a *Agent) {
	t.Helper()
	a.typedMu.Lock()
	done := a.resumeHold
	a.typedMu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(resumedAgentHoldMax + 5*time.Second):
		t.Error("the wait for the resumed agent never ended")
	}
}

// Keys typed after a restored session's resume is typed, while the agent it
// resumes is still starting, are held until that agent is up (in front, its
// ready hook spoken, or its first screen settled), then typed in order: typed
// into an agent still coming up, a key was lost. A space typed about 3 s
// after a machine restart, as Claude Code came back, was taken by the
// machine (typed into the terminal, acknowledged) and never reached its box:
// one key gone, nothing said. Stood in here: "up" is the test's to say.
func TestKeysTypedWhileTheResumedAgentStartsWaitForItToBeUp(t *testing.T) {
	var up sync.Mutex
	isUp := false
	a := quietShell(t, `printf 'ready$ '`)
	a.resumeUpFor = func(*Agent, time.Time, time.Duration) bool { up.Lock(); defer up.Unlock(); return isUp }
	t.Cleanup(func() { waitResumeHold(t, a) })
	a.holdTyped() // as Run does for a restored session
	end := restoreInBackground(t, a)
	a.signalRegistered()
	waitShown(t, a, "echo resumed-42", 3*time.Second)
	// Its command typed; its agent not up yet: a key typed now waits.
	_, _ = a.typeIn([]byte("zq-starting"))
	time.Sleep(600 * time.Millisecond)
	if strings.Contains(a.shown(t), "zq-starting") {
		t.Fatal("a key typed while the resumed agent was still starting went straight into it")
	}
	up.Lock()
	isUp = true
	up.Unlock()
	waitShown(t, a, "zq-starting", 2*time.Second)
	if n := strings.Count(a.shown(t), "zq-starting"); n != 1 {
		t.Fatalf("the held key shown %d times", n)
	}
	end()
}

// An agent that never comes up (its program missing, a resume that fails)
// does not keep a person's keys for good: past resumedAgentHoldMax they are
// typed. Shortened here; it is 30 s.
func TestKeysHeldForAResumedAgentThatNeverComesUpAreTypedWithinTheBound(t *testing.T) {
	if resumedAgentHoldMax != 30*time.Second {
		t.Fatalf("resumedAgentHoldMax is %v", resumedAgentHoldMax)
	}
	a := quietShell(t, `printf 'ready$ '`)
	a.resumeHoldFor = time.Second
	a.resumeUpFor = func(*Agent, time.Time, time.Duration) bool { return false }
	t.Cleanup(func() { waitResumeHold(t, a) })
	a.holdTyped()
	end := restoreInBackground(t, a)
	a.signalRegistered()
	waitShown(t, a, "echo resumed-42", 3*time.Second)
	_, _ = a.typeIn([]byte("zq-never"))
	took := waitShown(t, a, "zq-never", 3*time.Second)
	if took < 500*time.Millisecond {
		t.Fatalf("typed after %v: not held for its agent at all", took)
	}
	end()
}
