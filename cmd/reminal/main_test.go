// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"os"
	"testing"
	"time"

	"reminal/internal/client"
	"reminal/internal/session"
)

// TestMain isolates every test here from the sessions of the machine it runs
// on: run in a person's or an agent's terminal, a test of "outside a
// session" found that real session by the process tree and posted a real
// secret request to it. A scratch home and control-socket folder, and
// reaching the real ones panics (client.IsolateForTests).
func TestMain(m *testing.M) {
	_, done := client.IsolateForTests()
	code := m.Run()
	done()
	os.Exit(code)
}

// isolateHome points the test's home at a temp folder: HOME, and
// USERPROFILE, which is what os.UserHomeDir reads on Windows.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

// writeRec persists a live (PID == us, so pidAlive) session record into the
// test's isolated HOME so resolveActive can read it back.
func writeRec(t *testing.T, a session.Active) {
	t.Helper()
	a.PID = os.Getpid()
	if a.StartedAt.IsZero() {
		a.StartedAt = time.Now()
	}
	if a.Kind == "" {
		a.Kind = session.KindShell
	}
	if err := session.WriteActive(a); err != nil {
		t.Fatalf("WriteActive(%s): %v", a.ID, err)
	}
}

func TestResolveActivePrecedence(t *testing.T) {
	isolateHome(t)
	t.Setenv("REMINAL_SESSION", "")

	writeRec(t, session.Active{ID: "ABCD1234", PIN: "1", Name: "deploy", Cwd: "/home/u/web"})
	writeRec(t, session.Active{ID: "ABCE9999", PIN: "2", Name: "build", Cwd: "/home/u/api"})
	writeRec(t, session.Active{ID: "ZZZZ0000", PIN: "3", Cwd: "/tmp/scratch"}) // unnamed

	cases := []struct {
		name    string
		arg     string
		wantID  string
		wantErr bool
	}{
		{"exact id keeps working", "ABCD1234", "ABCD1234", false},
		{"exact id case-insensitive", "abcd1234", "ABCD1234", false},
		{"exact name", "deploy", "ABCD1234", false},
		{"exact name case-insensitive", "BUILD", "ABCE9999", false},
		{"unique id prefix", "ABCD", "ABCD1234", false},
		{"ambiguous id prefix errors", "ABC", "", true},
		{"substring of cwd", "scratch", "ZZZZ0000", false},
		{"substring of name", "epl", "ABCD1234", false},
		{"no match errors", "nonexistent", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveActive(tc.arg)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got session %s", tc.arg, got.ID)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveActive(%q): %v", tc.arg, err)
			}
			if got.ID != tc.wantID {
				t.Fatalf("resolveActive(%q) = %s, want %s", tc.arg, got.ID, tc.wantID)
			}
		})
	}
}

func TestResolveActiveByPortStillWorks(t *testing.T) {
	isolateHome(t)
	t.Setenv("REMINAL_SESSION", "")
	writeRec(t, session.Active{ID: "PORT1111", PIN: "1", Kind: session.KindPort, Port: 8080})

	got, err := resolveActive("8080")
	if err != nil {
		t.Fatalf("resolveActive(8080): %v", err)
	}
	if got.ID != "PORT1111" {
		t.Fatalf("got %s, want PORT1111", got.ID)
	}
}

// Empty-arg resolve (connections / notify / send) must prefer REMINAL_SESSION
// over the oldest-on-disk record — otherwise a shell inside session B reports
// viewers for session A when both are running.
func TestResolveActivePrefersEnvSession(t *testing.T) {
	isolateHome(t)
	writeRec(t, session.Active{ID: "AAAA1111", PIN: "1"})
	writeRec(t, session.Active{ID: "BBBB2222", PIN: "2"})

	t.Setenv("REMINAL_SESSION", "BBBB2222")
	got, err := resolveActive("")
	if err != nil {
		t.Fatalf("resolveActive(\"\"): %v", err)
	}
	if got.ID != "BBBB2222" {
		t.Fatalf("got %s, want BBBB2222 (REMINAL_SESSION)", got.ID)
	}

	// Without the env hint, multiple live sessions must not silently pick one.
	t.Setenv("REMINAL_SESSION", "")
	_, err = resolveActive("")
	if err == nil {
		t.Fatal("expected ambiguity error with multiple sessions and no env")
	}
}

func TestParseDuration(t *testing.T) {
	ok := map[string]time.Duration{
		"30m":   30 * time.Minute,
		"12h":   12 * time.Hour,
		"1d":    24 * time.Hour,
		"2w":    14 * 24 * time.Hour,
		"1h30m": 90 * time.Minute,
		"90s":   90 * time.Second,
	}
	for in, want := range ok {
		got, err := parseDuration(in)
		if err != nil {
			t.Errorf("parseDuration(%q) errored: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("parseDuration(%q) = %v, want %v", in, got, want)
		}
	}
	for _, bad := range []string{"", "abc", "1y", "-3h", "d", "1.5d"} {
		if _, err := parseDuration(bad); err == nil {
			t.Errorf("parseDuration(%q) should have errored", bad)
		}
	}
}

func TestHumanShort(t *testing.T) {
	cases := map[time.Duration]string{
		30 * time.Second: "30s",
		5 * time.Minute:  "5m",
		3 * time.Hour:    "3h",
		50 * time.Hour:   "2d",
	}
	for d, want := range cases {
		if got := humanShort(d); got != want {
			t.Errorf("humanShort(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestAbbrevHome(t *testing.T) {
	home := isolateHome(t)
	if got := abbrevHome(home); got != "~" {
		t.Errorf("abbrevHome(home) = %q, want ~", got)
	}
	sep := string(os.PathSeparator)
	if got := abbrevHome(home + sep + "project"); got != "~"+sep+"project" {
		t.Errorf("abbrevHome(home/project) = %q, want ~%sproject", got, sep)
	}
	if got := abbrevHome("/etc/hosts"); got != "/etc/hosts" {
		t.Errorf("abbrevHome(/etc/hosts) = %q, want unchanged", got)
	}
}
