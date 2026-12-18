// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"reminal/internal/atomicfile"
	"reminal/internal/client"
	"reminal/internal/piext"
)

// An integration that is code of reminal's copied into the agent's own
// folder (pi's extension) stays as an older reminal wrote it when reminal is
// upgraded, so a fix in it would reach no one until they ran integrate
// again. reminal's start (`integrate --heal-plugins`: the daemon, started
// anew on every new binary however it came, a session, and `reminal
// upgrade` with the new binary) brings it up to date in place: only one
// set up (integrate --check: integrated, not current) for this reminal,
// and only a copy that is as a reminal shipped it. One the person changed
// is left as it is, and said once.

// healExtensions refreshes each such integration, and says what it did.
func healExtensions(home, exe string) []string {
	var said []string
	client.WithFileLock(extensionsHealLock, func() {
		left := extensionsLeft(home)
		changed := false
		for _, t := range agentTargets() {
			if t.refresh == nil {
				continue
			}
			st := checkIntegration(t, home, exe)
			if !st.Integrated {
				continue
			}
			res, digest := piext.Current, ""
			if !st.Current {
				var err error
				if res, digest, err = t.refresh(home, exe); err != nil {
					continue // tried again at the next start
				}
			}
			switch res {
			case piext.Refreshed:
				said = append(said, fmt.Sprintf("reminal brought its %s extension up to date: it takes effect the next time %s starts", t.Name, t.Name))
			case piext.Edited:
				if left[t.Bin] == digest {
					continue
				}
				left[t.Bin], changed = digest, true
				said = append(said, fmt.Sprintf("reminal left your %s extension in %s as it is: it was changed since reminal wrote it. `reminal integrate %s` replaces it with this version's", t.Name, filepath.Dir(st.Config), t.Bin))
				continue
			}
			if _, ok := left[t.Bin]; ok {
				delete(left, t.Bin)
				changed = true
			}
		}
		if changed {
			writeExtensionsLeft(home, left)
		}
	})
	return said
}

// extensionsHealLock keeps two starts (the daemon's and a session's) from
// refreshing at once.
const extensionsHealLock = "extensions-heal.lock"

// extensionsLeftFile is, by agent, the copy of its extension reminal left
// as the person changed it and has said so: said again only for another.
func extensionsLeftFile(home string) string {
	return filepath.Join(home, ".reminal", "extensions-left.json")
}

func extensionsLeft(home string) map[string]string {
	left := map[string]string{}
	if b, err := os.ReadFile(extensionsLeftFile(home)); err == nil {
		_ = json.Unmarshal(b, &left)
	}
	if left == nil {
		left = map[string]string{}
	}
	return left
}

func writeExtensionsLeft(home string, left map[string]string) {
	path := extensionsLeftFile(home)
	if len(left) == 0 {
		_ = os.Remove(path)
		return
	}
	b, err := json.Marshal(left)
	if err != nil || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	_ = atomicfile.Write(path, append(b, '\n'), 0o600)
}

// healAfterUpgrade runs the start's heal with the binary `reminal upgrade`
// just put at exe, so what it refreshes is the new version's (this process
// is still the old one), and says what it did. A daemon started anew onto
// the new binary runs the same; whichever is first does it.
func healAfterUpgrade(exe string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "integrate", "--heal-plugins").Output()
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			fmt.Println(line)
		}
	}
}
