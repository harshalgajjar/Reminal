// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build linux || darwin

package procgroup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// lockScript takes lock as a version manager's rehash does (noclobber: only
// one may hold it), lets it go only from its EXIT trap, then outlasts any
// timeout.
const lockScript = `set -C
: > "$LOCK" || exit 3
trap 'rm -f "$LOCK"' EXIT
: > "$LOCK.taken"
sleep 30
`

// The grace a cancelled group is given after the ask (termGrace), and Wait's
// limit (waitDelay), as the tests hold them to: written out, so the tests
// build and run against code without them too.
const (
	grace    = 1500 * time.Millisecond
	waitDone = 2 * time.Second
)

// shellsHere are the shells to run the scripts with, those installed.
func shellsHere(t *testing.T) []string {
	t.Helper()
	var got []string
	for _, s := range []string{"sh", "bash", "zsh"} {
		if p, err := exec.LookPath(s); err == nil {
			got = append(got, p)
		}
	}
	if len(got) == 0 {
		t.Skip("no shell")
	}
	return got
}

// runBounded runs shell with script under bound, cancelled after wait; how
// long Wait took from the cancel, and what it said.
func runBounded(t *testing.T, bound func(*exec.Cmd), wait time.Duration, env []string, shell, script string) (time.Duration, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, "-c", script)
	cmd.Env = append(os.Environ(), env...)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	bound(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	deadline, _ := ctx.Deadline()
	return time.Since(deadline), err
}

// gone waits up to within for pid to be no running process (a zombie
// counts as gone: it runs nothing); whether it went.
func gone(pid int, within time.Duration) bool {
	end := time.Now().Add(within)
	for {
		if unix.Kill(pid, 0) != nil || zombie(pid) {
			return true
		}
		if time.Now().After(end) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// zombie says pid has exited and waits to be reaped (Linux: its stat's
// state); false where that can't be read.
func zombie(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	return i >= 0 && i+2 < len(s) && s[i+2] == 'Z'
}

// A cancelled child's group is asked to end before it is killed, so what
// runs on its way out does: a lock taken with an EXIT trap to let it go is
// gone once the timeout has ended it. Killed outright, the lock stayed, and
// every shell after it waited on it.
//
// The lock is a bash script's, as a version manager's rehash is: bash runs
// its EXIT trap when a signal ends it, where dash and zsh run theirs only on
// an exit of their own (they would need TERM trapped as well). Run from each
// shell here.
func TestCancelLetsTheGroupLetGoOfItsLock(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	for _, shell := range shellsHere(t) {
		for name, bound := range map[string]func(*exec.Cmd){"Bound": Bound, "BoundSession": BoundSession} {
			t.Run(filepath.Base(shell)+"/"+name, func(t *testing.T) {
				lock := filepath.Join(t.TempDir(), "lock")
				d := t.TempDir()
				script := filepath.Join(d, "rc")
				if err := os.WriteFile(script, []byte(lockScript), 0o600); err != nil {
					t.Fatal(err)
				}
				// The lock is taken by a script the shell runs, as a startup
				// file runs a rehash: a child in the shell's group.
				_, err := runBounded(t, bound, 300*time.Millisecond, []string{"LOCK=" + lock},
					shell, bash+" "+script+"; true")
				if err == nil {
					t.Fatal("a timed-out run reads as a success")
				}
				if _, err := os.Stat(lock + ".taken"); err != nil {
					t.Fatalf("the script never took its lock: %v", err)
				}
				end := time.Now().Add(grace)
				for {
					if _, err := os.Stat(lock); errors.Is(err, os.ErrNotExist) {
						return
					}
					if time.Now().After(end) {
						t.Fatalf("%s: the lock is left after the timeout", shell)
					}
					time.Sleep(20 * time.Millisecond)
				}
			})
		}
	}
}

// One that ignores the ask is still ended, all of it: killed grace after the
// cancel, and Wait back within waitDone of it.
func TestCancelKillsAGroupThatIgnoresTerm(t *testing.T) {
	for name, bound := range map[string]func(*exec.Cmd){"Bound": Bound, "BoundSession": BoundSession} {
		t.Run(name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "pid")
			// The sleep inherits the ignored TERM: a grandchild that will
			// not go when asked.
			script := `trap '' TERM; sleep 30 & echo $! > "$PIDFILE"; wait $!`
			const margin = time.Second
			took, err := runBounded(t, bound, 300*time.Millisecond, []string{"PIDFILE=" + pidFile}, "/bin/sh", script)
			if err == nil {
				t.Fatal("a timed-out run reads as a success")
			}
			if took > waitDone+margin {
				t.Fatalf("Wait took %v after the cancel, want within %v", took, waitDone+margin)
			}
			b, rerr := os.ReadFile(pidFile)
			pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			if rerr != nil || pid <= 0 {
				t.Fatalf("no pid written: %q %v", b, rerr)
			}
			if !gone(pid, grace+margin-took) {
				t.Fatalf("the grandchild that ignored TERM (%d) still runs", pid)
			}
		})
	}
}

// A timeout reads as one whatever the child does when asked to end: one that
// exits 0 on the ask is still the context's error, never a success.
func TestCancelStillReadsAsATimeout(t *testing.T) {
	for name, bound := range map[string]func(*exec.Cmd){"Bound": Bound, "BoundSession": BoundSession} {
		t.Run(name, func(t *testing.T) {
			for _, script := range []string{
				`sleep 30`,
				`trap 'exit 0' TERM; sleep 30 & wait`,
			} {
				_, err := runBounded(t, bound, 300*time.Millisecond, nil, "/bin/sh", script)
				if err == nil {
					t.Fatalf("%q: a timed-out run reads as a success", script)
				}
				if strings.Contains(script, "exit 0") && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("%q: %v, want the deadline", script, err)
				}
			}
		})
	}
}
