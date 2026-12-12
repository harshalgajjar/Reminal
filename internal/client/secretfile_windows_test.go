// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package client

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Run on a Windows machine: go test -run TestSecretWindows ./internal/client

// The key file's DACL is this user's and SYSTEM's only, nothing inherited.
func TestSecretWindowsFileIsOnlyTheUsersAndSystems(t *testing.T) {
	isolateHome(t)
	dir := t.TempDir()
	w, err := secretFileDest(filepath.Join(dir, "k"), false, "")
	if err != nil {
		t.Fatalf("a new file in the test's own folder was refused: %v", err)
	}
	if err := secretWriteFile(w, []byte("v")); err != nil {
		t.Fatal(err)
	}
	me, err := currentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	owner, writers, err := secretACL(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	if !ownedByMe(owner) {
		t.Errorf("owner %s, want this user (%s) or its token's default owner", owner, me)
	}
	for _, s := range writers {
		if s != me && s != sidSystem {
			t.Errorf("%s may write the key file", s)
		}
	}
	// Created new: a second write to the same name is refused.
	if err := secretWriteFile(w, []byte("v")); err == nil {
		t.Error("written over an existing file")
	}
}

// A folder this process made is accepted as the user's: on Windows it is
// owned by the token's default owner (BUILTIN\Administrators for a member of
// Administrators), not always the user's own SID.
func TestSecretWindowsOwnFolderIsAccepted(t *testing.T) {
	dir := t.TempDir()
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := secretACL(dir)
	if err != nil {
		t.Fatal(err)
	}
	def, err := currentDefaultOwnerSID()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("folder owner %s, token default owner %s", owner, def)
	if why := secretParentOK(dir, st); why != "" {
		t.Fatalf("a folder this process made was refused: %s", why)
	}
}

// A folder others may write in is refused.
func TestSecretWindowsRefusesAFolderOthersCanWrite(t *testing.T) {
	isolateHome(t)
	dir := t.TempDir()
	if out, err := exec.Command("icacls", dir, "/grant", "*S-1-1-0:(W)").CombinedOutput(); err != nil {
		t.Skipf("icacls: %v %s", err, out)
	}
	if _, err := secretFileDest(filepath.Join(dir, "k"), false, ""); err == nil {
		t.Error("a folder Everyone may write in was taken")
	}
}

// Checking whether a program's folder can be changed writes nothing there.
func TestSecretWindowsProgramCheckWritesNothing(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "tool.exe")
	exe, _ := os.Executable()
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prog, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := secretCommandDest([]string{prog, "x"}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("the program's folder holds %d entries after the check, want 1", len(ents))
	}
}

// A file reached through a junction to another folder is refused when the
// junction is swapped after the ask (the folder is opened once, by handle).
func TestSecretWindowsFolderSwappedAfterTheAskIsRefused(t *testing.T) {
	isolateHome(t)
	base := t.TempDir()
	sub := filepath.Join(base, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := secretFileDest(filepath.Join(sub, "k"), false, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(sub, sub+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := secretWriteFile(w, []byte("v")); err == nil {
		t.Error("written into a folder swapped after the ask")
	}
}
