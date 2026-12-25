// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows && helperrig

package helper

// rigAllowsSession0: a test rig build (go build -tags helperrig), which
// drives a test machine as SYSTEM in session 0, may pair from there. The
// release never sets the tag.
const rigAllowsSession0 = true
