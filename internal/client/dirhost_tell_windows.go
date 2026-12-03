// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

// NudgeServiceDownExit is the exit status of `reminal daemon --nudge` when
// the reminal service is installed but not answering.
const NudgeServiceDownExit = 3

// tellDirectoryHostsAsUser: Windows has no euid 0 (os.Geteuid is -1 there),
// and an elevated prompt is the same person, so this is never reached; it
// tells the hosts in this process all the same.
func tellDirectoryHostsAsUser() (serviceDown bool) { return TellDirectoryHostsHere(nil) }
