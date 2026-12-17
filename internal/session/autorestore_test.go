// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A session's automatic-restore record is kept across processes (a daemon
// restarted reads the count it left), and goes with its restore record: a
// session ended on purpose starts afresh.
func TestAutoRestoreRecordIsKeptAndGoesWithTheRestoreRecord(t *testing.T) {
	isolateHome(t)
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	if err := WriteAutoRestore("abcd1234", AutoRestore{Tries: []time.Time{t0, t0.Add(time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	if got := ReadAutoRestore("ABCD1234"); len(got.Tries) != 2 || !got.Tries[1].Equal(t0.Add(time.Minute)) || got.Stopped {
		t.Fatalf("read back %+v", got)
	}
	if err := ClearRestore("abcd1234"); err != nil {
		t.Fatal(err)
	}
	if got := ReadAutoRestore("abcd1234"); len(got.Tries) != 0 {
		t.Errorf("the automatic-restore record outlived its restore record: %+v", got)
	}
	_ = WriteAutoRestore("abcd1234", AutoRestore{Stopped: true, Why: "w"})
	ClearAutoRestore("abcd1234")
	if got := ReadAutoRestore("abcd1234"); got.Stopped {
		t.Errorf("a restore by hand did not start the count afresh: %+v", got)
	}
}

// Only what a session's lines say since it was watched counts: a line from
// a life before (its own end then) is not how this one went.
func TestLoggedSinceKeepsOnlyThisLifesLines(t *testing.T) {
	h := isolateHome(t)
	p := filepath.Join(h, "restore", "events.log")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	log := strings.Join([]string{
		t0.Format(time.RFC3339) + " ABCD1234 ended: its shell ended: exit status 0 (pid 10)",
		t0.Add(5*time.Second).Format(time.RFC3339) + " OTHER999 ended: signal: SIGTERM received (pid 11)",
		t0.Add(9*time.Second).Format(time.RFC3339) + " ABCD1234 ended: signal: SIGTERM received (pid 12)",
		"",
	}, "\n")
	if err := os.WriteFile(p, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	got := LoggedSince("abcd1234", t0.Add(9*time.Second+300*time.Millisecond))
	if len(got) != 1 || got[0] != "ended: signal: SIGTERM received (pid 12)" {
		t.Errorf("since the watch began: %q", got)
	}
	if got := LoggedSince("abcd1234", t0.Add(time.Minute)); len(got) != 0 {
		t.Errorf("nothing said since: %q", got)
	}
}
