// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package session

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// Records whose PIN cannot be opened are asked of their sessions at the
// same time: eight sessions that each take half a second to answer are all
// read in well under the four seconds one after another would take, each
// with its own answer, and a record whose PIN opens is not asked.
func TestReadAllActiveAsksForPINsAtOnce(t *testing.T) {
	isolateHome(t)
	was := PINFromSession
	t.Cleanup(func() { PINFromSession = was })
	asked := make(chan int, 16)
	PINFromSession = func(pid int) string {
		asked <- pid
		time.Sleep(500 * time.Millisecond)
		return "135790"
	}
	for i := 0; i < 8; i++ {
		if err := WriteActive(Active{ID: fmt.Sprintf("ASKP%04d", i), PID: os.Getpid(), StartedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := WriteActive(Active{ID: "OPENS234", PID: os.Getpid(), PIN: "246810", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	recs, err := ReadAllActive()
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("eight PINs took %v, want them asked at once", took)
	}
	if len(recs) != 9 {
		t.Fatalf("%d records, want 9", len(recs))
	}
	for _, r := range recs {
		want := "135790"
		if r.ID == "OPENS234" {
			want = "246810"
		}
		if r.PIN != want {
			t.Errorf("%s: PIN %q, want %q", r.ID, r.PIN, want)
		}
	}
	if n := len(asked); n != 8 {
		t.Errorf("sessions asked %d times, want 8 (not the one whose PIN opened)", n)
	}
}
