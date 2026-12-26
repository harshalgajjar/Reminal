// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package helper

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// A setup folder's name is never a path.
func TestSetupSubNames(t *testing.T) {
	for sub, ok := range map[string]bool{
		"0123456789abcdef0123456789abcdef":  true,
		"pending-S-1-5-21-111-222-333-1001": true,
		"":                                  false,
		".":                                 false,
		"..":                                false,
		`a\b`:                               false,
		"a/b":                               false,
		`..\x`:                              false,
		"C:":                                false,
		"a b":                               false,
	} {
		if err := validSetupSub(sub); (err == nil) != ok {
			t.Errorf("%q: %v, want ok=%v", sub, err, ok)
		}
	}
}

// The elevated step writes the person's files only directly in a setup
// folder: a folder of theirs (here, a temp folder), anything climbing out of
// the setup folders, or a name that is not one, is refused and nothing is
// made.
func TestWriteUserFileOnlyInASetupFolder(t *testing.T) {
	_, root, err := setupRoot()
	if err != nil {
		t.Fatal(err)
	}
	sid := currentSID(t)
	for _, p := range []string{
		filepath.Join(t.TempDir(), "code"),
		filepath.Join(root, "code"),
		filepath.Join(root, "..", "x", "code"),
		root + `\a b\code`,
		filepath.Join(root, "0123456789abcdef0123456789abcdef", "sub", "code"),
	} {
		if err := WriteUserFile(p, sid, []byte("x")); err == nil {
			_ = os.Remove(p)
			t.Errorf("%s: written", p)
		}
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s: made", p)
		}
	}
}

// A folder the person made, or a link, is never taken for a setup folder.
func TestSetupFolderChecksRefuseTheUsersFolders(t *testing.T) {
	mine := t.TempDir()
	sub := filepath.Join(mine, "0123456789abcdef0123456789abcdef")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkSetupDirs(mine, sub); err == nil {
		t.Fatal("a folder of the person's passed as a setup folder")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(sub, link); err != nil {
		t.Logf("no link made (%v): that check is skipped", err)
		return
	}
	if err := checkSetupDirs(link, link); err == nil {
		t.Fatal("a link passed as a setup folder")
	}
}

// Elevated: a setup folder is an administrator's, the file left in it is
// the person's to read and delete, and the folder found by FindSetupDir is
// the one made.
func TestSetupDirElevated(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("needs an elevated process")
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	sub := hex.EncodeToString(b)
	dir, err := SetupDir(sub)
	if err != nil {
		t.Fatal(err)
	}
	p16, _ := windows.UTF16PtrFromString(dir)
	defer windows.RemoveDirectory(p16)
	if ok, err := adminOwned(dir); err != nil || !ok {
		t.Fatalf("%s is not an administrator's: %v", dir, err)
	}
	if got, err := FindSetupDir(sub); err != nil || got != dir {
		t.Fatalf("found %q %v, made %q", got, err, dir)
	}
	p := filepath.Join(dir, "code")
	if err := WriteUserFile(p, currentSID(t), []byte("ABCD-EFGH")); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(p)
	if err := WriteUserFile(p, currentSID(t), []byte("x")); err == nil {
		t.Fatal("written over a file already there")
	}
	if got, err := os.ReadFile(p); err != nil || string(got) != "ABCD-EFGH" {
		t.Fatalf("read %q %v", got, err)
	}
}

func currentSID(t *testing.T) string {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	return u.User.Sid.String()
}
