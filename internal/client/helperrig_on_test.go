// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build helperrig

package client

import (
	"context"
	"slices"
	"testing"
)

// In a helperrig build, REMINAL_HELPER_ARCHIVE_URL names the helper's
// archive, and that (unsigned) rig build of the helper is taken.
func TestHelperArchiveURLInTheRig(t *testing.T) {
	t.Setenv("REMINAL_HELPER_ARCHIVE_URL", " http://10.0.0.2:8000/reminal-helper.tar.gz ")
	if got := rigHelperArchive(); got != "http://10.0.0.2:8000/reminal-helper.tar.gz" {
		t.Fatalf("rig archive %q", got)
	}
	m := &fakeHelperMachine{code: "ABCD-EFGH"}
	r, err := runHelperSetup(context.Background(), m.deps(), HelperSetupOptions{}, nil)
	if err != nil || r.Code != "ABCD-EFGH" {
		t.Fatalf("rig setup: %v", err)
	}
	if !slices.Contains(m.elevated[0], "--allow-unsigned") {
		t.Fatalf("the elevated step was not told the rig's helper is unsigned: %v", m.elevated[0])
	}
}
