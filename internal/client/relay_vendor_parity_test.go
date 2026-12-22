// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path"
	"regexp"
	"strings"
	"testing"
)

// The relay's rule for a versioned vendored file is the Worker's: the same
// pattern as versioned() in cloudflare/src/precompressed.ts, and the same
// answer for each name, so a file is kept as long on either.
func TestVendorVersionedMatchesTheWorker(t *testing.T) {
	src, err := os.ReadFile("../../cloudflare/src/precompressed.ts")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)export function versioned\(.*?return /(.+?)/\.test\(base\);`).FindSubmatch(src)
	if m == nil {
		t.Fatal("versioned() and its pattern not found in precompressed.ts")
	}
	if string(m[1]) != vendorVersion.String() {
		t.Fatalf("the Worker's pattern is %s, the relay's %s", m[1], vendorVersion)
	}
	if !regexp.MustCompile(`(?s)export const KEPT = "` + regexp.QuoteMeta(vendorKept) + `";`).Match(src) {
		t.Fatalf("the Worker's KEPT is not the relay's %q", vendorKept)
	}
	worker := regexp.MustCompile(string(m[1]))
	for name, want := range map[string]bool{
		"vendor/xterm-5.5.0.min.js":               true,
		"vendor/xterm-5.5.0.min.css":              true,
		"vendor/xterm-addon-search-0.15.0.min.js": true,
		"vendor/qrcode-1.0.0.min.js":              true,
		"vendor/tweetnacl-1.0.3.min.js":           true,
		"vendor/geist-1.3.1-mono-variable.woff2":  true,
		"vendor/sub/lib-10.20.30.js":              true,
		"vendor/ristretto255.js":                  false,
		"vendor/scrypt.js":                        false,
		"vendor/NOTICE":                           false,
		"vendor/lib-1.2.js":                       false,
		"vendor/lib-1.2.3":                        false,
		"vendor/v1.2.3-dir/plain.js":              false,
		"voice/xterm-5.5.0.min.js":                false,
	} {
		got := vendorVersioned(name)
		if got != want {
			t.Errorf("vendorVersioned(%q) = %v, want %v", name, got, want)
		}
		// versioned() as the Worker has it: under /vendor/, the base name.
		if w := strings.HasPrefix(name, "vendor/") && worker.MatchString(path.Base(name)); w != got {
			t.Errorf("%q: the Worker says %v, the relay %v", name, w, got)
		}
	}
}
