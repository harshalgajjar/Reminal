// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"fmt"
	"strings"
)

// expandSystemDrive expands %SystemDrive% (any case) in a folder value read
// from the machine's registry, with the drive the system itself reports.
// Nothing else is expanded, and a value naming any other variable is
// refused: the environment is the caller's, and an elevated prompt's can
// be set by its user.
func expandSystemDrive(value, drive string) (string, error) {
	const name = "%systemdrive%"
	out := value
	if i := strings.Index(strings.ToLower(out), name); i >= 0 {
		out = out[:i] + drive + out[i+len(name):]
	}
	if strings.Contains(out, "%") {
		return "", fmt.Errorf("the folder %q names a variable other than %%SystemDrive%%", value)
	}
	if len(out) < 3 || out[1] != ':' || out[2] != '\\' {
		return "", fmt.Errorf("the folder %q is not a path on a drive", out)
	}
	return out, nil
}
