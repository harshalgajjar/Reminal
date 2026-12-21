// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package session

import (
	"os"
	"testing"
	"time"
)

// The sessions this machine runs as another user (OtherActive) are its
// sessions too: listed after this user's own, found by id, running — never
// taken for gone, where a restore would bring one back a second time. One
// of the same id as this user's own is this user's.
func TestTheSessionsRunAsAnotherUserAreThisMachines(t *testing.T) {
	isolateHome(t)
	was := OtherActive
	t.Cleanup(func() { OtherActive = was })
	if err := WriteActive(Active{ID: "MINE2345", PID: os.Getpid(), PIN: "111111", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	OtherActive = func() []Active {
		return []Active{
			{ID: "OTHR2345", PID: os.Getpid(), PIN: "222222", StartedAt: time.Now()},
			{ID: "MINE2345", PID: os.Getpid(), PIN: "999999", StartedAt: time.Now()},
		}
	}
	recs, err := ReadAllActive()
	if err != nil {
		t.Fatal(err)
	}
	pins := map[string]string{}
	for _, r := range recs {
		pins[r.ID] = r.PIN
	}
	if len(recs) != 2 || pins["MINE2345"] != "111111" || pins["OTHR2345"] != "222222" {
		t.Fatalf("listed %+v, want this user's own and the other user's, this user's winning its id", pins)
	}
	a, err := ReadActiveByID("OTHR2345")
	if err != nil || a.PIN != "222222" {
		t.Fatalf("by id: %+v %v", a, err)
	}
	if got := ActiveState("OTHR2345"); got != Running {
		t.Fatalf("its state: %v, want Running", got)
	}
	if _, err := ReadActiveByID("NONE2345"); err == nil {
		t.Fatal("a session neither has was found")
	}
	if got := ActiveState("NONE2345"); got != Gone {
		t.Fatalf("a session neither has: %v, want Gone", got)
	}
}

// With no records folder of this user's own (this user has run no session
// here), the sessions this machine runs as another user are still listed.
func TestTheSessionsRunAsAnotherUserAreListedWithoutThisUsersFolder(t *testing.T) {
	dir := isolateHome(t)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the records folder is there before the test: %v", err)
	}
	was := OtherActive
	t.Cleanup(func() { OtherActive = was })
	OtherActive = func() []Active {
		return []Active{{ID: "OTHR2345", PID: os.Getpid(), PIN: "222222", StartedAt: time.Now()}}
	}
	recs, err := ReadAllActive()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].ID != "OTHR2345" || recs[0].PIN != "222222" {
		t.Fatalf("listed %+v, want the other user's session", recs)
	}
}
