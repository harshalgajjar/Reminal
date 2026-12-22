// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// attr is a tag's value of attribute k ("" for none).
func attr(tag, k string) string {
	m := regexp.MustCompile(`\b` + k + `="([^"]*)"`).FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	return m[1]
}

// The scripts the terminal needs first are asked for from the page's head,
// not only from its end: the page is large, and a browser that met them only
// at its end fetched the page and then its scripts, one after the other. Each
// is asked for at exactly the URL, with the integrity and crossorigin, that
// loads it (or the browser fetches it twice), and the relay serves it.
func TestThePagesHeadPreloadsTheScriptsTheTerminalNeedsFirst(t *testing.T) {
	srv := httptest.NewServer(relayMux())
	defer srv.Close()
	get := func(p string) (*http.Response, []byte) {
		t.Helper()
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, body
	}
	_, body := get("/")
	page := string(body)
	end := strings.Index(page, "</head>")
	if end < 0 {
		t.Fatal("the page has no </head>")
	}
	head := page[:end]

	scripts := map[string]string{} // src -> tag
	for _, tag := range regexp.MustCompile(`<script\b[^>]*\bsrc="[^"]+"[^>]*>`).FindAllString(page, -1) {
		scripts[attr(tag, "src")] = tag
	}
	preloads := map[string]string{} // href -> tag
	for _, tag := range regexp.MustCompile(`<link\b[^>]*\brel="preload"[^>]*>`).FindAllString(head, -1) {
		if attr(tag, "as") != "script" {
			t.Errorf("a preload that is not of a script: %s", tag)
			continue
		}
		preloads[attr(tag, "href")] = tag
	}
	if strings.Contains(page[end:], `rel="preload"`) {
		t.Error("a preload after the head: too late to help")
	}

	// The handshake library is loaded by app.js, by this URL and hash.
	app, _ := webIndex.ReadFile("web/app.js")
	pake := regexp.MustCompile(`const RISTRETTO_URL = '([^']+)';\s*const RISTRETTO_SRI = '([^']+)';`).FindStringSubmatch(string(app))
	if pake == nil {
		t.Fatal("app.js's RISTRETTO_URL and RISTRETTO_SRI are not where this test looks")
	}

	var appSrc string
	for src := range scripts {
		if strings.HasPrefix(src, "/assets/app.") {
			appSrc = src
		}
	}
	if appSrc == "" {
		t.Fatal("the page loads no /assets/app.*.js")
	}
	for _, want := range []string{appSrc, "/vendor/xterm-5.5.0.min.js", pake[1]} {
		if _, ok := preloads[want]; !ok {
			t.Errorf("the head does not preload %s", want)
		}
	}
	for href, tag := range preloads {
		integrity, cors := attr(tag, "integrity"), attr(tag, "crossorigin")
		if href == pake[1] {
			if integrity != pake[2] || cors != "anonymous" {
				t.Errorf("%s: integrity %q crossorigin %q, want the ones app.js loads it with (%q, anonymous)", tag, integrity, cors, pake[2])
			}
		} else if s, ok := scripts[href]; !ok {
			t.Errorf("%s: preloads what no script tag of the page loads", tag)
		} else if integrity != attr(s, "integrity") || cors != attr(s, "crossorigin") {
			t.Errorf("%s: its integrity or crossorigin is not the one of %s", tag, s)
		}
		if strings.Index(page, tag) > strings.Index(page, `<style>`) {
			t.Errorf("%s: after the page's styles, not at the top of its head", tag)
		}
		if resp, b := get(href); resp.StatusCode != http.StatusOK || len(b) == 0 {
			t.Errorf("%s: the relay answers %d, %d bytes", href, resp.StatusCode, len(b))
		}
	}
}

// Every file the page loads as it opens is compressed when the relay's routes
// are made, so the first request for it waits on no compression (at the best
// level, the page and its scripts took a long moment, in the first page load).
func TestTheRelayCompressesWhatThePageLoadsBeforeAnyRequest(t *testing.T) {
	gzipped.Clear()
	relayMux()
	s, page, err := viewer()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"web/index.html"}
	for name := range page.Assets {
		want = append(want, name)
	}
	for _, c := range s.Copy {
		_ = fs.WalkDir(webIndex, "web/"+c, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasPrefix(p, "web/voice/") || strings.HasPrefix(copiedType(p), "image/") {
				return err
			}
			want = append(want, p)
			return nil
		})
	}
	for _, name := range want {
		if _, ok := gzipped.Load(name); !ok {
			t.Errorf("%s is not compressed before a request for it", name)
		}
	}
}
