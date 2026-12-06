// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

// Cause names why a terminal could no longer be used (Err), in a word or
// two for a log.
func Cause(err error) string {
	if err == nil {
		return ""
	}
	return "error"
}
