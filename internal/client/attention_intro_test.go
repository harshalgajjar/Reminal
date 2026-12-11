// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func introScreen(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// pi 1.9.1's first-start intro, drawn over its whole screen until a key is
// pressed: Enter starts a sign-up, Escape returns. It takes the next key,
// so the session needs the person (never "done"), and words are not typed
// into it. Its own screen after Escape is the control: done, and typed into.
func TestAFirstStartIntroThatTakesTheNextKeyIsNotTypedInto(t *testing.T) {
	intro, rest := introScreen(t, "pi-intro"), introScreen(t, "pi-rest")
	for _, c := range []struct {
		name, screen, want string
	}{{"intro", intro, "input"}, {"after escape", rest, "done"}} {
		if got := classifyAttn(true, attentionProbeTail(c.screen, attnTailRows), 5000); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if harnessProblemIn(harnessTail(c.screen, harnessRows), "pi") {
			t.Errorf("%s: read as logged out", c.name)
		}
	}
	// Live, its colours shimmer, so the screen never settles: read as working.
	// It needs the person all the same. Its bottom rows as reminal read them.
	const styled = "\x1b[0m\x1b[38;5;243menter to \x1b[0m\x1b[38;5;90msign up\n" +
		"  \x1b[0m\x1b[38;5;235m⠁                \x1b[0m\x1b[38;5;234m⠄\n" +
		"\x1b[0m\x1b[38;5;243mescape to return   \x1b[0m\x1b[38;5;234m⠂\n" +
		"  \x1b[0m\x1b[38;5;234m⠄     \x1b[0m\x1b[38;5;236m⠈"
	for _, c := range []struct {
		name, bottom, want string
	}{
		{"intro", attentionProbeTail(intro, attnPromptRows), "input"},
		{"intro, styled", styled, "input"},
		{"after escape", attentionProbeTail(rest, attnPromptRows), "working"},
	} {
		on := attnIntroOnScreen(c.bottom)
		if got, _ := resolveAttn("working", nil, time.Now(), time.Time{}, 0, attnLooksLikePrompt(c.bottom), false, false, false, false, on); got != c.want {
			t.Errorf("%s, moving: %q, want %q", c.name, got, c.want)
		}
	}
	for _, c := range []struct {
		name, state, screen, want string
	}{
		{"intro, still", "done", intro, speechAsking},
		{"intro, a caption changing", "working", intro, speechAsking},
		{"after escape", "done", rest, ""},
	} {
		a, _, _ := speechAgent(t)
		a.speech.blocked = nil
		a.attnFG, a.attnState = "pi", c.state
		a.screen = testScreen(t, 120, 40)
		_, _ = a.screen.Write([]byte(strings.ReplaceAll(strings.TrimRight(c.screen, "\n"), "\n", "\r\n")))
		if got := a.speechBlocked(); got != c.want {
			t.Errorf("%s: speechBlocked = %q, want %q", c.name, got, c.want)
		}
	}
}
