// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"strings"
	"testing"
	"time"
)

// claudeOrgRate80 is Claude Code ending a turn on an organization's
// per-minute rate limit, as it drew it at 80 columns (seen live,
// 2026-12-20; the workspace id and model are stand-ins): the service's whole
// message on its system row, wrapped, then the empty box with its hint.
const claudeOrgRate80 = `∷ API Error: Request rejected (429) · This request would exceed your
  organization's rate limit of 200,000 input tokens per minute (organization:
  00000000-1111-4222-8333-444444444444, model: claude-opus-5-5). For details,
  refer to: https://docs.claude.com/en/api/rate-limits. You can see the response
  headers for current usage. Reduce the prompt length or the maximum tokens
  requested, or try again later. View your current limits at
  https://platform.claude.com/spending/rate-limits. You may also contact sales
  at https://claude.com/contact-sales to discuss your options for a rate limit
  increase.

────────────────────────────────────────
❯ Resend your message to try again
────────────────────────────────────────
  ⏵⏵ bypass permissions on`

// An organization's rate limit "of N input tokens per minute" is a
// per-minute rate limit, as "your per-minute rate limit" is: limited, no
// reset time, sent again in a moment. The same notice "per day", or with
// no unit of time, is the account's kind (one that may hold a while). The
// service's words after it (where to read about it, what to reduce, who to
// ask for more) are its own, so the row is still the notice.
func TestClaudeOrganizationRateLimitIsPerMinute(t *testing.T) {
	now := time.Date(2026, 12, 20, 4, 30, 0, 0, time.UTC)
	wide := strings.Join([]string{
		"∷ API Error: Request rejected (429) · This request would exceed your organization's rate limit of 200,000 input tokens",
		"  per minute (organization: 00000000-1111-4222-8333-444444444444, model: claude-opus-5-5). For details, refer to:",
		"  https://docs.claude.com/en/api/rate-limits. You can see the response headers for current usage. Reduce the prompt",
		"  length or the maximum tokens requested, or try again later. View your current limits at",
		"  https://platform.claude.com/spending/rate-limits. You may also contact sales at https://claude.com/contact-sales to",
		"  discuss your options for a rate limit increase.",
		"",
	}, "\n") + claudeBoxWith("Resend your message to try again")
	rateMsg := func(unit string) string {
		return "∷ API Error: Request rejected (429) · This request would exceed your organization's rate limit of 50 requests" + unit + ". Please try again later.\n\n" + claudeBoxWith("")
	}
	for _, c := range []struct{ name, screen, rate string }{
		{"live, 80 columns", claudeOrgRate80, limitRateMinute},
		{"live, 120 columns", wide, limitRateMinute},
		{"output tokens per minute", strings.Replace(claudeOrgRate80, "input tokens", "output tokens", 1), limitRateMinute},
		{"requests per minute", rateMsg(" per minute"), limitRateMinute},
		{"per day", rateMsg(" per day"), limitRateAccount},
		{"no unit", rateMsg(""), limitRateAccount},
	} {
		s := harnessLimitScan(c.screen, "claude", now)
		if s.n == 0 {
			t.Errorf("%s: not read as limited\n%s", c.name, c.screen)
			continue
		}
		if !s.at.IsZero() {
			t.Errorf("%s: a reset time read (%v) where none is said", c.name, s.at)
		}
		if s.rate != c.rate {
			t.Errorf("%s: rate limit %q, want %q", c.name, s.rate, c.rate)
		}
	}
	// The session holds it as a per-minute rate limit.
	defer func() { harnessNow = time.Now }()
	harnessNow = func() time.Time { return now }
	a := &Agent{}
	turn, end := now.Add(-2*time.Second), now.Add(-time.Second)
	a.noteHarnessLimit(claudeOrgRate80, "claude", false, turn, end, "rate_limit")
	a.noteHarnessLimit(claudeOrgRate80, "claude", false, turn, end, "rate_limit")
	if l, _ := a.harnessLimitedNow(); !l || a.harnessRateLimit() != limitRateMinute {
		t.Errorf("held limited=%v rate %q, want the per-minute kind", l, a.harnessRateLimit())
	}
	// Quoted in an answer, it is not the notice.
	if s := harnessLimitScan("● The log said: API Error: Request rejected (429) · This request would exceed your organization's rate limit of 200,000 input tokens per minute.\n\n"+claudeBoxWith(""), "claude", now); s.n != 0 {
		t.Error("an answer quoting the notice read as limited")
	}
}
