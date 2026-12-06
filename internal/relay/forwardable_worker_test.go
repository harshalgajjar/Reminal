// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package relay

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"reminal/internal/protocol"
)

// The hosted relay (cloudflare/src/forwardable.ts) passes on from a viewer
// exactly the types this relay does. Two relays that let a viewer say
// different things are two security models, and the hosted one is the one
// people use; so the lists are held to each other here, in both directions.
func TestTheHostedRelayForwardsTheSameTypes(t *testing.T) {
	src, err := os.ReadFile("../../cloudflare/src/forwardable.ts")
	if err != nil {
		t.Fatalf("read the hosted relay's list: %v", err)
	}
	body := regexp.MustCompile(`(?s)FORWARDABLE_TYPES[^=]*=\s*new Set(?:<[^>]*>)?\(\[(.*?)\]\)`).FindSubmatch(src)
	if body == nil {
		t.Fatal("FORWARDABLE_TYPES is no longer declared as this test reads it: fix the test, do not delete it")
	}
	hosted := map[string]bool{}
	for _, m := range regexp.MustCompile(`"([a-z_]+)"`).FindAllSubmatch(body[1], -1) {
		if hosted[string(m[1])] {
			t.Errorf("%q is listed twice in forwardable.ts", m[1])
		}
		hosted[string(m[1])] = true
	}
	var onlyHere, onlyHosted []string
	for mt := range forwardableTypes {
		if !hosted[string(mt)] {
			onlyHere = append(onlyHere, string(mt))
		}
	}
	for name := range hosted {
		if !forwardableTypes[protocol.MessageType(name)] {
			onlyHosted = append(onlyHosted, name)
		}
	}
	sort.Strings(onlyHere)
	sort.Strings(onlyHosted)
	if len(onlyHere) > 0 {
		t.Errorf("forwarded here, refused by the hosted relay: %s", strings.Join(onlyHere, ", "))
	}
	if len(onlyHosted) > 0 {
		t.Errorf("forwarded by the hosted relay, refused here: %s", strings.Join(onlyHosted, ", "))
	}
}
