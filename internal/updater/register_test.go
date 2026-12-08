// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package updater

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The tests' bundles live in temp folders: none of them is registered with
// the LaunchServices of the Mac running the tests (each would stay listed
// there), save where a test watches the registration itself.
func init() { registerBundle = func(string) {} }

// An update that replaces reminal.app registers the new bundle with
// LaunchServices before it returns, so before the background service is
// started from it. A process started from a bundle LaunchServices has not
// registered yet is taken by macOS for a bare executable: its screen
// recording is asked for, and refused, as a second "reminal" with no icon,
// while the grant the app holds goes unused.
func TestAnUpdatedBundleIsRegisteredBeforeItIsUsed(t *testing.T) {
	tmp := t.TempDir()
	appRoot := filepath.Join(tmp, "reminal.app")
	old := filepath.Join(appRoot, "Contents", "MacOS")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "reminal"), []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, d := range []string{"reminal.app/", "reminal.app/Contents/", "reminal.app/Contents/MacOS/"} {
		_ = tw.WriteHeader(&tar.Header{Name: d, Typeflag: tar.TypeDir, Mode: 0o755})
	}
	body := "new"
	_ = tw.WriteHeader(&tar.Header{Name: "reminal.app/Contents/MacOS/reminal", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(body))})
	_, _ = tw.Write([]byte(body))
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	var registered []string
	was := registerBundle
	registerBundle = func(app string) {
		b, _ := os.ReadFile(filepath.Join(app, "Contents", "MacOS", "reminal"))
		registered = append(registered, app+": "+string(b))
	}
	t.Cleanup(func() { registerBundle = was })

	if err := applyBundle(tar.NewReader(&buf), appRoot); err != nil {
		t.Fatal(err)
	}
	if want := appRoot + ": new"; len(registered) != 1 || registered[0] != want {
		t.Fatalf("registered %q, want once, the new bundle in place: %q", registered, want)
	}
}
