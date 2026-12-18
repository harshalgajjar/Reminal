// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"reflect"
	"testing"
	"time"

	"reminal/internal/session"
)

// Amp resumes a thread by its id (amp threads continue <id>); with none
// known, the last one here (--last), since a bare continue opens its picker.
func TestResumePlanAmp(t *testing.T) {
	useHelp(t)
	t0 := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	const thread = "T-0b0f8f5e-2a4c-4f39-9a51-6f1d2e3c4b5a"
	r := session.Restore{ID: "AMPRES01", Fg: "amp", FgArgs: []string{"amp"}, Cwd: "/w", Conv: thread, ConvSince: t0}
	if argv, note := resumePlan(r, []session.Restore{r}); !reflect.DeepEqual(argv, []string{"amp", "threads", "continue", thread}) || note != "" {
		t.Errorf("by id: got %q %q", argv, note)
	}
	r.Conv = ""
	if argv, _ := resumePlan(r, []session.Restore{r}); !reflect.DeepEqual(argv, []string{"amp", "threads", "continue", "--last"}) {
		t.Errorf("latest: got %q", argv)
	}
	peer := session.Restore{ID: "AMPRES02", Fg: "amp", FgArgs: []string{"amp"}, Cwd: "/w"}
	if argv, note := resumePlan(r, []session.Restore{r, peer}); !reflect.DeepEqual(argv, []string{"amp", "threads", "continue"}) || note == "" {
		t.Errorf("shared folder: got %q %q, want the picker and a note", argv, note)
	}
}
