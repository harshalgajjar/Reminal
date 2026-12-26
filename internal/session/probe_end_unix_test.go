// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build linux || darwin

package session

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A probe of an interactive login shell runs its startup files, and one of
// them may take a lock it lets go of only from an EXIT trap (a version
// manager's rehash: a script of its own, under the shell). The shell itself
// ignores the ask to end (an interactive one does), but the probe's timeout
// asks its whole session first, so the script lets go of its lock; killed
// outright, the lock stayed and every new shell waited on it.
func TestATimedOutProbeLetsGoOfAStartupFilesLock(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	shells := map[string]string{"bash": bash}
	if zsh, err := exec.LookPath("zsh"); err == nil {
		shells["zsh"] = zsh
	}
	const takeLock = "set -C\n: > \"$LOCK\" || exit 3\ntrap 'rm -f \"$LOCK\"' EXIT\n: > \"$LOCK.taken\"\nsleep 30\n"
	for name, shell := range shells {
		t.Run(name, func(t *testing.T) {
			d := t.TempDir()
			lock := filepath.Join(d, "lock")
			rehash := filepath.Join(d, "rehash")
			start := filepath.Join(d, ".bash_profile")
			if name == "zsh" {
				start = filepath.Join(d, ".zshrc")
			}
			for p, body := range map[string]string{rehash: takeLock, start: bash + " " + rehash + "\n"} {
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			cmd := ProbeCommand(ctx, shell, "-i", "-l", "-c", "true")
			cmd.Env = ProbeEnv(append(os.Environ(), "HOME="+d, "ZDOTDIR="+d, "LOCK="+lock))
			if _, err := RunProbe(cmd, true); err == nil {
				t.Fatal("a timed-out probe reads as a success")
			}
			// The rehash did take the lock (the startup file ran)...
			if _, err := os.Stat(lock + ".taken"); err != nil {
				t.Fatalf("the startup file never took its lock: %v", err)
			}
			// ...and let it go on the timeout's ask.
			end := time.Now().Add(2 * time.Second)
			for {
				if _, err := os.Stat(lock); errors.Is(err, os.ErrNotExist) {
					return
				}
				if time.Now().After(end) {
					t.Fatalf("%s: the startup file's lock is left after the probe timed out", name)
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}
