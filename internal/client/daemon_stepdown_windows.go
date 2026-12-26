// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// stepDownElevatedDaemon hands an elevated daemon in a person's session over
// to the signed-in user (daemonMustStepDown) and says whether this one must
// exit now. It exits even when the hand-over fails: it never serves as an
// administrator, and the Run key starts the daemon at the next sign-in.
func stepDownElevatedDaemon() bool {
	tok := windows.GetCurrentProcessToken()
	system := false
	if u, err := tok.GetTokenUser(); err == nil {
		system = u.User.Sid.IsWellKnown(windows.WinLocalSystemSid)
	}
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		session = sessionUnknown // fails closed: an elevated daemon still steps down
	}
	if !daemonMustStepDown(tok.IsElevated(), system, session) {
		return false
	}
	exe, err := os.Executable()
	if err == nil {
		err = daemonStartNow.asSignedIn(exe)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "reminal daemon: running as administrator; not started as the signed-in user (%v); it starts at the next sign-in\n", err)
	}
	return true
}
