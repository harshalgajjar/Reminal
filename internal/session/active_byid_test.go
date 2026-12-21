// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package session

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// ReadActiveStateByID gives what finding id (any case) in ReadAllActive
// gave: a running record; none for a process gone or a PID taken again (its
// record removed); this user's own before one run as another user, which is
// found when this user has none running; the first started of two whose ids
// differ only in case. And it asks no session for its PIN.
func TestReadActiveStateByIDIsWhatTheListGave(t *testing.T) {
	self := os.Getpid()
	selfStart, selfStartOK := procStartTime(self)
	now := time.Now()
	type rec struct {
		a     Active
		other bool // run as another user (OtherActive)
	}
	cases := []struct {
		name  string
		recs  []rec
		id    string
		found string // PIN of the record it finds, "" for none
	}{
		{"running", []rec{{a: Active{ID: "LIVE2345", PID: self, PIN: "111111", StartedAt: now}}}, "LIVE2345", "111111"},
		{"any case", []rec{{a: Active{ID: "CASE2345", PID: self, PIN: "111111", StartedAt: now}}}, "case2345", "111111"},
		{"process gone", []rec{{a: Active{ID: "DEAD2345", PID: deadPID(t), PIN: "111111", StartedAt: now}}}, "DEAD2345", ""},
		{"PID taken again", []rec{{a: Active{ID: "REUS2345", PID: self, PIN: "111111", StartedAt: selfStart.Add(-2 * time.Hour)}}}, "REUS2345", ""},
		{"another user's", []rec{{a: Active{ID: "OTHR2345", PID: self, PIN: "222222", StartedAt: now}, other: true}}, "othr2345", "222222"},
		{"own before another user's", []rec{
			{a: Active{ID: "BOTH2345", PID: self, PIN: "111111", StartedAt: now}},
			{a: Active{ID: "both2345", PID: self, PIN: "222222", StartedAt: now.Add(-time.Hour)}, other: true},
		}, "BOTH2345", "111111"},
		{"own gone, another user's", []rec{
			{a: Active{ID: "GONE2345", PID: deadPID(t), PIN: "111111", StartedAt: now}},
			{a: Active{ID: "GONE2345", PID: self, PIN: "222222", StartedAt: now}, other: true},
		}, "GONE2345", "222222"},
		{"first started", []rec{
			{a: Active{ID: "FIRST234", PID: self, PIN: "111111", StartedAt: now}},
			{a: Active{ID: "first234", PID: self, PIN: "333333", StartedAt: now.Add(-time.Minute)}},
		}, "First234", "333333"},
		{"none", []rec{{a: Active{ID: "LIVE2345", PID: self, PIN: "111111", StartedAt: now}}}, "NONE2345", ""},
	}
	wasPIN, wasOther := PINFromSession, OtherActive
	t.Cleanup(func() { PINFromSession, OtherActive = wasPIN, wasOther })
	asked := 0
	PINFromSession = func(int) string { asked++; return "999999" }
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "PID taken again" && !selfStartOK {
				t.Skip("no process start times here")
			}
			isolateHome(t)
			write := func() {
				var others []Active
				for _, r := range c.recs {
					if r.other {
						others = append(others, r.a)
					} else if err := WriteActive(r.a); err != nil {
						t.Fatal(err)
					}
				}
				OtherActive = func() []Active { return append([]Active(nil), others...) }
			}
			write()
			var want *Active
			list, err := ReadAllActive()
			if err != nil {
				t.Fatal(err)
			}
			for i := range list {
				if strings.EqualFold(list[i].ID, c.id) {
					want = &list[i]
					break
				}
			}
			write()
			asked = 0 // the list may ask; reading by id must not
			got, ok := ReadActiveStateByID(c.id)
			if ok != (want != nil) || (ok && !reflect.DeepEqual(got, *want)) {
				t.Fatalf("by id: %+v %v; the list gave %+v", got, ok, want)
			}
			if pin := map[bool]string{true: got.PIN}[ok]; pin != c.found {
				t.Fatalf("found PIN %q, want %q", pin, c.found)
			}
			if asked != 0 {
				t.Fatalf("a session was asked for its PIN %d times", asked)
			}
		})
	}
}
