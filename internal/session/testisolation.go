// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package session

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A test binary run in a reminal session (a person's terminal, an agent's)
// must never reach that session: Enclosing walks up the process tree, and
// with the person's own home it finds their real session there, so a test
// of "outside a session" posted a real secret request to a real viewer.
//
// realRecords is the folder of the real sessions' records, ~/.reminal of the
// home the test binary started with. It is set only by IsolateForTests, from
// a test binary's TestMain; in every real run it is "" and nothing here
// changes what reminal does.
var realRecords string

// IsolateForTests is for a test binary's TestMain, before m.Run. It points
// HOME (USERPROFILE on Windows) at a scratch folder and drops the
// REMINAL_SESSION it may have inherited, so Enclosing and every session
// lookup see only what the tests write there; and from then on reading
// session records in the real home panics (RefuseRealSessions), whatever a
// test later sets HOME to. It panics too if this process still finds itself
// in a session. done removes the scratch folder.
func IsolateForTests() (home string, done func()) {
	if real, err := os.UserHomeDir(); err == nil && real != "" {
		realRecords = filepath.Join(real, ".reminal")
	}
	dir, err := os.MkdirTemp("", "reminal-test-home-*")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", dir)
	os.Setenv("USERPROFILE", dir)
	os.Setenv("REMINAL_KEYSTORE", "file")
	os.Unsetenv("REMINAL_SESSION")
	if id := Enclosing(); id != "" {
		panic("test isolation: this test binary still finds itself in session " + id)
	}
	return dir, func() { os.RemoveAll(dir) }
}

// RefuseRealSessions panics when path is in the real home's ~/.reminal
// while this is a test binary isolated by IsolateForTests: a test reading
// or dialling there would reach a real person's session.
func RefuseRealSessions(path string) {
	if realRecords != "" && PathWithin(path, realRecords) {
		panic(fmt.Sprintf("test isolation: a test reached the real sessions' folder (%s)", path))
	}
}

// PathWithin says whether path is dir or inside it.
func PathWithin(path, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
