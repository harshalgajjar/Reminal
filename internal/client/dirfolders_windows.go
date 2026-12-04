// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
)

// folderListing is a folder opened for listing (suggestFolders). On Windows a
// session runs as whoever starts it, so this process's own rights are its.
type folderListing struct {
	f   *os.File
	dir string
}

func openFolderListing(dir string) (*folderListing, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	return &folderListing{f: f, dir: dir}, nil
}

// folder says whether e, a name in the folder opened, is a folder, or a link
// to one.
func (l *folderListing) folder(e os.DirEntry) bool {
	st, err := os.Stat(filepath.Join(l.dir, e.Name()))
	return err == nil && st.IsDir()
}
