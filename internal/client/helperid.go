// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"strings"

	"reminal/internal/helper"
)

// Where the full-control service's install records its id, for the session
// agent to tell the owner's page (HostInfo.Helper): a REG_SZ value under
// HKEY_LOCAL_MACHINE, which only administrators can write.
const (
	helperIDKey   = `SOFTWARE\reminal-helper`
	helperIDValue = "ID"
)

// helperIDFrom is the id as recorded, when it is one (helper.ParseID), and
// "" otherwise: nothing else is passed on to the page.
func helperIDFrom(raw string) string {
	id := strings.TrimSpace(raw)
	if _, err := helper.ParseID(id); err != nil {
		return ""
	}
	return id
}
