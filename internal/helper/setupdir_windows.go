// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package helper

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// An elevated setup hands files back to the person who started it (its
// result, the pairing code) only inside folders an administrator made and
// owns, %ProgramData%\reminal-helper-setup\<sub>: never in one of that
// person's own (%TEMP%, %LOCALAPPDATA%), where a program of theirs could
// swap a folder for a link and have the administrator create or delete
// files wherever it pointed.

// setupFolder is the setup folders' parent, under ProgramData.
const setupFolder = "reminal-helper-setup"

// setupSD: Administrators own it; SYSTEM and Administrators may change it;
// signed-in users may only look in the folder itself (find and open the
// file left for them, which names them; check who owns the folder). Nothing
// inherited from above.
const setupSD = "O:BAG:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;;0x1200a9;;;AU)"

// setupFileSD is a file left for the person sid: they may read it and
// delete it, nothing else; SYSTEM and Administrators own it.
func setupFileSD(sid string) string {
	return "O:BAD:P(A;;0x130089;;;" + sid + ")(A;;FA;;;SY)(A;;FA;;;BA)"
}

// setupStale is how old a setup's folder is when the next setup removes it.
const setupStale = time.Hour

// validSetupSub: a setup folder's name is letters, digits and '-' only (a
// nonce, or "pending-" and a SID), so it is never a path.
func validSetupSub(sub string) error {
	if sub == "" || len(sub) > 200 {
		return fmt.Errorf("not a setup folder name: %q", sub)
	}
	for _, c := range sub {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return fmt.Errorf("not a setup folder name: %q", sub)
		}
	}
	return nil
}

// setupRoot is ProgramData (from the machine's registry, checked: a plain
// folder an administrator owns) and the setup folders' parent in it.
func setupRoot() (pd, root string, err error) {
	pd, err = machineFolder(`SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList`, "ProgramData")
	if err != nil {
		return "", "", fmt.Errorf("cannot find the ProgramData folder: %v", err)
	}
	if err := checkAdminOnly(pd, false); err != nil {
		return "", "", err
	}
	return pd, filepath.Join(pd, setupFolder), nil
}

// SetupDir makes, or checks, the setup folder sub as an administrator:
// each folder from ProgramData down a plain folder (no link) that SYSTEM or
// Administrators own, the two below ProgramData given setupSD. Run
// elevated.
func SetupDir(sub string) (string, error) {
	if err := validSetupSub(sub); err != nil {
		return "", err
	}
	_, root, err := setupRoot()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, sub)
	for _, d := range []string{root, dir} {
		if _, err := makeAdminDir(d, setupSD); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// FindSetupDir is the setup folder sub, for anyone to read from: it is
// never made here, and each folder from ProgramData down must be a plain
// folder an administrator owns that no one else may change. A missing one
// is os.ErrNotExist.
func FindSetupDir(sub string) (string, error) {
	if err := validSetupSub(sub); err != nil {
		return "", err
	}
	_, root, err := setupRoot()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, sub)
	if err := checkSetupDirs(root, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// checkSetupDirs checks the setup folders' parent and one setup folder.
func checkSetupDirs(root, dir string) error {
	for _, d := range []string{root, dir} {
		p16, err := windows.UTF16PtrFromString(d)
		if err != nil {
			return err
		}
		if _, err := windows.GetFileAttributes(p16); errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return fmt.Errorf("%s: %w", d, fs.ErrNotExist)
		}
		if err := checkAdminOnly(d, true); err != nil {
			return err
		}
	}
	return nil
}

// checkSetupFile says whether path is a file's place directly in a setup
// folder (SetupDir), checked as FindSetupDir checks it.
func checkSetupFile(path string) error {
	_, root, err := setupRoot()
	if err != nil {
		return err
	}
	dir := filepath.Dir(filepath.Clean(path))
	if !strings.EqualFold(filepath.Dir(dir), root) {
		return fmt.Errorf("%s is not in a setup folder (%s)", path, root)
	}
	if err := validSetupSub(filepath.Base(dir)); err != nil {
		return err
	}
	return checkSetupDirs(root, dir)
}

// PendingCodeDir is this person's setup folder for a pairing code an
// elevated `reminal add owner` leaves for their page: "pending-" and the
// SID this process runs as. create makes it (SetupDir, elevated); else it
// is found (FindSetupDir).
func PendingCodeDir(create bool) (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	sub := "pending-" + u.User.Sid.String()
	if create {
		return SetupDir(sub)
	}
	return FindSetupDir(sub)
}

// CleanSetupDirs removes setup folders older than setupStale, which a
// setup that ended without its reader (a crash, a closed window) left: the
// person may delete the files left for them but not the folder. Only plain
// folders an administrator owns, and plain files in them; the folders left
// for a page (pending-...) stay. Run elevated; best effort.
func CleanSetupDirs() {
	_, root, err := setupRoot()
	if err != nil || checkAdminOnly(root, true) != nil {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "pending-") || validSetupSub(e.Name()) != nil {
			continue
		}
		dir := filepath.Join(root, e.Name())
		fi, err := os.Lstat(dir)
		if err != nil || time.Since(fi.ModTime()) < setupStale || checkAdminOnly(dir, false) != nil {
			continue
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			p := filepath.Join(dir, f.Name())
			if plainFile(p) {
				_ = os.Remove(p)
			}
		}
		if p16, err := windows.UTF16PtrFromString(dir); err == nil {
			_ = windows.RemoveDirectory(p16)
		}
	}
}

// plainFile: path is a file, not a folder or a link.
func plainFile(path string) bool {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(p16)
	return err == nil && attrs&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) == 0
}
