// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

// daemonMustStepDown says whether a daemon starting up must hand itself over
// to the signed-in user's ordinary token and exit: it runs elevated in a
// person's session. That is a daemon an older reminal started from an
// administrator terminal (`reminal add owner`), or one an older daemon handed
// an upgrade to: every session it opened would be an administrator shell. A
// daemon run as SYSTEM, or in session 0 (a service, a test rig's scheduled
// task), is left as it is: it is no person's, and has no shell to take a
// token from.
//
// A session that could not be read is sessionUnknown, not 0: an elevated
// daemon whose session is unknown steps down too (it fails closed; SYSTEM's
// own daemons are told apart by their account, not their session).
func daemonMustStepDown(elevated, system bool, session uint32) bool {
	return elevated && !system && session != 0
}

// sessionUnknown stands for a session id that could not be read.
const sessionUnknown = ^uint32(0)
