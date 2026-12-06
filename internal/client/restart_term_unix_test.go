// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"os"
	"testing"
)

// The handed-over input is read once and taken out of the environment, with
// the other resume variables, so nothing the agent starts inherits it: also
// when the resume itself fails.
func TestTheHandOverLeavesTheEnvironment(t *testing.T) {
	t.Setenv(envResume, "1")
	t.Setenv(envResumeSessionID, "ABCD1234")
	t.Setenv(envResumePIN, "123456")
	t.Setenv(envResumePinHash, "x")
	t.Setenv(envResumePTYFD, "not a number")
	t.Setenv(envResumeTerm, "eyJlIjoidGFnIn0")
	if _, err := LoadResumeState(); err == nil {
		t.Fatal("a resume with no usable pty was taken")
	}
	if v, ok := os.LookupEnv(envResumeTerm); ok {
		t.Fatalf("%s is still in the environment (%q)", envResumeTerm, v)
	}
}
