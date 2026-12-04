// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reminal/internal/protocol"
)

func TestSplitTyped(t *testing.T) {
	for in, want := range map[string][2]string{
		"": {"~", ""}, "~": {"~", ""}, "~/": {"~/", ""}, "~/Desk": {"~/", "Desk"}, "~/Desktop/": {"~/Desktop/", ""},
		"~/Desktop/Jo": {"~/Desktop/", "Jo"}, "proj": {"~", "proj"}, "/": {"/", ""}, "/us": {"/", "us"}, "/usr/lo": {"/usr/", "lo"},
	} {
		if d, p := splitTyped(in); d != want[0] || p != want[1] {
			t.Errorf("splitTyped(%q) = %q, %q; want %q, %q", in, d, p, want[0], want[1])
		}
	}
}

// mkTree makes, under root, the folders and files named (a name ending "/"
// is a folder).
func mkTree(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, n := range names {
		p := filepath.Join(root, strings.TrimSuffix(n, "/"))
		var err error
		if strings.HasSuffix(n, "/") {
			err = os.MkdirAll(p, 0o755)
		} else {
			err = os.WriteFile(p, nil, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// The folders a typed path could go on to: in the folder typed so far, by
// the start of their names (any case), folders and links to folders only,
// hidden ones only when asked for with ".".
func TestSuggestFoldersOffersTheFoldersTheTypedPathCouldGoOnTo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	mkTree(t, home, "Desktop/JobSearch/", "Desktop/Jobs/", "Desktop/notes.txt", "Documents/", "desk-file", ".config/", "Downloads/")
	if err := os.Symlink(filepath.Join(home, "Documents"), filepath.Join(home, "DocLink")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if err := os.Symlink(filepath.Join(home, "desk-file"), filepath.Join(home, "DeskFileLink")); err != nil {
		t.Fatal(err)
	}
	for typed, want := range map[string]string{
		"~/":           "Desktop DocLink Documents Downloads",
		"~":            "Desktop DocLink Documents Downloads",
		"":             "Desktop DocLink Documents Downloads",
		"~/d":          "Desktop DocLink Documents Downloads",
		"~/Desk":       "Desktop",
		"~/Desktop/":   "Jobs JobSearch",
		"~/Desktop/jo": "Jobs JobSearch",
		"Desktop/Job":  "Jobs JobSearch",
		"~/.":          ".config",
		"~/zz":         "",
	} {
		got, err := suggestFolders(typed, time.Now)
		if err != nil || strings.Join(got.Folders, " ") != want || got.More {
			t.Errorf("%q: %q more=%v (%v); want %q", typed, got.Folders, got.More, err, want)
		}
	}
	// The folder typed so far would not do: why, in words.
	for typed, want := range map[string]string{
		"~/Nope/x":             "~/Nope/: there's no folder there",
		"~/Desktop/notes.txt/": "~/Desktop/notes.txt/ is a file, not a folder",
	} {
		if _, err := suggestFolders(typed, time.Now); err == nil || err.Error() != want {
			t.Errorf("%q: %v; want %q", typed, err, want)
		}
	}
}

// A folder of 100,000 names is read only as far as its first matches: the
// cap, said as more, well inside the time; a prefix none match reads it all,
// still inside the time. And a read that runs out of time says more.
func TestSuggestFoldersInAFolderOf100kNames(t *testing.T) {
	big := t.TempDir()
	for i := range 100_000 {
		if err := os.WriteFile(filepath.Join(big, fmt.Sprintf("f%06d", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 80 {
		if err := os.Mkdir(filepath.Join(big, fmt.Sprintf("d%03d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	got, err := suggestFolders(big+"/", time.Now)
	if err != nil || len(got.Folders) != folderSuggestMax || !got.More {
		t.Fatalf("all of it: %d folders more=%v (%v); want %d and more", len(got.Folders), got.More, err, folderSuggestMax)
	}
	for _, f := range got.Folders {
		if !strings.HasPrefix(f, "d") {
			t.Fatalf("a file offered: %q", f)
		}
	}
	got, err = suggestFolders(big+"/d07", time.Now)
	if err != nil || strings.Join(got.Folders, " ") != "d070 d071 d072 d073 d074 d075 d076 d077 d078 d079" || got.More {
		t.Fatalf("d07: %q more=%v (%v)", got.Folders, got.More, err)
	}
	got, err = suggestFolders(big+"/zz", time.Now)
	if err != nil || len(got.Folders) != 0 || got.More {
		t.Fatalf("none match: %q more=%v (%v)", got.Folders, got.More, err)
	}
	if took := time.Since(start); took > 3*folderSuggestTime {
		t.Fatalf("three asks of a folder of 100k names took %v", took)
	}
	// A clock that runs out at once: what was read, and more.
	tick := time.Now()
	slow := func() time.Time { tick = tick.Add(2 * folderSuggestTime); return tick }
	if got, err := suggestFolders(big+"/", slow); err != nil || !got.More || len(got.Folders) >= folderSuggestMax {
		t.Fatalf("out of time: %d folders more=%v (%v); want fewer and more", len(got.Folders), got.More, err)
	}
}

// Asked only of the machine channel, never of a session (whose PIN guests
// have its shell, not the machine's other folders).
func TestFolderSuggestionsAreTheMachineChannelsOnly(t *testing.T) {
	if (&Agent{}).servesOnThisChannel(protocol.TypeDirFolders) {
		t.Fatal("a session answers folder suggestions")
	}
	if !(&Agent{machine: true}).servesOnThisChannel(protocol.TypeDirFolders) {
		t.Fatal("the machine channel does not answer folder suggestions")
	}
}
