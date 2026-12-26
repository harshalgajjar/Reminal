// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !helperrig

package client

// helperRig: not a test rig build, so REMINAL_HELPER_ARCHIVE_URL means
// nothing here (helperrig_on.go).
const helperRig = false
