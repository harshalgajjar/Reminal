// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"

	"reminal/internal/helper"
)

// The page is told a full-control id only when it is one.
func TestHelperIDFrom(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	id := helper.ID(pub)
	if got := helperIDFrom(id); got != id {
		t.Errorf("a real id: got %q", got)
	}
	if got := helperIDFrom("  " + id + "\r\n"); got != id {
		t.Errorf("an id with space around it: got %q", got)
	}
	for _, bad := range []string{"", "rmnl_", "rmnl_abc", strings.TrimPrefix(id, helper.IDPrefix) + "x", "<script>"} {
		if got := helperIDFrom(bad); got != "" {
			t.Errorf("%q: got %q, want nothing", bad, got)
		}
	}
}

// host_info carries it as "helper", and leaves it out when there is none.
func TestHostInfoHelperField(t *testing.T) {
	b, _ := json.Marshal(HostInfo{Helper: "rmnl_x"})
	if !strings.Contains(string(b), `"helper":"rmnl_x"`) {
		t.Errorf("helper missing: %s", b)
	}
	b, _ = json.Marshal(HostInfo{})
	if strings.Contains(string(b), `"helper"`) {
		t.Errorf("helper sent when there is none: %s", b)
	}
}
