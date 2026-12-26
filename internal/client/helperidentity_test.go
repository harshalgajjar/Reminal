// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"runtime/debug"
	"strings"
	"testing"
)

func testBuild(path string, settings ...string) *debug.BuildInfo {
	b := &debug.BuildInfo{Path: path}
	for i := 0; i+1 < len(settings); i += 2 {
		b.Settings = append(b.Settings, debug.BuildSetting{Key: settings[i], Value: settings[i+1]})
	}
	return b
}

const testSelfPath = "reminal/cmd/reminal"

func TestHelperIdentityRightHelperSameVersionPasses(t *testing.T) {
	cand := testBuild(helperMainPath, "-ldflags", "-s -w -X main.version=3.2.100")
	self := testBuild(testSelfPath, "-ldflags", "-s -w -X main.version=3.2.100 -X main.buildDate=2026-12-25T00:00:00Z")
	if err := helperIdentityOK(cand, self, false); err != nil {
		t.Fatalf("the right helper at the same version was refused: %v", err)
	}
}

func TestHelperIdentityReminalItselfFails(t *testing.T) {
	self := testBuild(testSelfPath, "-ldflags", "-X main.version=3.2.100")
	for _, allowDev := range []bool{false, true} {
		err := helperIdentityOK(testBuild(testSelfPath, "-ldflags", "-X main.version=3.2.100"), self, allowDev)
		if err == nil || !strings.Contains(err.Error(), "not reminal's full-control helper") {
			t.Fatalf("allowDev=%v: reminal itself as the helper: %v", allowDev, err)
		}
	}
	if err := helperIdentityOK(nil, self, true); err == nil {
		t.Fatal("no build info at all passed as the helper")
	}
}

func TestHelperIdentityOlderVersionFails(t *testing.T) {
	cand := testBuild(helperMainPath, "-ldflags", "-X main.version=3.2.90")
	self := testBuild(testSelfPath, "-ldflags", "-X main.version=3.2.100")
	err := helperIdentityOK(cand, self, true)
	if err == nil || err.Error() != "that helper is version 3.2.90, this reminal is 3.2.100: nothing was installed" {
		t.Fatalf("an older helper: %v", err)
	}
}

func TestHelperIdentityMissingVersionOnlyWithAllowDev(t *testing.T) {
	self := testBuild(testSelfPath)
	if err := helperIdentityOK(testBuild(helperMainPath), self, false); err == nil {
		t.Fatal("a helper with no version passed without allowDev")
	}
	if err := helperIdentityOK(testBuild(helperMainPath), self, true); err != nil {
		t.Fatalf("a dev helper for a dev reminal with allowDev: %v", err)
	}
	// One side stamped, the other not: never equal, even with allowDev.
	stamped := testBuild(testSelfPath, "-ldflags", "-X main.version=3.2.100")
	if err := helperIdentityOK(testBuild(helperMainPath), stamped, true); err == nil {
		t.Fatal("an unstamped helper passed for a stamped reminal")
	}
}

// -trimpath records no -ldflags: the commit both were built from decides.
func TestHelperIdentityTrimpathFallsBackToRevision(t *testing.T) {
	self := testBuild(testSelfPath, "-trimpath", "true", "vcs.revision", "aaaaaaaaaaaaaaaaaaaa", "vcs.modified", "true")
	same := testBuild(helperMainPath, "-trimpath", "true", "vcs.revision", "aaaaaaaaaaaaaaaaaaaa", "vcs.modified", "false")
	if err := helperIdentityOK(same, self, false); err != nil {
		t.Fatalf("a helper from the same commit: %v", err)
	}
	older := testBuild(helperMainPath, "-trimpath", "true", "vcs.revision", "bbbbbbbbbbbbbbbbbbbb")
	err := helperIdentityOK(older, self, true)
	if err == nil || !strings.Contains(err.Error(), "built from bbbbbbbbbbbb, this reminal from aaaaaaaaaaaa") {
		t.Fatalf("a helper from another commit: %v", err)
	}
	if err := helperIdentityOK(testBuild(helperMainPath, "-trimpath", "true"), self, false); err == nil {
		t.Fatal("a helper with no revision passed without allowDev")
	}
}

func TestStampedVersionForms(t *testing.T) {
	for _, c := range [][2]string{
		{"-s -w -X main.version=3.2.1", "3.2.1"},
		{"-X=main.version=3.2.2 -X main.buildDate=x", "3.2.2"},
		{"--X main.version=3.2.3", "3.2.3"},
		{"--X=main.version=3.2.4", "3.2.4"},
		{`-X "main.version=3.2.5"`, "3.2.5"},
		{`'-X=main.version=3.2.6'`, "3.2.6"},
		{"-X main.version=1 -X main.version=2", "2"},
		{"-X main.commit=abc -X reminal/x.version=9", ""},
		{"-s -w", ""},
		{"-X", ""},
		{"-X main.versionx=1", ""},
	} {
		if got := stampedVersion(testBuild(helperMainPath, "-ldflags", c[0])); got != c[1] {
			t.Errorf("stampedVersion(%q) = %q, want %q", c[0], got, c[1])
		}
	}
	if got := stampedVersion(testBuild(helperMainPath)); got != "" {
		t.Errorf("no -ldflags: %q", got)
	}
}

// The real file check: this test binary is not the helper, whatever the
// signer says.
func TestVerifyHelperIdentityRefusesOtherProgram(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	signer := func(string) (signerInfo, error) { return signerInfo{}, nil }
	err = verifyHelperIdentity(signer, self, self, true)
	if err == nil || !strings.Contains(err.Error(), "not reminal's full-control helper") {
		t.Fatalf("the test binary as the helper: %v", err)
	}
	if err := verifyHelperIdentity(signer, self, self+".missing", true); err == nil {
		t.Fatal("a missing file passed as the helper")
	}
}
