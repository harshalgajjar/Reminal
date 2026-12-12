// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

// secretSIDAdministrators is BUILTIN\Administrators.
const secretSIDAdministrators = "S-1-5-32-544"

// secretOwnerAccepted decides, from SIDs alone, whether owner may own a
// folder or file a key is written to (Windows): the user's own SID; or
// BUILTIN\Administrators when that is the owner the user's token gives what
// it creates (TokenOwner), as it is for a member of Administrators. Any
// other default owner (policy can make it a domain group) is not taken.
func secretOwnerAccepted(owner, user, tokenOwner string) bool {
	if owner == "" {
		return false
	}
	if owner == user {
		return true
	}
	return owner == secretSIDAdministrators && tokenOwner == secretSIDAdministrators
}
