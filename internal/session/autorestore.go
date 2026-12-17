// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// sufAutoRestore names a session's automatic-restore record, beside its
// restore record: when the daemon brought it back after it stopped
// unexpectedly, and whether it has stopped doing so. Plain (it holds no
// secret: times and a reason), and gone with the restore record
// (ClearRestore), so a session ended on purpose starts afresh.
const sufAutoRestore = ".auto"

// AutoRestore is a session's automatic-restore record.
type AutoRestore struct {
	// Tries are when the daemon brought it back, oldest first.
	Tries []time.Time `json:"tries,omitempty"`
	// Stopped: it kept stopping unexpectedly, and the daemon no longer brings
	// it back by itself; Why says what was seen. Only a restore by hand (or a
	// session ended on purpose) starts it afresh.
	Stopped bool   `json:"stopped,omitempty"`
	Why     string `json:"why,omitempty"`
}

// ReadAutoRestore is session id's automatic-restore record (empty when none).
func ReadAutoRestore(id string) AutoRestore {
	var ar AutoRestore
	p, err := restorePath(strings.ToUpper(id), sufAutoRestore)
	if err != nil {
		return ar
	}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &ar)
	}
	return ar
}

// WriteAutoRestore keeps session id's automatic-restore record.
func WriteAutoRestore(id string, ar AutoRestore) error {
	p, err := restorePath(strings.ToUpper(id), sufAutoRestore)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(ar)
	if err != nil {
		return err
	}
	return writeFileAtomic(p, b)
}

// ClearAutoRestore forgets session id's automatic-restore record: a restore
// by hand starts its count afresh.
func ClearAutoRestore(id string) {
	if p, err := restorePath(strings.ToUpper(id), sufAutoRestore); err == nil {
		_ = os.Remove(p)
	}
}

// LoggedSince is every line kept for session id in the restore log at or after
// since (to the second, as the log keeps time), oldest first, without its
// time and id.
func LoggedSince(id string, since time.Time) []string {
	dir, err := restoreDir()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, "events.log"))
	if err != nil {
		return nil
	}
	from := since.Truncate(time.Second)
	mark := " " + strings.ToUpper(id) + " "
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		sp := strings.IndexByte(l, ' ')
		if sp <= 0 || !strings.HasPrefix(l[sp:], mark) {
			continue
		}
		if t, err := time.Parse(time.RFC3339, l[:sp]); err != nil || t.Before(from) {
			continue
		}
		out = append(out, l[sp+len(mark):])
	}
	return out
}
