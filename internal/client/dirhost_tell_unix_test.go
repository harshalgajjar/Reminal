// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"slices"
	"testing"
)

// The child `reminal add owner` runs as the person under sudo gets their
// home and name, and none of sudo's variables.
func TestTheNudgeChildIsThePersons(t *testing.T) {
	got := asUserEnv([]string{"HOME=/var/root", "USER=root", "LOGNAME=root", "SUDO_USER=ann", "SUDO_UID=501", "PATH=/usr/bin", "REMINAL_RELAY=ws://x"}, "/Users/ann", "ann")
	for _, want := range []string{"HOME=/Users/ann", "USER=ann", "LOGNAME=ann", "PATH=/usr/bin", "REMINAL_RELAY=ws://x"} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %s: %v", want, got)
		}
	}
	for _, kv := range got {
		if kv == "HOME=/var/root" || kv == "USER=root" || kv == "LOGNAME=root" || len(kv) > 5 && kv[:5] == "SUDO_" {
			t.Errorf("kept %s: %v", kv, got)
		}
	}
}
