// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package piext

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

const refreshExe = "/opt/reminal/reminal"

func refreshHome(t *testing.T) string {
	t.Helper()
	t.Setenv("PI_CODING_AGENT_DIR", "")
	return t.TempDir()
}

func writeIn(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func refreshed(t *testing.T, home string, want RefreshResult) string {
	t.Helper()
	got, digest, err := Refresh(home, refreshExe)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if got != want {
		t.Fatalf("refresh = %d, want %d", got, want)
	}
	return digest
}

// An install keeps, beside the reminal it names, what each file held.
func TestInstallRecordsWhatItWrote(t *testing.T) {
	home := refreshHome(t)
	if err := Install(home, refreshExe); err != nil {
		t.Fatal(err)
	}
	rec, ok := readRecord(Dir(home))
	if !ok || rec.Bin != refreshExe {
		t.Fatalf("bin.json = %+v", rec)
	}
	if len(rec.Files) != len(shipped) {
		t.Fatalf("recorded %d files, shipped %d", len(rec.Files), len(shipped))
	}
	for _, rel := range shipped {
		body, _ := os.ReadFile(filepath.Join(Dir(home), rel))
		if rec.Files[rel] != fileSum(body) {
			t.Errorf("%s recorded as %s, is %s", rel, rec.Files[rel], fileSum(body))
		}
	}
}

func TestRefreshNeverInstalls(t *testing.T) {
	home := refreshHome(t)
	refreshed(t, home, NotInstalled)
	if _, err := os.Stat(Dir(home)); !os.IsNotExist(err) {
		t.Error("refresh installed an extension that was not there")
	}
	// Somebody else's package in reminal's folder is not reminal's.
	if err := os.MkdirAll(Dir(home), 0o755); err != nil {
		t.Fatal(err)
	}
	writeIn(t, filepath.Join(Dir(home), "package.json"), `{"name":"someone-else"}`)
	refreshed(t, home, NotInstalled)
}

func TestRefreshBringsAnUnchangedOlderCopyUpToDate(t *testing.T) {
	home := refreshHome(t)
	if err := Install(home, refreshExe); err != nil {
		t.Fatal(err)
	}
	refreshed(t, home, Current)
	// An older reminal's install: index.ts as it shipped it, and recorded so.
	dir := Dir(home)
	older := "// an older build\n"
	writeIn(t, filepath.Join(dir, "index.ts"), older)
	rec, _ := readRecord(dir)
	rec.Files["index.ts"] = fileSum([]byte(older))
	pin, _ := json.Marshal(rec)
	writeIn(t, filepath.Join(dir, "bin.json"), string(pin))

	refreshed(t, home, Refreshed)
	if !UpToDate(home) {
		t.Error("refreshed, and still not this binary's")
	}
	if rec, _ := readRecord(dir); rec.Bin != refreshExe {
		t.Errorf("the refresh named %q, not the reminal it was set up for", rec.Bin)
	}
}

// Every install so far was made before installs recorded their files: the
// versions reminal shipped are what tells those from an edit.
func TestRefreshKnowsAnInstallFromBeforeTheRecord(t *testing.T) {
	home := refreshHome(t)
	if err := Install(home, refreshExe); err != nil {
		t.Fatal(err)
	}
	dir := Dir(home)
	older := "// a build of before\n"
	writeIn(t, filepath.Join(dir, "index.ts"), older)
	writeIn(t, filepath.Join(dir, "bin.json"), `{"bin":"`+refreshExe+`"}`)

	// Not a version reminal shipped: the person's.
	refreshed(t, home, Edited)
	if b, _ := os.ReadFile(filepath.Join(dir, "index.ts")); string(b) != older {
		t.Fatal("an edited copy was written over")
	}

	// One it shipped: brought up to date.
	saved := shippedBefore
	t.Cleanup(func() { shippedBefore = saved })
	shippedBefore = map[string]bool{"index.ts " + fileSum([]byte(older)): true}
	for _, rel := range shipped {
		if rel != "index.ts" {
			body, _ := files.ReadFile("extension/" + rel)
			shippedBefore[rel+" "+fileSum(body)] = true
		}
	}
	refreshed(t, home, Refreshed)
	if !UpToDate(home) {
		t.Error("an older shipped copy was not brought up to date")
	}
}

func TestRefreshLeavesEditsAndOtherReminals(t *testing.T) {
	home := refreshHome(t)
	dir := Dir(home)
	stale := func() {
		t.Helper()
		if err := Install(home, refreshExe); err != nil {
			t.Fatal(err)
		}
		rec, _ := readRecord(dir)
		rec.Files["mcp.ts"] = fileSum([]byte("// older\n"))
		pin, _ := json.Marshal(rec)
		writeIn(t, filepath.Join(dir, "bin.json"), string(pin))
		writeIn(t, filepath.Join(dir, "mcp.ts"), "// older\n")
	}

	// Edited: a file not as recorded.
	stale()
	writeIn(t, filepath.Join(dir, "index.ts"), "// mine\n")
	first := refreshed(t, home, Edited)
	if first == "" {
		t.Error("no digest for the edited copy")
	}
	if again := refreshed(t, home, Edited); again != first {
		t.Error("the same copy gave another digest, so it would be said again")
	}
	writeIn(t, filepath.Join(dir, "index.ts"), "// mine, changed again\n")
	if other := refreshed(t, home, Edited); other == first {
		t.Error("another edit gave the same digest")
	}

	// A file the person added.
	stale()
	writeIn(t, filepath.Join(dir, "extra.ts"), "export {};\n")
	refreshed(t, home, Edited)

	// A recorded file the person took away.
	stale()
	if err := os.Remove(filepath.Join(dir, "inbox.ts")); err != nil {
		t.Fatal(err)
	}
	refreshed(t, home, Edited)

	// Set up for another reminal: its own to keep up to date.
	stale()
	rec, _ := readRecord(dir)
	rec.Bin = "/somewhere/else/reminal"
	pin, _ := json.Marshal(rec)
	writeIn(t, filepath.Join(dir, "bin.json"), string(pin))
	refreshed(t, home, OtherReminal)
	if b, _ := os.ReadFile(filepath.Join(dir, "mcp.ts")); string(b) != "// older\n" {
		t.Error("another reminal's extension was written over")
	}
}

// A link in reminal's place (a person's own checkout of the extension) is
// never followed and written over.
func TestRefreshLeavesALinkedExtension(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	home := refreshHome(t)
	checkout := filepath.Join(t.TempDir(), "checkout")
	if err := os.MkdirAll(filepath.Dir(Dir(home)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	writeIn(t, filepath.Join(checkout, "package.json"), `{"name":"reminal-pi"}`)
	writeIn(t, filepath.Join(checkout, "bin.json"), `{"bin":"`+refreshExe+`"}`)
	if err := os.Symlink(checkout, Dir(home)); err != nil {
		t.Fatal(err)
	}
	refreshed(t, home, NotInstalled)
	if b, _ := os.ReadFile(filepath.Join(checkout, "package.json")); !strings.Contains(string(b), `"reminal-pi"`) || len(b) > 40 {
		t.Error("the linked checkout was written over")
	}
}

func TestShippedBeforeIsWellFormed(t *testing.T) {
	line := regexp.MustCompile(`^[a-z/]+\.(ts|json) [0-9a-f]{64}$`)
	for k := range shippedBefore {
		if !line.MatchString(k) {
			t.Errorf("shippedBefore entry %q is not \"<path> <sha256>\"", k)
		}
	}
}
