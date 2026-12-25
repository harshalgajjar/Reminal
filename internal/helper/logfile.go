// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"fmt"
	"os"
)

// maxLogBytes is where helper.log is turned over to helper.log.1 (the one
// before that is dropped): two files of this size at most.
const maxLogBytes = 1 << 20

// appendLog adds one line to the log at path, turning it over first when
// it has reached max bytes.
func appendLog(path, line string, max int64) error {
	if st, err := os.Stat(path); err == nil && st.Size() >= max {
		_ = os.Remove(path + ".1")
		if err := os.Rename(path, path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, line)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
