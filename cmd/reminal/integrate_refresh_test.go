// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"reminal/internal/piext"
)

// refreshHome is an isolated home with this test's reminal as the one that
// runs `integrate --heal-plugins` (what the daemon and a session run as
// they start, and `reminal upgrade` runs with the new binary).
func refreshHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	oldExe := integrateExe
	t.Cleanup(func() { integrateExe = oldExe })
	integrateExe = func() (string, error) { return healExe, nil }
	return home
}

// healAtStart runs the heal as reminal's start does, and returns what it said.
func healAtStart(t *testing.T) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	runErr := runIntegrate([]string{"--heal-plugins"})
	os.Stdout = old
	_ = w.Close()
	out, _ := io.ReadAll(r)
	if runErr != nil {
		t.Fatal(runErr)
	}
	return string(out)
}

// installOlderPi puts in place what an older reminal installed: this
// binary's extension with index.ts as that reminal shipped it, and bin.json
// naming this reminal and what that install wrote.
func installOlderPi(t *testing.T, home string) {
	t.Helper()
	if err := piext.Install(home, healExe); err != nil {
		t.Fatal(err)
	}
	dir := piext.Dir(home)
	if err := os.WriteFile(filepath.Join(dir, "index.ts"), []byte("// the extension as an older reminal shipped it\nexport default () => {};\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wrote := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == "bin.json" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		wrote[e.Name()] = hex.EncodeToString(sum[:])
	}
	pin, _ := json.Marshal(map[string]any{"bin": healExe, "files": wrote})
	if err := os.WriteFile(filepath.Join(dir, "bin.json"), append(pin, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if piext.UpToDate(home) {
		t.Fatal("the older copy is already this binary's")
	}
}

// A fix to pi's extension reaches the people who have it: reminal's start
// (the daemon's, re-run onto every new binary, and `reminal upgrade`'s run
// of the new one) writes this binary's extension over an older copy that
// reminal wrote and nobody changed.
func TestAnUpgradeRefreshesAnOlderPiExtension(t *testing.T) {
	home := refreshHome(t)
	installOlderPi(t, home)
	said := healAtStart(t)
	if !piext.UpToDate(home) {
		t.Fatal("after reminal's start, the older pi extension is still in place")
	}
	if !strings.Contains(said, "pi extension") {
		t.Errorf("the refresh was not said: %q", said)
	}
	// The same reminal still: bin.json names it.
	pin, _ := os.ReadFile(filepath.Join(piext.Dir(home), "bin.json"))
	var p struct{ Bin string }
	if json.Unmarshal(pin, &p) != nil || p.Bin != healExe {
		t.Errorf("bin.json after the refresh = %s, want it naming %s", pin, healExe)
	}
	// And a start after it has nothing to do, and says nothing.
	if again := healAtStart(t); strings.Contains(again, "pi extension") {
		t.Errorf("a second start said %q", again)
	}
}

// Only what the person set up is refreshed: a start never installs an
// integration that is not there.
func TestAnUpgradeInstallsNoIntegrationThatIsNotThere(t *testing.T) {
	home := refreshHome(t)
	healAtStart(t)
	if _, err := os.Stat(piext.Dir(home)); !os.IsNotExist(err) {
		t.Errorf("pi's extension was installed by reminal's start (stat: %v)", err)
	}
	for _, tg := range agentTargets() {
		if tg.plugin != nil {
			if _, err := os.Stat(filepath.Join(home, tg.plugin.path)); !os.IsNotExist(err) {
				t.Errorf("%s's plugin was written by reminal's start", tg.Name)
			}
		}
		if tg.file != "" {
			if _, err := os.Stat(filepath.Join(home, tg.file)); !os.IsNotExist(err) {
				t.Errorf("%s's config was written by reminal's start", tg.Name)
			}
		}
	}
	// Nor is one another reminal set up refreshed: it is that reminal's.
	installOlderPi(t, home)
	pin := filepath.Join(piext.Dir(home), "bin.json")
	raw, _ := os.ReadFile(pin)
	other := bytes.Replace(raw, []byte(healExe), []byte("/opt/another/reminal"), 1)
	if err := os.WriteFile(pin, other, 0o644); err != nil {
		t.Fatal(err)
	}
	healAtStart(t)
	if piext.UpToDate(home) {
		t.Error("an extension set up for another reminal was written over")
	}
}

// A copy the person changed is theirs: left as it is, and said once.
func TestAnUpgradeLeavesAnEditedPiExtension(t *testing.T) {
	home := refreshHome(t)
	installOlderPi(t, home)
	index := filepath.Join(piext.Dir(home), "index.ts")
	edited := []byte("// the person's own change\nexport default () => {};\n")
	if err := os.WriteFile(index, edited, 0o644); err != nil {
		t.Fatal(err)
	}
	said := healAtStart(t)
	if got, _ := os.ReadFile(index); !bytes.Equal(got, edited) {
		t.Fatal("reminal's start wrote over an extension the person changed")
	}
	if !strings.Contains(said, "pi extension") {
		t.Errorf("leaving it was not said: %q", said)
	}
	if again := healAtStart(t); strings.Contains(again, "pi extension") {
		t.Errorf("leaving it was said again at the next start: %q", again)
	}
	if got, _ := os.ReadFile(index); !bytes.Equal(got, edited) {
		t.Fatal("the next start wrote over it")
	}
}

// `reminal upgrade` runs the heal with the binary it just put in place (the
// new version's extension, not this process's), and passes on what it said.
func TestHealAfterUpgradeRunsTheNewBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stands a shell script in for reminal")
	}
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	exe := filepath.Join(dir, "reminal")
	script := "#!/bin/sh\necho \"$@\" > '" + args + "'\necho 'reminal brought its pi extension up to date'\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	healAfterUpgrade(exe)
	os.Stdout = old
	_ = w.Close()
	out, _ := io.ReadAll(r)
	if got, _ := os.ReadFile(args); strings.TrimSpace(string(got)) != "integrate --heal-plugins" {
		t.Errorf("the new binary was run with %q, want integrate --heal-plugins", got)
	}
	if !strings.Contains(string(out), "pi extension up to date") {
		t.Errorf("what it said was not passed on: %q", out)
	}
}
