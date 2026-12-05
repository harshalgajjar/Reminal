// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"strconv"
	"strings"
)

// The revoke-revision baseline (revision.go) a session recorded when it began
// is carried across a plain hot restart, so a restart cannot launder it past
// a revoke that lands in the same moment. Without this the "Upgrade now?"
// session, which the upgrade hot-restarts last, re-reads the counters after
// the revoke raised them, records the raised value as its baseline, and so
// never sees the revoke (rekeyDue stays false) — it keeps the key and PIN the
// revoked device may hold. A rekey restart does NOT carry it (the key is being
// rotated for exactly this revoke, so the successor's baseline is the current
// counters); otherwise it would re-key forever.
const envResumeRevoked = "REMINAL_RESUME_REVOKED"

// encRevision is a single counter as one env field: "u" when unreadable (a
// change, per revision.go), else its number.
func encRevision(r revision) string {
	if r.Unreadable {
		return "u"
	}
	return strconv.FormatUint(r.N, 10)
}

// decRevision reverses encRevision; ok is false for a field that is neither.
func decRevision(s string) (revision, bool) {
	if s == "u" {
		return revision{Unreadable: true}, true
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return revision{}, false
	}
	return revision{N: n}, true
}

// resumeRevokedEnv is the env setting that carries r across a restart, or nil
// to carry nothing (a rekey restart, or an agent with no baseline recorded).
func resumeRevokedEnv(r *revokeRevisions) []string {
	if r == nil {
		return nil
	}
	return []string{envResumeRevoked + "=" + encRevision(r.Machine) + "," + encRevision(r.User)}
}

// resumeRevoked reads the carried baseline, or nil when none was carried (a
// fresh start, a rekey restart, or a predecessor too old to carry it) — the
// caller then records the counters now, as before.
func resumeRevoked(getenv func(string) string) *revokeRevisions {
	s := getenv(envResumeRevoked)
	if s == "" {
		return nil
	}
	m, u, ok := strings.Cut(s, ",")
	if !ok {
		return nil
	}
	machine, ok1 := decRevision(m)
	user, ok2 := decRevision(u)
	if !ok1 || !ok2 {
		return nil
	}
	return &revokeRevisions{Machine: machine, User: user}
}

// resumeRevokedBaseline is the baseline a resumed agent begins with: the one
// carried across a plain restart, or the counters now when none was carried.
func resumeRevokedBaseline(r *ResumeState) *revokeRevisions {
	if r != nil && r.RevokedAt != nil {
		return r.RevokedAt
	}
	return revisionsNow()
}

// restartRevokedEnv is the baseline env a restart carries. A plain restart
// carries the agent's own baseline, so a concurrent revoke is still seen. A
// rekey or repin restart (nextPIN set) carries the counters read when that
// re-key was decided (nextRevoked): the successor begins from there, so it
// does not re-key again for the revoke this restart is handling, yet a fresh
// revoke that lands during the restart — later than the decision — is still
// seen.
func (a *Agent) restartRevokedEnv() []string {
	if a.nextPIN != "" {
		return resumeRevokedEnv(a.nextRevoked)
	}
	return resumeRevokedEnv(a.revokedAt)
}
