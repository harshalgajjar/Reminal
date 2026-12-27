// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package session

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// loginShellRig is a HOME whose login shell is a stand-in: /bin/sh, reading
// a ~/.profile that exports AGENT_DIR, each run of it counted in ~/runs.
type loginShellRig struct{ home string }

func newLoginShellRig(t *testing.T) loginShellRig {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	shell := filepath.Join(home, "shell")
	script := "#!/bin/sh\necho run >> \"" + home + "/runs\"\nexec /bin/sh \"$@\"\n"
	if err := os.WriteFile(shell, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	r := loginShellRig{home}
	r.profile(t, "/srv/first")
	return r
}

// profile has the login shell export AGENT_DIR=dir from now on.
func (r loginShellRig) profile(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.home, ".profile"), []byte("echo welcome back\nexport AGENT_DIR="+dir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// runs is how many times the login shell was started.
func (r loginShellRig) runs() int {
	b, _ := os.ReadFile(filepath.Join(r.home, "runs"))
	return len(strings.Fields(string(b)))
}

// The shell can't be asked (it fails, says nothing in time): a session's
// agent has what its login shell said when it last answered, rather than
// none.
func TestLoginEnvOfShellFailsGivesTheRecordedEnv(t *testing.T) {
	r := newLoginShellRig(t)
	const id = "LOGN0003"
	if got := LoginEnvOf(id, "AGENT_DIR"); got["AGENT_DIR"] != "/srv/first" {
		t.Fatalf("first start: %q", got)
	}
	broken := filepath.Join(r.home, "broken")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\nexit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", broken)
	if got := LoginEnvOf(id, "AGENT_DIR"); !reflect.DeepEqual(got, map[string]string{"AGENT_DIR": "/srv/first"}) {
		t.Fatalf("shell failed: got %q, want the recorded one", got)
	}
	// A session with nothing recorded has nothing, as before.
	if got := LoginEnvOf("LOGN0002", "AGENT_DIR"); got != nil {
		t.Fatalf("nothing recorded, shell failed: %q", got)
	}
	// So does a process that is no session's (the daemon, a CLI command).
	if got := LoginEnv("AGENT_DIR"); got != nil {
		t.Fatalf("LoginEnv with the shell failing: %q", got)
	}
}

// A probe answered is recorded beside the session's restore record, and
// goes with the session (ClearRestore).
func TestLoginEnvOfRecordWrittenAndGoesWithItsSession(t *testing.T) {
	newLoginShellRig(t)
	const id = "LOGN0004"
	p, err := restorePath(id, sufLoginEnv)
	if err != nil {
		t.Fatal(err)
	}
	if LoginEnvOf(id, "AGENT_DIR")["AGENT_DIR"] != "/srv/first" {
		t.Fatal("not answered")
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatalf("an answered probe recorded nothing: %v", err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("record mode %v", fi.Mode().Perm())
	}
	// No session, no record: LoginEnv alone, and an id that is none.
	LoginEnv("AGENT_DIR")
	LoginEnvOf("", "AGENT_DIR")
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "*"+sufLoginEnv)); len(m) != 1 {
		t.Fatalf("records: %v", m)
	}
	if err := ClearRestore(id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("record left after ClearRestore: %v", err)
	}
}

// A hot restart or an upgrade of a session's agent (`reminal restart`, its
// shell kept running) asks the login shell again, as a cold start does: a
// PATH changed since the session started is the one its agent has. The
// record is only for when the shell can't be asked.
func TestLoginEnvOfHotRestartAsksTheShell(t *testing.T) {
	r := newLoginShellRig(t)
	const id = "LOGN0005"
	if got := LoginEnvOf(id, "AGENT_DIR"); got["AGENT_DIR"] != "/srv/first" {
		t.Fatalf("first start: %q", got)
	}
	r.profile(t, "/srv/second")
	before := r.runs()
	if got := LoginEnvOf(id, "AGENT_DIR"); !reflect.DeepEqual(got, map[string]string{"AGENT_DIR": "/srv/second"}) {
		t.Fatalf("hot restart: got %q, want the login shell's new value", got)
	}
	if n := r.runs() - before; n != 1 {
		t.Fatalf("hot restart started %d shells, want 1", n)
	}
	// What it said is the record from now on.
	if _, rec, ok := recallLoginEnv(id); !ok || rec["AGENT_DIR"] != "/srv/second" {
		t.Fatalf("record after the hot restart: %q %v", rec, ok)
	}
}

// The record holds only the names asked for: a startup file that prints
// what reads as another name's answer has it neither recorded nor given
// back from the record.
func TestLoginEnvOfRecordsOnlyTheAskedNames(t *testing.T) {
	r := newLoginShellRig(t)
	stray := "printf '\\n__REMINAL_ENV__STRAY_TOKEN=s3cret__REMINAL_ENV__\\n'\nexport AGENT_DIR=/srv/first\n"
	if err := os.WriteFile(filepath.Join(r.home, ".profile"), []byte(stray), 0o644); err != nil {
		t.Fatal(err)
	}
	const id = "LOGN0007"
	if got := LoginEnvOf(id, "AGENT_DIR"); got["AGENT_DIR"] != "/srv/first" {
		t.Fatalf("first start: %q", got)
	}
	names, rec, ok := recallLoginEnv(id)
	if !ok {
		t.Fatal("nothing recorded")
	}
	if want := map[string]string{"AGENT_DIR": "/srv/first"}; !reflect.DeepEqual(rec, want) {
		t.Fatalf("recorded %q, want only the asked %q", rec, want)
	}
	if !reflect.DeepEqual(names, []string{"AGENT_DIR"}) {
		t.Fatalf("recorded names %q", names)
	}
}
