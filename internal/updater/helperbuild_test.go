// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func helperArchive(t *testing.T, name string, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func sumHex(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// The helper is taken from beside the release's own reminal build, in the
// same place: the same host and folder, the helper's archive name.
func TestHelperBuildIsBesideTheReleasesOwnBuild(t *testing.T) {
	b, err := helperBuildBeside(context.Background(), Build{URL: "https://github.com/o/r/releases/download/v1.2.3/reminal_1.2.3_windows_amd64.tar.gz"}, "v1.2.3", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://github.com/o/r/releases/download/v1.2.3/reminal-helper_1.2.3_windows_amd64.tar.gz"; b.URL != want || b.SHA256 != "" {
		t.Fatalf("got %+v, want %s and no digest (the public line publishes none)", b, want)
	}
}

// A channel with digests (a manifest channel) has one for the helper too,
// beside it; with none there, nothing is downloaded.
func TestHelperBuildNeedsADigestWhereTheChannelPublishesThem(t *testing.T) {
	arch := helperArchive(t, HelperExe, []byte("MZ helper"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/downloads/reminal-helper_3.2.1_windows_arm64.tar.gz.sha256":
			w.Write([]byte(sumHex(arch) + "  reminal-helper_3.2.1_windows_arm64.tar.gz\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	withDigest := Build{URL: srv.URL + "/downloads/reminal_3.2.1_windows_arm64.tar.gz", SHA256: strings.Repeat("a", 64)}
	b, err := helperBuildBeside(context.Background(), withDigest, "v3.2.1", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if b.URL != srv.URL+"/downloads/reminal-helper_3.2.1_windows_arm64.tar.gz" || b.SHA256 != sumHex(arch) {
		t.Fatalf("got %+v", b)
	}
	if _, err := helperBuildBeside(context.Background(), withDigest, "v9.9.9", "arm64"); err == nil {
		t.Fatal("a helper with no digest published was taken")
	}
}

// A download that is not the one the channel named is refused, and nothing
// is written.
func TestFetchHelperRefusesADigestMismatch(t *testing.T) {
	arch := helperArchive(t, HelperExe, []byte("MZ helper"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(arch) }))
	defer srv.Close()
	dir := t.TempDir()
	if _, err := FetchHelper(Build{URL: srv.URL + "/h.tar.gz", SHA256: strings.Repeat("0", 64)}, dir); err == nil || !strings.Contains(err.Error(), "not the one that was published") {
		t.Fatalf("a mismatched digest: %v", err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("a refused download left %v", ents)
	}
	p, err := FetchHelper(Build{URL: srv.URL + "/h.tar.gz", SHA256: sumHex(arch)}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != "MZ helper" || filepath.Base(p) != HelperExe {
		t.Fatalf("unpacked %s: %q", p, got)
	}
}

// A rig's archive URL needs its digest beside it.
func TestHelperBuildAtNeedsItsDigest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/h.tar.gz.sha256" {
			w.Write([]byte(strings.Repeat("b", 64) + "  h.tar.gz\n"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	b, err := HelperBuildAt(context.Background(), srv.URL+"/h.tar.gz")
	if err != nil || b.URL != srv.URL+"/h.tar.gz" || b.SHA256 != strings.Repeat("b", 64) {
		t.Fatalf("got %+v %v", b, err)
	}
	if _, err := HelperBuildAt(context.Background(), srv.URL+"/none.tar.gz"); err == nil {
		t.Fatal("an archive with no digest was taken")
	}
}

// An archive without the helper's program is no helper.
func TestUnpackHelperNeedsTheProgram(t *testing.T) {
	a := filepath.Join(t.TempDir(), "x.tar.gz")
	if err := os.WriteFile(a, helperArchive(t, "reminal.exe", []byte("MZ")), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := UnpackHelper(a, t.TempDir()); err == nil {
		t.Fatal("an archive with no helper was unpacked")
	}
}
