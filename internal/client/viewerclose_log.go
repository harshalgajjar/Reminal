// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"strconv"
	"strings"

	"reminal/internal/protocol"
)

// viewerCloseLine is the one log line for a viewer socket's close, as the
// relay tells it (TypeClosed): its close code and reason, how long since that
// socket last sent anything, why the page had dialled it, and why the page
// dialled again after it (the reason its next socket gave in its auth: no
// echo, back...). What a relay that predates these fields does not say is
// "?". The reason and the whys are other parties' words: cut short,
// printable only.
func viewerCloseLine(m protocol.Message) string {
	code := "?"
	if m.CloseCode != 0 {
		code = strconv.Itoa(m.CloseCode)
	}
	idle := "last frame ?"
	if m.IdleMS > 0 {
		idle = fmt.Sprintf("%dms since its last frame", m.IdleMS)
	}
	return fmt.Sprintf("viewer socket closed: code %s reason %q, %s, dialled for: %s, redialled for: %s, %d still active",
		code, printableShort(m.CloseReason, 80), idle, orUnknown(printableShort(m.Why, 24)), orUnknown(printableShort(m.RedialWhy, 24)), m.Count)
}

func orUnknown(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// printableShort keeps s to n printable ASCII characters.
func printableShort(s string, n int) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= n {
			break
		}
		if r >= 0x20 && r < 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String()
}
