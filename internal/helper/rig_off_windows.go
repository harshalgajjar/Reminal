// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows && !helperrig

package helper

// rigAllowsSession0 is false in every build but a test rig's (tag
// helperrig, rig_on_windows.go): pair refuses session 0.
const rigAllowsSession0 = false
