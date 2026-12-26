// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import "fmt"

// daemonStarter is how installService starts the background daemon right now,
// on a platform where the service manager won't (Windows: the Run key only
// fires at the next sign-in). It is a value so the choice can be tested on any
// OS.
//
// The daemon opens every session the browser asks for, and each one runs with
// the daemon's own rights. Started from an administrator terminal it would
// inherit that terminal's elevated token, so every remote session would be an
// administrator shell. When the caller is elevated, the daemon is started
// only as the signed-in user (asSignedIn), never the plain way.
type daemonStarter struct {
	// elevated reports whether this process runs with an administrator's
	// full token.
	elevated func() bool
	// plain starts the daemon with this process's own token.
	plain func(exe string) error
	// asSignedIn starts the daemon with the signed-in user's ordinary,
	// non-elevated token.
	asSignedIn func(exe string) error
}

// elevatedStartReason is what the person reads when an administrator terminal
// could not start the daemon as the signed-in user. The service is installed;
// the Run key starts it at the next sign-in.
const elevatedStartReason = "this terminal runs as administrator, so it starts at your next sign-in"

// start starts the daemon now. A failure is a ServiceStartError: the service
// stays installed and starts at the next sign-in. When elevated, a failure to
// start as the signed-in user never falls back to the elevated start.
func (s daemonStarter) start(exe string) error {
	err := s.launch(exe)
	switch {
	case err == nil:
		return nil
	case s.elevated():
		return serviceStartError(fmt.Errorf("%s: %w", elevatedStartReason, err), []byte(elevatedStartReason))
	default:
		return serviceStartError(err, nil)
	}
}

// launch starts the daemon: the plain way when not elevated, and when
// elevated only as the signed-in user, never with this process's token.
// Every start of the daemon goes through it (install, restart, the hand-off
// after an upgrade), so none leaves an administrator daemon.
func (s daemonStarter) launch(exe string) error {
	if !s.elevated() {
		return s.plain(exe)
	}
	return s.asSignedIn(exe)
}
