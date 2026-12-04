// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// realPath is p with its links resolved, as resolveSpawnDir gives a folder.
func realPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestResolveSpawnDirExplicit(t *testing.T) {
	dir := t.TempDir()
	got, err := resolveSpawnDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != realPath(t, dir) {
		t.Fatalf("got %q, want %q", got, dir)
	}
}

func TestResolveSpawnDirResolvesUnderHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sub := filepath.Join(home, "project")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{"~/project", "project", "./project", "~/project/"} {
		got, err := resolveSpawnDir(in)
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if got != realPath(t, sub) {
			t.Fatalf("%q: got %q, want %q", in, got, sub)
		}
	}
	if got, err := resolveSpawnDir("~"); err != nil || got != realPath(t, home) {
		t.Fatalf("~: got %q, %v", got, err)
	}
}

func TestResolveSpawnDirRejectsMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-dir")
	_, err := resolveSpawnDir(missing)
	if err == nil || err.Error() != missing+": there's no folder there" {
		t.Fatalf("got %v, want it named and said plainly", err)
	}
}

func TestResolveSpawnDirRejectsFile(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "file")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := resolveSpawnDir(f)
	if err == nil || err.Error() != f+" is a file, not a folder" {
		t.Fatalf("got %v, want is-a-file", err)
	}
}

// A link is followed to what it names: the session starts in the folder
// itself, and a link to a file, or to nothing, is refused as that.
func TestResolveSpawnDirResolvesLinks(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	file := filepath.Join(base, "file")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]string{"to-dir": real, "to-file": file, "dangling": filepath.Join(base, "gone")} {
		if err := os.Symlink(to, filepath.Join(base, name)); err != nil {
			t.Skip("no symlinks here:", err)
		}
	}
	if got, err := resolveSpawnDir(filepath.Join(base, "to-dir")); err != nil || got != realPath(t, real) {
		t.Fatalf("a link to a folder: got %q, %v; want the folder itself %q", got, err, real)
	}
	if _, err := resolveSpawnDir(filepath.Join(base, "to-file")); err == nil || !strings.HasSuffix(err.Error(), " is a file, not a folder") {
		t.Fatalf("a link to a file: got %v", err)
	}
	if _, err := resolveSpawnDir(filepath.Join(base, "dangling")); err == nil || !strings.HasSuffix(err.Error(), ": there's no folder there") {
		t.Fatalf("a link to nothing: got %v", err)
	}
}

// A folder's name is only ever a path: shell characters in it are its name,
// never run, and control characters are refused.
func TestResolveSpawnDirTakesAPathNotAShellLine(t *testing.T) {
	base := t.TempDir()
	odd := filepath.Join(base, "a; touch pwned $(id) `id` | x & y")
	if err := os.Mkdir(odd, 0o755); err != nil {
		t.Skip("this filesystem refuses the name:", err)
	}
	if got, err := resolveSpawnDir(odd); err != nil || got != realPath(t, odd) {
		t.Fatalf("got %q, %v; want the folder by its name", got, err)
	}
	if _, err := os.Stat(filepath.Join(base, "pwned")); err == nil {
		t.Fatal("a shell ran the folder's name")
	}
	for _, bad := range []string{base + "/a\nb", base + "/a\x1b[2Jb", base + "/a\x00b"} {
		if _, err := resolveSpawnDir(bad); err == nil || !strings.Contains(err.Error(), "control characters") {
			t.Fatalf("%q: got %v, want control characters refused", bad, err)
		}
	}
}

func TestResolveSpawnDirEmptyInheritsOrHome(t *testing.T) {
	got, err := resolveSpawnDir("")
	if err != nil {
		t.Fatal(err)
	}
	wd, werr := os.Getwd()
	if werr == nil && wd != "/" {
		if got != "" {
			t.Fatalf("from a real directory, empty cwd should inherit (got %q)", got)
		}
		return
	}
	home, herr := os.UserHomeDir()
	if herr != nil {
		t.Skip("no home")
	}
	if got != home {
		t.Fatalf("from /, empty cwd should be home %q, got %q", home, got)
	}
}

// "~" and "~/x" are under the home folder; on Windows "~\x" is too, and
// elsewhere it is a name like any other.
func TestHomeRelative(t *testing.T) {
	win := filepath.Separator == '\\'
	for in, want := range map[string]struct {
		rest string
		ok   bool
	}{
		"~": {"", true}, "~/a/b": {"a/b", true}, "a": {"", false}, "~x": {"", false},
		`~\Documents`: {map[bool]string{true: "Documents"}[win], win},
	} {
		if rest, ok := homeRelative(in); rest != want.rest || ok != want.ok {
			t.Errorf("homeRelative(%q) = %q, %v; want %q, %v", in, rest, ok, want.rest, want.ok)
		}
	}
}
