// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Revoke revisions. Every revoke raises a counter, and every session records
// the counters as they were when it began (its agent was made, which a hot
// restart does again): a session re-keys when either now differs (the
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

// revision is a counter as read: a number (0 when its file is not there:
// nothing revoked yet), or Unreadable when its file is there but cannot be
// read or is not a number. Compared whole (!=): a session that recorded a
// number and now reads Unreadable re-keys once, and the restarted session
// records Unreadable, so it does not re-key again while the file stays
// that way; a number again is a change again.
type revision struct {
	N          uint64
	Unreadable bool
}

// readRevision is the counter at path. A file that is there but cannot be
// read or parsed is never taken as 0: it is Unreadable, and said once per
// file in this process.
func readRevision(path string) revision {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return revision{}
	}
	if err == nil {
		n, perr := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
		if perr == nil {
			return revision{N: n}
		}
		err = perr
	}
	if _, said := revisionWarned.LoadOrStore(path, true); !said {
		log.Printf("WARN revoke counter %s cannot be read (%v): taken as a change, so open sessions re-key", path, err)
	}
	return revision{Unreadable: true}
}

// revisionWarned holds the counter files already said to be unreadable.
var revisionWarned sync.Map

// raiseRevision raises the counter at path by one (perm for a new file). A
// counter that cannot be read is replaced by a number no session recorded:
// the time now in nanoseconds, far past any count.
func raiseRevision(path string, perm os.FileMode) error {
	revisionMu.Lock()
	defer revisionMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	cur := readRevision(path)
	next := cur.N + 1
	if cur.Unreadable {
		next = uint64(time.Now().UnixNano())
	}
	return atomicWrite(path, []byte(strconv.FormatUint(next, 10)+"\n"), perm)
}

// raiseAroundSave raises the counter at path, runs save (writing the list
// the revoke changes), and raises it again. A session that begins between
// the first raise and the save records the raised counter while the revoked
// device is still in the list it reads; the second raise makes the counter
// differ from what that session recorded, so the revoke is due for it too.
// raiseErr is a raise that failed (the first one stops the save); saveErr
// is save's own.
func raiseAroundSave(path string, perm os.FileMode, save func() error) (raiseErr, saveErr error) {
	if err := raiseRevision(path, perm); err != nil {
		return err, nil
	}
	if revokeMidWindow != nil {
		revokeMidWindow()
	}
	if err := save(); err != nil {
		return nil, err
	}
	return raiseRevision(path, perm), nil
}

// revokeMidWindow, when set, runs between a revoke's first raise and its
// save: a test begins a session there.
var revokeMidWindow func()

// revokeRevisions are the two counters a session records when it begins and
// compares with on a rekey.
type revokeRevisions struct{ Machine, User revision }

// currentRevokeRevisions reads both counters now.
func currentRevokeRevisions() revokeRevisions {
	r := revokeRevisions{Machine: readRevision(machineRevisionPath())}
	if p, err := userRevisionPath(); err == nil {
		r.User = readRevision(p)
	}
	return r
}

// revisionsNow are the counters now, as an agent records them when it is
// made (NewAgentWith, again on a hot restart).
func revisionsNow() *revokeRevisions {
	r := currentRevokeRevisions()
	return &r
}

// rekeyDue reports whether a device was revoked since this process began:
// a counter differs from what it recorded. An agent that recorded none (not
// made by NewAgentWith) has nothing to compare and is never due.
func (a *Agent) rekeyDue() bool {
	return a.revokedAt != nil && currentRevokeRevisions().changedFrom(*a.revokedAt)
}

// changedFrom reports whether a revoke has happened since was: either
// counter differs. Higher after a revoke; lower only if a counter file was
// removed or reset, and Unreadable if one became unreadable (revision):
// each taken as a revoke too, never ignored.
func (r revokeRevisions) changedFrom(was revokeRevisions) bool {
	return r != was
}
