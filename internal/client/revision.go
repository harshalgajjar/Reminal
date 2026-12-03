// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Revoke revisions. Every revoke raises a counter, and every session records
// the counters as they were when it began (its agent was made, which a hot
// restart does again): a session re-keys when either is now higher (the
// rekey control verb). Counters, not file times: a clock or a file system's
// times cannot make a revoke look older than the session.
//
//   - The machine's: next to owners.json, written by `reminal owners revoke`
//     (as root, as the owners list is; machineRevisionPath).
//   - The person's: in ~/.reminal, written by a self-revoke (the Machines
//     panel's ✕), which tombstones a device for this user's sessions
//     (userRevisionPath).
//
// Files of their own, which a reminal from before them neither reads nor
// rewrites: a field in owners.json would be dropped by an older reminal
// rewriting the list, and the count would go back.

const revisionFile = "revoke_revision"

// revisionMu serialises this process's raise; two processes raising at once
// may both write the same next value, which is still higher than every
// session's record, so a session re-keys either way.
var revisionMu sync.Mutex

func machineRevisionPath() string { return filepath.Join(ownersDir(), revisionFile) }

func userRevisionPath() (string, error) {
	dir, err := reminalDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, revisionFile), nil
}

// readRevision is the counter at path: 0 when it is not there (nothing
// revoked yet) or cannot be read.
func readRevision(path string) uint64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// raiseRevision raises the counter at path by one (perm for a new file).
func raiseRevision(path string, perm os.FileMode) error {
	revisionMu.Lock()
	defer revisionMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	next := readRevision(path) + 1
	return atomicWrite(path, []byte(strconv.FormatUint(next, 10)+"\n"), perm)
}

// revokeRevisions are the two counters a session records when it begins and
// compares with on a rekey.
type revokeRevisions struct{ Machine, User uint64 }

// currentRevokeRevisions reads both counters now.
func currentRevokeRevisions() revokeRevisions {
	r := revokeRevisions{Machine: readRevision(machineRevisionPath())}
	if p, err := userRevisionPath(); err == nil {
		r.User = readRevision(p)
	}
	return r
}

// rekeyDue reports whether a device was revoked since this process began
// (the rekey control verb acts only then).
func (a *Agent) rekeyDue() bool { return currentRevokeRevisions().newerThan(a.revokedAt) }

// newerThan reports whether a revoke has happened since was: either counter
// is higher.
func (r revokeRevisions) newerThan(was revokeRevisions) bool {
	return r.Machine > was.Machine || r.User > was.User
}
