// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package client

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// mkdirUnderHomeRace is a test hook; see the unix build. Unused on Windows.
var mkdirUnderHomeRace func()

// makeDirsUnderHome creates the folders named by parts (home-relative, outermost
// first) under home. Windows sessions always run as the person starting them —
// there is no root daemon making folders in someone else's home — so the walk is
// by path, but it still never follows a reparse point: each existing component
// is checked (a symlink or junction in the way is refused, not followed) and
// each new one is re-checked right after it is made, so a reparse point swapped
// into the path is caught rather than used to place a folder elsewhere.
func makeDirsUnderHome(home string, parts []string) error {
	if mkdirUnderHomeRace != nil {
		mkdirUnderHomeRace()
	}
	notPlain := func(m fs.FileMode) bool { return m&(fs.ModeSymlink|fs.ModeIrregular) != 0 }
	p := home
	for i, name := range parts {
		p = filepath.Join(p, name)
		fi, lerr := os.Lstat(p)
		switch {
		case lerr == nil:
			if notPlain(fi.Mode()) {
				return fmt.Errorf("%s: is a link, not a folder", filepath.Join(parts[:i+1]...))
			}
			if !fi.IsDir() {
				return fmt.Errorf("%s: is a file, not a folder", filepath.Join(parts[:i+1]...))
			}
		case errors.Is(lerr, fs.ErrNotExist):
			if merr := os.Mkdir(p, 0o755); merr != nil {
				return merr
			}
			fi, lerr = os.Lstat(p)
			if lerr != nil {
				return lerr
			}
			if notPlain(fi.Mode()) || !fi.IsDir() {
				return fmt.Errorf("%s: could not be created as a folder", filepath.Join(parts[:i+1]...))
			}
		default:
			return lerr
		}
	}
	return nil
}
