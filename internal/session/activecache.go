// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package session

import (
	"maps"
	"os"
	"sync"
	"time"
)

// activeSettle is how long after its last change a record's stamp is
// trusted to name its contents. A file system that keeps modification times
// to the second (HFS+, ext3, FAT) gives two writes of the same size inside
// one second the same stamp; a record changed that recently is read again
// on every scan, never served from activeRecs.
const activeSettle = 2 * time.Second

// activeRecs keeps the records ReadAllActive last opened, by folder, each
// with the size and modification time of the file it was read from. A
// directory reply lists every session on the machine, and a viewer asks for
// one every second; reading and opening every record each time was most of
// an idle daemon's work. A record is read again as soon as its file
// changes (size or time), and leaves the cache with its file.
var activeRecs struct {
	sync.Mutex
	dirs map[string]map[string]activeRec
}

type activeRec struct {
	size int64
	mod  time.Time
	a    Active
}

// readActiveListed is readActiveOpened for a record found in a folder's
// listing (ent), served from activeRecs while its file is the one read
// before. seen collects what this scan keeps for the next.
func readActiveListed(dir, full string, ent os.DirEntry, now time.Time, seen map[string]activeRec) (*Active, error) {
	fi, err := ent.Info()
	if err != nil || !fi.Mode().IsRegular() {
		// Gone, or not a plain file: as readActiveOpened finds it.
		return readActiveOpened(full)
	}
	activeRecs.Lock()
	r, ok := activeRecs.dirs[dir][full]
	activeRecs.Unlock()
	if ok && r.size == fi.Size() && r.mod.Equal(fi.ModTime()) {
		seen[full] = r
		a := r.a.clone()
		return &a, nil
	}
	a, err := openActive(full)
	if err != nil {
		return nil, err
	}
	// Kept only when settled (activeSettle), and only with its PIN opened:
	// a record whose PIN could not be opened now (its key locked) may open
	// later, with its file unchanged; and a port has none to open.
	if a.PIN != "" && fi.ModTime().Before(now.Add(-activeSettle)) {
		seen[full] = activeRec{size: fi.Size(), mod: fi.ModTime(), a: a.clone()}
	}
	return a, nil
}

// keepActiveRecs makes seen what activeRecs holds for dir: a record whose
// file this scan did not find is dropped.
func keepActiveRecs(dir string, seen map[string]activeRec) {
	activeRecs.Lock()
	defer activeRecs.Unlock()
	if activeRecs.dirs == nil {
		activeRecs.dirs = map[string]map[string]activeRec{}
	}
	if len(seen) == 0 {
		delete(activeRecs.dirs, dir)
		return
	}
	activeRecs.dirs[dir] = seen
}

// clone is a copy of a that shares nothing a caller could change with it.
func (a Active) clone() Active {
	a.Other = maps.Clone(a.Other)
	if a.Scheduled != nil {
		s := *a.Scheduled
		a.Scheduled = &s
	}
	a.PinSealed = nil
	return a
}

// openActive opens a record activeRecs does not hold (a test counts them).
var openActive = readActiveOpened
