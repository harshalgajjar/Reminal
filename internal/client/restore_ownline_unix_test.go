// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"testing"
	"time"
)

// The command a restore (or a wake) types to start its agent again is the
// program's own, typed at the shell: never in the agent's conversation, so
// never a line sent to it. Kept as one, it was the only line sent since the
// agent resumed, nothing held it, and the agent's conversation was no longer
// known exactly (a sleep to be woken by itself was refused). Keys typed for
// the agent afterwards are still lines sent.
func TestARestoresOwnResumeCommandIsNoLineSent(t *testing.T) {
	a := quietShell(t, `printf 'ready$ '`)
	a.restoreRun = "nice -n 10 claude --resume 69c6f550-1da1-4f32-b21f-593b4a43c3e4"
	waitShown(t, a, "ready$ ", 5*time.Second)
	a.signalRegistered()
	a.restoreStart()
	waitShown(t, a, "claude --resume", 3*time.Second)
	a.metaMu.Lock()
	sent := a.typing.sentSince(time.Time{})
	a.metaMu.Unlock()
	if len(sent) != 0 {
		t.Fatalf("the restore's own command was kept as %d line(s) sent", len(sent))
	}
	if err := a.injectKeys([]byte("my number is 701\r")); err != nil {
		t.Fatal(err)
	}
	a.metaMu.Lock()
	sent = a.typing.sentSince(time.Time{})
	a.metaMu.Unlock()
	if len(sent) != 1 || sent[0].sum != wordsSum("my number is 701") {
		t.Fatalf("a line typed for the agent after it: got %d sent", len(sent))
	}
}
