// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"strings"
	"testing"
)

// getenvFrom turns env settings ("K=V") into a getenv func, for reading back
// what a restart would carry.
func getenvFrom(env []string) func(string) string {
	m := map[string]string{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return func(k string) string { return m[k] }
}

// A revision round-trips through the carry env, Unreadable included.
func TestTheRevokeBaselineRoundTripsThroughTheRestartEnv(t *testing.T) {
	cases := []revokeRevisions{
		{Machine: revision{N: 0}, User: revision{N: 0}},
		{Machine: revision{N: 7}, User: revision{N: 42}},
		{Machine: revision{Unreadable: true}, User: revision{N: 3}},
		{Machine: revision{N: 9}, User: revision{Unreadable: true}},
	}
	for _, want := range cases {
		got := resumeRevoked(getenvFrom(resumeRevokedEnv(&want)))
		if got == nil || *got != want {
			t.Fatalf("round-trip of %+v gave %+v", want, got)
		}
	}
	if resumeRevoked(getenvFrom(nil)) != nil {
		t.Fatal("no carry env should decode to nil (record the counters now)")
	}
	if resumeRevokedEnv(nil) != nil {
		t.Fatal("a nil baseline should carry nothing")
	}
}

// The upgrade hot-restarts the "Upgrade now?" session LAST, which can land
// after a concurrent `reminal owners revoke` has raised the revoke counter. A
// plain restart must carry the session's revoke baseline across the exec, or
// the restarted session records the already-raised counter as its own
// baseline, never sees the revoke (rekeyDue stays false), and keeps the key
// and PIN the revoked device may hold. A rekey restart carries nothing, so its
// successor is not due again (no loop).
func TestAPlainRestartCarriesTheRevokeBaselinePastAConcurrentRevoke(t *testing.T) {
	rekeyTestHome(t)
	_, revoked := newOwner(t), newOwner(t)

	// The offer session began before the revoke.
	began := &Agent{revokedAt: revisionsNow()}
	if began.rekeyDue() {
		t.Fatal("nothing revoked yet, but a re-key is already due")
	}

	// A device is revoked while the session is mid hot-restart.
	if _, _, err := RemoveOwner(ownerID(revoked)); err != nil {
		t.Fatal(err)
	}
	if !began.rekeyDue() {
		t.Fatal("a revoke happened, but the session that began before it is not due")
	}

	// The bug this guards: a restart that re-reads the baseline now (as a
	// fresh start does) records the post-revoke counter and never re-keys.
	laundered := &Agent{revokedAt: revisionsNow()}
	if laundered.rekeyDue() {
		t.Fatal("re-reading the baseline should have hidden the revoke (test premise)")
	}

	// The fix: a PLAIN restart (nextPIN unset) carries the pre-revoke baseline
	// across the exec, so the restarted session still sees the revoke and
	// self-rekeys (rekeyself.go).
	carried := began.restartRevokedEnv()
	if len(carried) == 0 {
		t.Fatal("a plain restart carried no revoke baseline")
	}
	resumed := &Agent{revokedAt: resumeRevokedBaseline(&ResumeState{RevokedAt: resumeRevoked(getenvFrom(carried))})}
	if !resumed.rekeyDue() {
		t.Fatal("a restarted session that carried its baseline still does not see the revoke")
	}

	// A REKEY restart carries the counters as of the decision (nextRevoked):
	// its successor is not due again for the revoke it just handled (no loop),
	// but a fresh revoke that lands during the restart is still seen.
	decided := revisionsNow() // the counters when the rekey was decided (after the revoke)
	rekeying := &Agent{revokedAt: began.revokedAt, nextPIN: "123456", nextRevoked: decided}
	after := &Agent{revokedAt: resumeRevokedBaseline(&ResumeState{RevokedAt: resumeRevoked(getenvFrom(rekeying.restartRevokedEnv()))})}
	if after.rekeyDue() {
		t.Fatal("after a rekey restart the successor is still due for the revoke it handled — a loop")
	}
	if _, _, err := RemoveOwner(ownerID(newOwner(t))); err != nil {
		t.Fatal(err)
	}
	if !after.rekeyDue() {
		t.Fatal("a revoke landing during a rekey restart was missed by the successor")
	}
}
