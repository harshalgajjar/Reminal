// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// daemonStartRecorder is a daemonStarter whose two ways of starting only record
// that they ran, and fail with the given errors.
type daemonStartRecorder struct {
	plainRan, signedInRan bool
}

func (r *daemonStartRecorder) starter(elevated bool, plainErr, signedInErr error) daemonStarter {
	isElevated := func() bool { return elevated }
	plain := func(string) error {
		r.plainRan = true
		return plainErr
	}
	asSignedIn := func(string) error {
		r.signedInRan = true
		return signedInErr
	}
	return daemonStarter{elevated: isElevated, plain: plain, asSignedIn: asSignedIn}
}

// From an administrator terminal the daemon is started as the signed-in user,
// never with our elevated token.
func TestAnElevatedInstallStartsTheDaemonAsTheSignedInUser(t *testing.T) {
	var r daemonStartRecorder
	if err := r.starter(true, nil, nil).start(`C:\reminal.exe`); err != nil {
		t.Fatalf("start: %v", err)
	}
	if r.plainRan {
		t.Error("the daemon was started with the elevated token")
	}
	if !r.signedInRan {
		t.Error("the daemon was not started as the signed-in user")
	}
}

// Every other start of the daemon (a restart, the hand-off after an upgrade)
// goes through the same choice: elevated, only as the signed-in user, and a
// failure is never retried elevated. And no start of it on Windows calls the
// plain spawn directly.
func TestEveryDaemonStartAvoidsTheElevatedToken(t *testing.T) {
	var r daemonStartRecorder
	if err := r.starter(true, nil, errors.New("no shell")).launch(`C:\reminal.exe`); err == nil || r.plainRan || !r.signedInRan {
		t.Fatalf("elevated launch: err %v, plain ran %v, signed-in ran %v", err, r.plainRan, r.signedInRan)
	}
	for _, f := range []string{"service_windows.go", "sig_windows.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if strings.Contains(line, "spawnDetachedDaemon(") && !strings.HasPrefix(line, "func spawnDetachedDaemon(") {
				t.Errorf("%s:%d starts the daemon directly, not through daemonStartNow: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// A daemon that starts elevated in a person's session (an older reminal's
// add owner, or an upgrade an older daemon handed on) steps down; one run as
// SYSTEM or in session 0 is left as it is, and so is an ordinary one. And
// RunDaemon asks it before anything else.
func TestAnElevatedDaemonStepsDown(t *testing.T) {
	for _, c := range []struct {
		elevated, system bool
		session          uint32
		want             bool
	}{
		{true, false, 1, true},
		{true, false, 2, true},
		{false, false, 1, false},
		{true, true, 0, false},
		{true, true, 1, false},
		{true, false, 0, false},
		{true, false, sessionUnknown, true}, // unread session: fails closed
		{true, true, sessionUnknown, false},
	} {
		if got := daemonMustStepDown(c.elevated, c.system, c.session); got != c.want {
			t.Errorf("elevated %v system %v session %d: step down %v, want %v", c.elevated, c.system, c.session, got, c.want)
		}
	}
	src, err := os.ReadFile("daemon.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	body = body[strings.Index(body, "func RunDaemon("):]
	if s, l := strings.Index(body, "stepDownElevatedDaemon()"), strings.Index(body, "adoptDirHostLock()"); s < 0 || s > l {
		t.Fatal("RunDaemon does not step an elevated daemon down before it starts")
	}
}

// When starting as the signed-in user fails, nothing falls back to the
// elevated start: the service is installed, not started, and the person reads
// why in plain words.
func TestAFailedUnelevatedStartNeverFallsBackToElevated(t *testing.T) {
	var r daemonStartRecorder
	cause := errors.New("access is denied")
	err := r.starter(true, nil, cause).start(`C:\reminal.exe`)
	if r.plainRan {
		t.Fatal("a failed unelevated start fell back to the elevated start")
	}
	var se *ServiceStartError
	if !errors.As(err, &se) {
		t.Fatalf("error %v is not a ServiceStartError", err)
	}
	if se.Reason != elevatedStartReason {
		t.Errorf("reason %q, want %q", se.Reason, elevatedStartReason)
	}
	if !errors.Is(err, cause) {
		t.Error("the cause is not kept")
	}
}

// Not elevated, the daemon starts exactly as before: the plain way, and a
// failure says the system's own words.
func TestANonElevatedInstallStartsTheDaemonThePlainWay(t *testing.T) {
	var r daemonStartRecorder
	if err := r.starter(false, nil, nil).start(`C:\reminal.exe`); err != nil {
		t.Fatalf("start: %v", err)
	}
	if !r.plainRan || r.signedInRan {
		t.Errorf("plain ran %v, as signed-in user ran %v; want only plain", r.plainRan, r.signedInRan)
	}

	r = daemonStartRecorder{}
	cause := errors.New("file not found")
	err := r.starter(false, cause, nil).start(`C:\reminal.exe`)
	var se *ServiceStartError
	if !errors.As(err, &se) || se.Reason != cause.Error() || !errors.Is(err, cause) {
		t.Errorf("error %v, want a ServiceStartError saying %q", err, cause)
	}
	if r.signedInRan {
		t.Error("a non-elevated install took the signed-in-user path")
	}
}
