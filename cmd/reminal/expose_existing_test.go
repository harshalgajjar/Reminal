// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"reminal/internal/session"
)

// TestExposeOverAPublicShareRefusesAPinRequest covers the silent downgrade:
// `reminal expose N --public` is running, and `reminal expose N` (a PIN-guarded
// share) must not hand back the public link with exit 0 — a caller could pass
// it on as protected when anyone with the link can reach the port. A same-mode
// (public over public) ask is still fine and just reports the existing share.
func TestExposeOverAPublicShareRefusesAPinRequest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// A live public port forward for 8080 (no PIN), owned by this test process.
	if err := session.WriteActive(session.Active{
		ID:        "PORT8080",
		PID:       os.Getpid(),
		StartedAt: time.Now(),
		Kind:      session.KindPort,
		Port:      8080,
		OpenURL:   "https://example.test/p/PORT8080",
		// PIN empty == public.
	}); err != nil {
		t.Fatal(err)
	}

	// A PIN-guarded ask over the public share must error (non-zero exit) and
	// say the existing share is public.
	err := runExpose(8080, false, "")
	if err == nil {
		t.Fatal("runExpose(public→pin) returned nil: it silently handed back the public link for a PIN request")
	}
	if msg := err.Error(); !strings.Contains(msg, "publicly") || !strings.Contains(strings.ToLower(msg), "pin") {
		t.Fatalf("error should say the share is already public and has no PIN; got %q", msg)
	}

	// A same-mode (public) ask over the public share is fine: it reports the
	// existing share and exits 0, naming it public.
	out := captureStdout(t, func() {
		if err := runExpose(8080, true, ""); err != nil {
			t.Fatalf("runExpose(public→public) = %v, want nil", err)
		}
	})
	if !strings.Contains(out, "publicly") {
		t.Fatalf("already-exposed line should name the share as public; got %q", out)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	was := os.Stdout
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	os.Stdout = was
	_ = w.Close()
	return <-done
}
