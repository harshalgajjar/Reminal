// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import "os"

// createFresh makes the file at path anew for writing: one already there
// (or a link) is removed first, and the new one is made exclusively, so it
// takes the folder's permissions (on Windows, its inherited ACL), never
// those of a file someone left there.
func createFresh(path string) (*os.File, error) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}
