// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !helperrig

package client

import (
	"context"
	"testing"
)

// Outside a helperrig build, REMINAL_HELPER_ARCHIVE_URL is nothing: no
// archive is named by it, and an unsigned helper is still refused.
func TestHelperArchiveURLIgnoredOutsideTheRig(t *testing.T) {
	t.Setenv("REMINAL_HELPER_ARCHIVE_URL", "http://127.0.0.1:1/reminal-helper.tar.gz")
	if got := rigHelperArchive(); got != "" {
		t.Fatalf("a release build took the rig's archive: %q", got)
	}
	m := &fakeHelperMachine{code: "ABCD-EFGH"} // reminal and helper both unsigned
	if _, err := runHelperSetup(context.Background(), m.deps(), HelperSetupOptions{}, nil); err == nil || len(m.elevated) != 0 {
		t.Fatalf("an unsigned helper was taken because of the variable: %v", err)
	}
}
