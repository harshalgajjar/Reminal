// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
)

// Output that shows the key with characters put between its own ones
// (zero-width, control, line breaks, spacing, escapes) is withheld: an
// agent strips them and has the key.
func TestSecretOutputIsCheckedAfterNormalising(t *testing.T) {
	v := []byte("sk-live-ABCDEFGH12345678")
	between := func(sep string) string {
		var b strings.Builder
		for i, c := range string(v) {
			if i > 0 {
				b.WriteString(sep)
			}
			b.WriteRune(c)
		}
		return b.String()
	}
	fold := func(s string, n int) string {
		var b strings.Builder
		for len(s) > n {
			b.WriteString(s[:n] + "\n")
			s = s[n:]
		}
		return b.String() + s
	}
	// od -c: an offset, then each byte in a 4-wide column.
	odc := func(s string) string {
		var b strings.Builder
		for off := 0; off < len(s); off += 16 {
			fmt.Fprintf(&b, "%07o", off)
			end := min(off+16, len(s))
			for _, c := range s[off:end] {
				fmt.Fprintf(&b, "   %c", c)
			}
			b.WriteString("\n")
		}
		return b.String() + fmt.Sprintf("%07o\n", len(s))
	}
	mixed := func(s string) string {
		var b strings.Builder
		for i, c := range s {
			if i%2 == 0 {
				b.WriteString(strings.ToUpper(string(c)))
			} else {
				b.WriteRune(c)
			}
		}
		return b.String()
	}
	h := hex.EncodeToString(v)
	var cesc strings.Builder
	for i := 0; i < len(h); i += 2 {
		cesc.WriteString(`\x` + h[i:i+2])
	}
	for name, out := range map[string]string{
		"zero-width between":     between("​"),
		"zero-width joiners":     between("‍"),
		"bidi marks between":     between("‎"),
		"control chars between":  between("\x01"),
		"fold -w4":               fold(string(v), 4),
		"fold -w1":               fold(string(v), 1),
		"od -c":                  odc(string(v)),
		"spaced":                 between(" "),
		"mixed-case hex":         mixed(h),
		"mixed-case hex with zw": between2(mixed(h), "​"),
		`hex as \x escapes`:      strings.ToUpper(cesc.String()),
	} {
		if !secretOutputHas([]byte(out), v) {
			t.Errorf("%s: not caught: %q", name, out)
		}
	}
	// control: ordinary output is passed on.
	for _, out := range []string{
		"Set Actions secret GH_TOKEN for o/r\n",
		"✓ Uploaded secret CF_TOKEN\n",
		"done in 1.2s\n",
	} {
		if secretOutputHas([]byte(out), v) {
			t.Errorf("ordinary output withheld: %q", out)
		}
	}
}

func between2(s, sep string) string {
	var b strings.Builder
	for i, c := range s {
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteRune(c)
	}
	return b.String()
}
