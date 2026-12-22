// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"reminal/internal/client"
	"reminal/internal/session"
)

// A restored session whose agent cannot be made (its shell gone before the
// handshake) leaves why in its restore log, as one whose record cannot be
// read does: reading the id takes it out of the environment, so it is read
// once.
func TestARestoredSessionThatDoesNotStartSaysWhy(t *testing.T) {
	isolateHome(t)
	const id = "RSTR1234"
	if err := session.WriteRestore(session.Restore{ID: id, PIN: "123456", Headless: true, SavedAt: time.Now()}); err != nil {
		t.Fatalf("WriteRestore: %v", err)
	}
	t.Setenv("REMINAL_RESTORE", id)

	failed := errors.New("read handshake: EOF")
	_, err := headlessAgent(client.AgentOptions{Headless: true}, func(string, client.AgentOptions) (*client.Agent, error) {
		return nil, failed
	})
	if !errors.Is(err, failed) {
		t.Fatalf("headlessAgent: %v, want %v", err, failed)
	}
	if got := session.LastEndedLine(id); !strings.Contains(got, "restored and did not start: read handshake: EOF") {
		t.Errorf("restore log for %s says %q: want why it did not start", id, got)
	}
}
