// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"reminal/internal/session"
)

// A session restarted in place (same pid, the shell running on) keeps when
// it was last active and when a person last typed. The new image started
// with neither and wrote its record at once: a session used minutes before
// a restart read as idle since it started (weeks, in a list of sessions),
// and one typed into a moment before read as quiet to the daemon moving
// sessions onto a newer binary (followQuiet).
func TestAHotRestartKeepsTheSessionsLastActivity(t *testing.T) {
	home := shortTempHome(t)
	t.Setenv("HOME", home)
	t.Setenv("REMINAL_OWNERS_DIR", filepath.Join(home, "etc"))

	const id = "LASTACT1"
	started := time.Now().Add(-36 * 24 * time.Hour).Truncate(time.Second)
	output := time.Now().Add(-30 * time.Minute).Truncate(time.Second)
	typed := time.Now().Add(-5 * time.Second).Truncate(time.Second)

	// The process before: its record, as its last flush wrote it.
	before := &Agent{sessionID: id, startedAt: started, name: "work"}
	before.lastActivity, before.lastInput = output, typed
	rec := before.activeRecord(0)
	rec.PID = os.Getpid() // a hot restart keeps the pid
	if err := session.WriteActive(rec); err != nil {
		t.Fatal(err)
	}

	// The new image, as the restart builds it: Run takes over the record
	// before it writes its own.
	after := &Agent{sessionID: id, startedAt: started, resumed: true}
	after.takeOverRecord()
	got := after.activeRecord(0)

	if !got.LastActivity.Equal(output) {
		t.Errorf("last activity %s after a hot restart, was %s (idle %s, want %s)",
			got.LastActivity.Format(time.RFC3339), output.Format(time.RFC3339),
			got.IdleFor(time.Now()).Round(time.Minute), time.Since(output).Round(time.Minute))
	}
	if !got.LastInput.Equal(typed) {
		t.Errorf("last input %s after a hot restart, was %s", got.LastInput.Format(time.RFC3339), typed.Format(time.RFC3339))
	}
	if quiet := time.Since(got.LastInput) >= followQuiet; quiet {
		t.Errorf("typed into %s ago, the restarted session reads as quiet to the daemon (followQuiet %s)",
			time.Since(typed).Round(time.Second), followQuiet)
	}
	if got.Name != "work" {
		t.Errorf("name %q after a hot restart, want %q", got.Name, "work")
	}

	// Activity of its own after the restart is newer and wins.
	now := time.Now()
	after.markActivity(now)
	if got := after.activeRecord(0).LastActivity; !got.Equal(now) {
		t.Errorf("new output at %s, the record says %s", now.Format(time.RFC3339Nano), got.Format(time.RFC3339Nano))
	}
}
