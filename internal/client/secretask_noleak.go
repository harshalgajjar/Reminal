// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !secretleakcontrol

package client

// secretLeakControl does nothing. A test build with the secretleakcontrol
// tag replaces it with one that leaks the value on purpose, to prove the
// canary sweep would see a leak.
func secretLeakControl(*Agent, []byte) {}
