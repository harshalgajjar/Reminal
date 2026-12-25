// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// An install run over a remote session (or as SYSTEM in session 0) has
// installed everything; only the pairing code can't be shown there. It
// succeeds and says where to pair, instead of failing with pair's refusal.
func TestRemoteInstallSucceedsAndSaysWhereToPair(t *testing.T) {
	var out bytes.Buffer
	err := FinishInstall(func() error { return fmt.Errorf("pair: %w", ErrNotAtComputer) }, "DESK-1", &out)
	if err != nil {
		t.Fatalf("remote install: got %v, want success", err)
	}
	want := "Installed. Full control is set up on DESK-1, but no device can use it yet.\n" +
		"The pairing code shows only at the computer itself, not over a remote session.\n" +
		"At DESK-1, open PowerShell as administrator and run:\n" +
		"  reminal-helper pair\n" +
		"Then type the code it shows into Full control in the Host menu on your device.\n"
	if out.String() != want {
		t.Fatalf("remote install said:\n%s\nwant:\n%s", out.String(), want)
	}
}

// At the console the install still ends with the code, and pair's other
// failures still fail the install.
func TestConsoleInstallStillShowsTheCode(t *testing.T) {
	var out bytes.Buffer
	err := FinishInstall(func() error { fmt.Fprintln(&out, "Pairing code for dv_x: ABCD-EFGH"); return nil }, "DESK-1", &out)
	if err != nil || !strings.Contains(out.String(), "Pairing code for dv_x: ABCD-EFGH") || strings.Contains(out.String(), "Installed.") {
		t.Fatalf("console install: err %v, said %q", err, out.String())
	}
	other := errors.New("the helper is not installed")
	out.Reset()
	if err := FinishInstall(func() error { return other }, "DESK-1", &out); !errors.Is(err, other) || out.Len() != 0 {
		t.Fatalf("other pair failure: err %v, said %q", err, out.String())
	}
}
