// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package updater

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// HelperExe is the Windows full-control helper's program, as its release
// archive holds it.
const HelperExe = "reminal-helper.exe"

// helperMaxBytes bounds the helper's program as it is unpacked: it is a
// few MB, and an archive that claims more is not one of ours.
const helperMaxBytes = 256 << 20

// HelperBuild is where the release tagged tag keeps the Windows full-control
// helper for goarch: beside that release's own reminal build, in the same
// place the channel names for it, as reminal-helper_<version>_windows_<arch>.tar.gz.
// So the helper comes from exactly where this build's own upgrades come from:
// GitHub's release for the public line, a manifest's origin for a manifest
// channel.
//
// A channel that publishes digests (a manifest channel: every build in its
// manifest has one) publishes the helper's beside its archive, as <archive>.sha256, and then a
// digest is required: the download is checked against it as an upgrade's is.
func HelperBuild(ctx context.Context, tag, goarch string) (Build, error) {
	b, err := channel.Build(ctx, tag, "windows", goarch)
	if err != nil {
		return Build{}, err
	}
	return helperBuildBeside(ctx, b, tag, goarch)
}

// helperBuildBeside is the helper's build next to reminal's build b.
func helperBuildBeside(ctx context.Context, b Build, tag, goarch string) (Build, error) {
	if b.URL == "" {
		return Build{}, errNoAssetForPlatform
	}
	u, err := url.Parse(b.URL)
	if err != nil || u.Host == "" {
		return Build{}, fmt.Errorf("the release's build URL %q is not a URL", b.URL)
	}
	name := fmt.Sprintf("reminal-helper_%s_windows_%s.tar.gz", strings.TrimPrefix(strings.TrimSpace(tag), "v"), goarch)
	u.Path = path.Join(path.Dir(u.Path), name)
	u.RawPath, u.RawQuery, u.Fragment = "", "", ""
	hb := Build{URL: u.String()}
	if strings.TrimSpace(b.SHA256) == "" {
		return hb, nil // a channel with no digests (the public line): none for the helper either
	}
	sum, err := fetchDigest(ctx, hb.URL+".sha256")
	if err != nil {
		return Build{}, fmt.Errorf("the release gives no usable SHA-256 for its helper (%v): nothing was installed", err)
	}
	hb.SHA256 = sum
	return hb, nil
}

// HelperBuildAt is a helper archive at u (a test rig's), with the digest
// published beside it as <u>.sha256, which is required.
func HelperBuildAt(ctx context.Context, u string) (Build, error) {
	sum, err := fetchDigest(ctx, u+".sha256")
	if err != nil {
		return Build{}, fmt.Errorf("no usable SHA-256 beside the helper archive (%v): nothing was installed", err)
	}
	return Build{URL: u, SHA256: sum}, nil
}

// fetchDigest reads a published "<sha256>  <file>" line.
func fetchDigest(ctx context.Context, u string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, httpTimeoutInteractive)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", u, resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(raw))
	if len(f) == 0 || !sha256Hex.MatchString(strings.ToLower(f[0])) {
		return "", errors.New("not a SHA-256")
	}
	return strings.ToLower(f[0]), nil
}

// FetchHelper downloads the helper's build b, as an upgrade downloads
// reminal's (fetchBuild: whole, and checked against its digest when there is
// one), and writes its program into dir, which must be new and empty.
// Returns the program's path.
func FetchHelper(b Build, dir string) (string, error) {
	f, err := fetchBuild(b)
	if err != nil {
		return "", err
	}
	defer discardBuild(f)
	return unpackHelper(f, dir)
}

// UnpackHelper writes the helper's program from a release archive already on
// disk (a test machine's own build) into dir. No digest: the caller checks
// the program's signature, as it does a download's.
func UnpackHelper(archive, dir string) (string, error) {
	f, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return unpackHelper(f, dir)
}

func unpackHelper(r io.Reader, dir string) (string, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return "", fmt.Errorf("gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return "", errors.New(HelperExe + " is not in the archive")
		}
		if err != nil {
			return "", fmt.Errorf("tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != HelperExe {
			continue
		}
		if hdr.Size <= 0 || hdr.Size > helperMaxBytes {
			return "", fmt.Errorf("%s in the archive is %d bytes: not one of ours", HelperExe, hdr.Size)
		}
		dst := filepath.Join(dir, HelperExe)
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
		if err != nil {
			return "", err
		}
		_, err = io.Copy(out, io.LimitReader(tr, helperMaxBytes))
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(dst)
			return "", err
		}
		return dst, nil
	}
}
