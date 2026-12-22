// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/sha512"
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const hostedPublic = "../../cloudflare/public"

func readHosted(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(hostedPublic, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The viewer holds this browser's keys, so another project's script it loads
// must be exactly the file that was reviewed. Each such tag carries an
// integrity hash, though the file ships with the page: without one it runs
// whatever is served on the day. One from another host needs crossorigin as
// well, or the browser cannot check it.
func TestEveryLibraryScriptAndStylesheetIsPinned(t *testing.T) {
	page := viewerText(t, hostedPublic)
	tags := regexp.MustCompile(`<(script|link)\b[^>]*\b(?:src|href)="[^"]+"[^>]*>`).FindAllString(page, -1)
	outside := regexp.MustCompile(`\b(?:src|href)="(?:https?:)?//`)
	shipped := regexp.MustCompile(`\b(?:src|href)="/vendor/`)
	checked := 0
	for _, tag := range tags {
		if strings.HasPrefix(tag, "<link") && !strings.Contains(tag, `rel="stylesheet"`) {
			continue
		}
		if !outside.MatchString(tag) && !shipped.MatchString(tag) {
			continue
		}
		checked++
		if !strings.Contains(tag, `integrity="sha384-`) {
			t.Errorf("loaded without an integrity hash: %s", tag)
		}
		if outside.MatchString(tag) && !strings.Contains(tag, `crossorigin="anonymous"`) {
			t.Errorf("loaded from another host without crossorigin: %s", tag)
		}
	}
	if checked == 0 {
		t.Fatal("found no library tags at all: the pattern has stopped matching the page")
	}
	// Scripts added at runtime have to carry one too.
	dyn := regexp.MustCompile(`s\.src = (\w+);([^\n]*)`).FindAllStringSubmatch(page, -1)
	if len(dyn) == 0 {
		t.Fatal("found no runtime-loaded scripts — the pattern has stopped matching the page")
	}
	for _, m := range dyn {
		if !strings.Contains(m[2], "s.integrity = ") {
			t.Errorf("runtime script %s is loaded without an integrity hash", m[1])
		}
	}
}

// What the page says the handshake library hashes to must be what the file
// actually hashes to — otherwise the browser refuses to load it and nobody
// can connect with a PIN. One file: the Worker's copy is built from it.
func TestVendoredRistrettoMatchesItsPinnedHash(t *testing.T) {
	page := viewerText(t, hostedPublic)
	m := regexp.MustCompile(`RISTRETTO_SRI = 'sha384-([^']+)'`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("RISTRETTO_SRI not found in the page")
	}
	lib, err := os.ReadFile("web/vendor/ristretto255.js")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha512.Sum384(lib)
	if got := base64.StdEncoding.EncodeToString(sum[:]); got != m[1] {
		t.Fatalf("vendor/ristretto255.js hashes to sha384-%s, the page pins sha384-%s", got, m[1])
	}
}

// The hosted viewer and the one this binary serves must be protected the same
// way, and every place the page loads a script from must be one the policy
// allows — or the page breaks the day the policy is enforced.
func TestViewerHeaders(t *testing.T) {
	headers := string(readHosted(t, "_headers"))
	for _, want := range []string{
		"X-Content-Type-Options: nosniff",
		"X-Frame-Options: DENY",
		"Referrer-Policy: no-referrer",
		"Strict-Transport-Security: max-age=",
		"Content-Security-Policy: " + viewerCSP,
		"Cross-Origin-Opener-Policy: same-origin-allow-popups",
	} {
		if !strings.Contains(headers, want) {
			t.Errorf("cloudflare/public/_headers is missing %q", want)
		}
	}
	page := viewerText(t, hostedPublic)
	for _, m := range regexp.MustCompile(`<script\b[^>]*\bsrc="(https://[^/"]+)`).FindAllStringSubmatch(page, -1) {
		if !strings.Contains(viewerCSP, m[1]) {
			t.Errorf("the page loads a script from %s, which the policy does not allow", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`_URL = '(https://[^/']+)`).FindAllStringSubmatch(page, -1) {
		if !strings.Contains(viewerCSP, m[1]) {
			t.Errorf("the page loads a script from %s at runtime, which the policy does not allow", m[1])
		}
	}
}

// The hosted viewer's libraries (/vendor: xterm, its stylesheet, the fonts,
// the handshake's ristretto255) are a few hundred kilobytes a visit when
// never stored. They are stored and revalidated instead (no-cache: a 304 when
// unchanged), never kept for a while unasked: ristretto255.js has no version
// in its name, and the page's script, named by its content, pins its hash,
// so a copy kept past a deploy that changed it would fail that hash and no
// PIN handshake would run.
func TestHostedVendorFilesAreRevalidatedNotRefetched(t *testing.T) {
	rules := map[string][]string{}
	var at string
	for _, line := range strings.Split(string(readHosted(t, "_headers")), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			at = strings.TrimSpace(line)
			continue
		}
		rules[at] = append(rules[at], strings.TrimSpace(line))
	}
	vendor := strings.Join(rules["/vendor/*"], "\n")
	if !strings.Contains(vendor, "! Cache-Control") || !strings.Contains(vendor, "Cache-Control: no-cache") {
		t.Errorf("cloudflare/public/_headers serves /vendor/* with /*'s Cache-Control (no-store), fetched afresh on every visit; want it detached and no-cache:\n%s", vendor)
	}
	if strings.Contains(vendor, "max-age") || strings.Contains(vendor, "immutable") {
		t.Errorf("/vendor/* is kept without asking, past a deploy that changes an unversioned file:\n%s", vendor)
	}
}

// cspDirectives is the policy as a browser reads it: each directive and the
// sources it names, in order.
func cspDirectives(t *testing.T, policy string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, d := range strings.Split(policy, ";") {
		f := strings.Fields(d)
		if len(f) == 0 {
			continue
		}
		if _, dup := out[f[0]]; dup {
			t.Fatalf("the policy names %s twice; a browser keeps only the first", f[0])
		}
		out[f[0]] = f[1:]
	}
	return out
}

// Nothing is fetched unless the policy names it: injected markup can neither
// load from nor send to anywhere the page does not already use. Each
// directive is set to what the page uses (internal/client/web) and no more.
func TestViewerPolicyAllowsOnlyWhatThePageUses(t *testing.T) {
	got := cspDirectives(t, viewerCSP)
	want := map[string]string{
		"default-src":  "'none'",
		"connect-src":  "'self'",
		"img-src":      "'self' data: blob:",
		"style-src":    "'self' 'unsafe-inline'", // 'self': the terminal's stylesheet (web/vendor)
		"font-src":     "'self'",                 // the tour's fonts (web/vendor)
		"worker-src":   "'self'",
		"frame-src":    "'self' blob:", // blob: a previewed PDF; 'self': the voice frame (web/voice)
		"manifest-src": "'self'",
		"object-src":   "'none'",
		"base-uri":     "'none'",
		"form-action":  "'self'",
	}
	for d, w := range want {
		if g, ok := got[d]; !ok {
			t.Errorf("the policy has no %s (want %q)", d, w)
		} else if strings.Join(g, " ") != w {
			t.Errorf("%s is %q, want %q", d, strings.Join(g, " "), w)
		}
	}
	// Every source the page reaches is named: a whole scheme or host would
	// let injected markup reach anywhere on it.
	for d, srcs := range got {
		for _, s := range srcs {
			if s == "*" || strings.HasSuffix(s, ":") && s != "data:" && s != "blob:" || strings.Contains(s, "*") {
				t.Errorf("%s allows %s, a whole scheme or wildcard", d, s)
			}
			if strings.HasPrefix(s, "https://") && !strings.Contains(strings.TrimPrefix(s, "https://"), "/") {
				t.Errorf("%s allows the whole host %s", d, s)
			}
		}
	}
}
