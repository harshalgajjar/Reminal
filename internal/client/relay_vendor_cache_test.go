// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// vendorGet asks the relay for p, with the request headers given, and
// returns the answer and its body as sent (not unpacked).
func vendorGet(t *testing.T, srv *httptest.Server, p string, hdr map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest("GET", srv.URL+p, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	// Go's client would ask for gzip and undo it by itself: asked by hand.
	resp, err := (&http.Transport{DisableCompression: true}).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, body
}

// A vendored file whose name carries its version is kept a year, as the
// Worker keeps it: a new version is a new name.
func TestTheRelayKeepsVersionedVendorFiles(t *testing.T) {
	srv := httptest.NewServer(relayMux())
	defer srv.Close()
	for _, p := range []string{"/vendor/xterm-5.5.0.min.js", "/vendor/xterm-addon-search-0.15.0.min.js", "/vendor/qrcode-1.0.0.min.js", "/vendor/geist-1.3.1-mono-variable.woff2"} {
		resp, _ := vendorGet(t, srv, p, map[string]string{"Accept-Encoding": "gzip"})
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: %d", p, resp.StatusCode)
			continue
		}
		if got := resp.Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Errorf("%s: Cache-Control %q, want the Worker's immutable one", p, got)
		}
	}
}

// A vendored file whose name stays when it changes is asked again each time
// (no-cache), with an ETag: unchanged, it answers 304 with no body, in each
// encoding the browser takes.
func TestTheRelayRevalidatesUnversionedVendorFiles(t *testing.T) {
	srv := httptest.NewServer(relayMux())
	defer srv.Close()
	const p = "/vendor/ristretto255.js"
	want, _ := webIndex.ReadFile("web/vendor/ristretto255.js")
	for _, ae := range []string{"", "gzip"} {
		resp, body := vendorGet(t, srv, p, map[string]string{"Accept-Encoding": ae})
		if resp.StatusCode != http.StatusOK || len(body) == 0 {
			t.Fatalf("%s (Accept-Encoding %q): %d, %d bytes", p, ae, resp.StatusCode, len(body))
		}
		if ae == "gzip" {
			zr, err := gzip.NewReader(bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			body, _ = io.ReadAll(zr)
		}
		if !bytes.Equal(body, want) {
			t.Fatalf("%s (Accept-Encoding %q): body differs from the embedded file", p, ae)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-cache" {
			t.Errorf("%s (Accept-Encoding %q): Cache-Control %q, want no-cache", p, ae, got)
		}
		tag := resp.Header.Get("ETag")
		if !strings.HasPrefix(tag, `"`) || !strings.HasSuffix(tag, `"`) || len(tag) < 10 {
			t.Fatalf("%s (Accept-Encoding %q): ETag %q, want a strong quoted tag", p, ae, tag)
		}
		again, body2 := vendorGet(t, srv, p, map[string]string{"Accept-Encoding": ae, "If-None-Match": tag})
		if again.StatusCode != http.StatusNotModified || len(body2) != 0 {
			t.Errorf("%s (Accept-Encoding %q) If-None-Match %s: %d, %d bytes, want 304 and no body", p, ae, tag, again.StatusCode, len(body2))
		}
		if again.Header.Get("ETag") != tag || again.Header.Get("Cache-Control") != "no-cache" || again.Header.Get("Vary") != "Accept-Encoding" {
			t.Errorf("%s 304: ETag %q, Cache-Control %q, Vary %q", p, again.Header.Get("ETag"), again.Header.Get("Cache-Control"), again.Header.Get("Vary"))
		}
	}
	// The two encodings are different bytes, so different tags.
	plain, _ := vendorGet(t, srv, p, nil)
	gz, _ := vendorGet(t, srv, p, map[string]string{"Accept-Encoding": "gzip"})
	if plain.Header.Get("ETag") == gz.Header.Get("ETag") {
		t.Errorf("identity and gzip share ETag %q", plain.Header.Get("ETag"))
	}
}

// The control: a tag the file does not have (it changed) gets the file.
func TestTheRelaySendsAChangedUnversionedVendorFile(t *testing.T) {
	srv := httptest.NewServer(relayMux())
	defer srv.Close()
	const p = "/vendor/ristretto255.js"
	want, _ := webIndex.ReadFile("web/vendor/ristretto255.js")
	resp, body := vendorGet(t, srv, p, map[string]string{"If-None-Match": `"0000000000000000"`})
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, want) {
		t.Fatalf("%s with a stale tag: %d, %d bytes, want 200 and its %d", p, resp.StatusCode, len(body), len(want))
	}
	if resp.Header.Get("ETag") == "" || resp.Header.Get("ETag") == `"0000000000000000"` {
		t.Errorf("%s with a stale tag: ETag %q", p, resp.Header.Get("ETag"))
	}
}
