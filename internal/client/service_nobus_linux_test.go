// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// fakeManagerStartFails puts a systemctl on PATH whose `enable --now` makes
// the enable link and then fails to start the unit, as on a host with
// systemctl and no user bus; `show-environment` (does a user manager answer
// at all?) exits 0 when managerAnswers.
func fakeManagerStartFails(t *testing.T, home string, managerAnswers bool) {
	t.Helper()
	bin := t.TempDir()
	wants := filepath.Join(home, ".config", "systemd", "user", "default.target.wants")
	show := 1
	if managerAnswers {
		show = 0
	}
	sc := "#!/bin/sh\n" +
		"case \" $* \" in\n" +
		"  *' show-environment '*) exit " + strconv.Itoa(show) + " ;;\n" +
		"  *' enable '*) mkdir -p '" + wants + "' && ln -sf ../" + daemonUnit + " '" + wants + "/" + daemonUnit + "'; echo 'Failed to connect to bus: No medium found' >&2; exit 1 ;;\n" +
		"esac\n" +
		"exit 0\n"
	sudo := "#!/bin/sh\nshift 2\nexec \"$@\"\n"
	for name, body := range map[string]string{"systemctl": sc, "loginctl": "#!/bin/sh\nexit 0\n", "sudo": sudo} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Enabled, then no user manager to start it: the link and the unit go, and
// the error says why (ErrNoServiceManager), so the machine is not counted as
// having a service that nothing will ever run.
func TestAUnitNoManagerCanStartIsTakenOut(t *testing.T) {
	u := homeUser(t)
	fakeManagerStartFails(t, u.HomeDir, false)
	err := installService("/opt/reminal/reminal", u)
	if !errors.Is(err, ErrNoServiceManager) {
		t.Fatalf("error %v, want ErrNoServiceManager", err)
	}
	if serviceInstalled(u) {
		t.Error("a unit no manager can start counts as installed")
	}
	dir := filepath.Join(u.HomeDir, ".config", "systemd", "user")
	for _, p := range []string{filepath.Join(dir, daemonUnit), filepath.Join(dir, "default.target.wants", daemonUnit)} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s left behind: %v", p, err)
		}
	}
}

// A manager that answered but could not start the unit keeps it: the
// service is installed, not running, and the manager tries again.
func TestAUnitAManagerCouldNotStartIsKept(t *testing.T) {
	u := homeUser(t)
	fakeManagerStartFails(t, u.HomeDir, true)
	err := installService("/opt/reminal/reminal", u)
	if err == nil {
		t.Fatal("a failed start reported no error")
	}
	if errors.Is(err, ErrNoServiceManager) {
		t.Errorf("a manager that answered was taken for none: %v", err)
	}
	if !serviceInstalled(u) {
		t.Error("an enabled unit whose manager answered does not count as installed")
	}
	// Said to the person as one line, in the system's words.
	var se *ServiceStartError
	if !errors.As(err, &se) || se.Reason != "Failed to connect to bus: No medium found" {
		t.Errorf("error %v: want a ServiceStartError with the manager's line as its reason", err)
	}
}
