// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"time"
)

// NudgeServiceDownExit is the exit status of `reminal daemon --nudge` when
// the reminal service is installed but not answering.
const NudgeServiceDownExit = 3

// tellDirectoryHostsAsUser: Windows has no euid 0 (os.Geteuid is -1 there),
// and an elevated prompt is the same person, so this is never reached; it
// tells the hosts in this process all the same.
func tellDirectoryHostsAsUser() (serviceDown bool) { return TellDirectoryHostsHere(nil) }

// ActingForAPerson: never on Windows. There is no sudo: an elevated prompt
// is the person's own (their profile, their sessions), so what is theirs is
// done in that process.
func ActingForAPerson() bool { return false }

// RunAsPerson is not reached on Windows (ActingForAPerson is false).
func RunAsPerson(time.Duration, ...string) (int, error) {
	return 0, errors.New("not on Windows")
}
