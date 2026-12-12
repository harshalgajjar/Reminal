// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build secretleakcontrol

package client

// secretLeakControl, in the control build only, prints the value where the
// session prints its notices: the canary sweep must then fail.
func secretLeakControl(a *Agent, v []byte) { a.notify("%s\n", v) }
