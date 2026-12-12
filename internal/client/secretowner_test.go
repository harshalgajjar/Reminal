// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import "testing"

// Who may own the folder or file a key goes to (Windows), decided from SIDs
// alone, so it runs on every OS. The token's default owner is taken only
// when it is BUILTIN\Administrators: policy can make it a domain group.
func TestSecretOwnerAccepted(t *testing.T) {
	const (
		user   = "S-1-5-21-1111111111-2222222222-3333333333-1001"
		other  = "S-1-5-21-1111111111-2222222222-3333333333-1002"
		admins = "S-1-5-32-544"
		domain = "S-1-5-21-4444444444-5555555555-6666666666-513" // a domain group
	)
	for _, c := range []struct {
		name                    string
		owner, user, tokenOwner string
		want                    bool
	}{
		{"the user", user, user, user, true},
		{"the user, token owner Administrators", user, user, admins, true},
		{"Administrators as the token's default owner", admins, user, admins, true},
		{"Administrators, token owner the user", admins, user, user, false},
		{"a domain group as the token's default owner", domain, user, domain, false},
		{"another user", other, user, admins, false},
		{"another user who is the token owner", other, user, other, false},
		{"no owner", "", user, admins, false},
	} {
		if got := secretOwnerAccepted(c.owner, c.user, c.tokenOwner); got != c.want {
			t.Errorf("%s: accepted %v, want %v", c.name, got, c.want)
		}
	}
}
