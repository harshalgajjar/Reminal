// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTypedTextReachesXdotoolAsUTF8WithNoLocale: a Linux host may run reminal
// with no LANG (a minimal system sets none), and xdotool reads the text it types in
// the C locale then. Typing "héllo" into a window there sent only
// the "h": xdotool said "Invalid multi-byte sequence encountered" and dropped
// the rest. The text is Go's, so always UTF-8, and xdotool must read it so.
func TestTypedTextReachesXdotoolAsUTF8WithNoLocale(t *testing.T) {
	dir := t.TempDir()
	got := filepath.Join(dir, "env")
	fake := "#!/bin/sh\nprintf '%s|%s|%s' \"$LC_ALL\" \"$LC_CTYPE\" \"$LANG\" > \"$XDO_FAKE_OUT\"\n"
	if err := os.WriteFile(filepath.Join(dir, "xdotool"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDO_FAKE_OUT", got)
	for _, c := range []struct{ lcAll, lcCtype, lang string }{
		{"", "", ""},                 // no locale at all
		{"C", "", "en_US.UTF-8"},     // LC_ALL wins over LANG
		{"", "POSIX", ""},            // a plain C ctype
		{"", "", "en_US.ISO-8859-1"}, // not UTF-8 either
	} {
		t.Setenv("LC_ALL", c.lcAll)
		t.Setenv("LC_CTYPE", c.lcCtype)
		t.Setenv("LANG", c.lang)
		if err := (linuxWindows{}).typeText(winInfo{ID: "0x1"}, "héllo"); err != nil {
			t.Fatalf("typeText: %v", err)
		}
		b, err := os.ReadFile(got)
		if err != nil {
			t.Fatal(err)
		}
		if f := strings.SplitN(string(b), "|", 3); !readsAsUTF8(f[0], f[1], f[2]) {
			t.Errorf("LC_ALL=%q LC_CTYPE=%q LANG=%q: xdotool ran with LC_ALL|LC_CTYPE|LANG = %q, not a UTF-8 locale", c.lcAll, c.lcCtype, c.lang, b)
		}
	}
	// A UTF-8 locale already set is left as it is.
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_CTYPE", "")
	t.Setenv("LANG", "de_DE.UTF-8")
	if err := (linuxWindows{}).typeText(winInfo{ID: "0x1"}, "héllo"); err != nil {
		t.Fatalf("typeText: %v", err)
	}
	if b, _ := os.ReadFile(got); string(b) != "||de_DE.UTF-8" {
		t.Errorf("a UTF-8 LANG: xdotool ran with %q, want it untouched", b)
	}
}

// readsAsUTF8 reads the locale a C program's setlocale(LC_CTYPE, "") gets:
// LC_ALL, else LC_CTYPE, else LANG.
func readsAsUTF8(lcAll, lcCtype, lang string) bool {
	l := lang
	if lcAll != "" {
		l = lcAll
	} else if lcCtype != "" {
		l = lcCtype
	}
	l = strings.ToLower(l)
	return strings.Contains(l, "utf-8") || strings.Contains(l, "utf8")
}
