// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build helperrig

package client

// helperRig: a test rig build (go build -tags helperrig) may take the
// full-control helper from REMINAL_HELPER_ARCHIVE_URL (rigHelperArchive),
// unsigned. The release never sets the tag.
const helperRig = true
