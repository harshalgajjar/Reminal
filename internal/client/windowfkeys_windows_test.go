// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"testing"
)

// TestTheWin32BackendKnowsTheFKeys: F1 to F12 pressed in a window pane reach
// a Windows host as "f1".."f12", which must map to VK_F1 (0x70) to VK_F12
// (0x7B); without them the backend refused every F-key as unknown.
func TestTheWin32BackendKnowsTheFKeys(t *testing.T) {
	for n := 1; n <= 12; n++ {
		name := fmt.Sprintf("f%d", n)
		if got, want := w32KeyCodes[name], uint16(0x6F+n); got != want {
			t.Errorf("w32KeyCodes[%q] = %#x, want %#x", name, got, want)
		}
	}
}
