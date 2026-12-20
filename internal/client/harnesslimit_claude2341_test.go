// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Claude Code 2.1.341 changed its limit wording and what it draws under the
// notice: "∷ Usage limit reached · set to continue automatically at …" with
// its own glyph, and, once Esc cancels the automatic continue, the notice's
// hint ("/upgrade to increase your usage limit.", or where an admin enables
// extra usage) and "∷ Automatic continue cancelled · /rate-limit-options to
// wait again"; its weekly limit asks what to do under the notice. Each
// screen in testdata/claude-limits-2.1.341 was captured from the CLI itself
// (<case>-<cols>x<rows>.ansi as it drew the limit, -after once Esc was
// pressed or the weekly question answered), and is read here as the session
// reads it: drawn into its screen, its bottom rows taken.
var claude2341Screens = map[string]struct {
	limited   bool
	resets    string // the reset time read, UTC: "15:04" or "Jan 2 15:04"; "" for none
	signedOut bool
	rate      string // the rate limit read (limitNotice.rate); "" for none
}{
	// At a limit, each with the time it resets.
	"control-session-limit":  {limited: true, resets: "19:18"},
	"ent-u-5h-ov-out":        {limited: true, resets: "19:33"},
	"ent-u-ov-cap":           {limited: true, resets: "19:33"},
	"ent-u-ov-orgdis":        {limited: true, resets: "19:33"},
	"ent-u-ov-out":           {limited: true, resets: "19:33"},
	"team-u-5h-ov-out":       {limited: true, resets: "19:33"},
	"team-u-ov-cap":          {limited: true, resets: "19:33"},
	"team-u-ov-cap-esc":      {limited: true, resets: "19:43"},
	"team-u-ov-orgdis":       {limited: true, resets: "19:33"},
	"team-u-ov-out":          {limited: true, resets: "19:33"},
	"tls-5h":                 {limited: true, resets: "19:50"},
	"u-5h":                   {limited: true, resets: "19:18"},
	"u-5h-creds":             {limited: true, resets: "19:30"},
	"u-5h-esc":               {limited: true, resets: "19:43"},
	"u-5h-ness":              {limited: true, resets: "19:30"},
	"u-5h-ov-capreached":     {limited: true, resets: "19:18"},
	"u-5h-ov-capreached-esc": {limited: true, resets: "19:43"},
	"u-5h-ov-member":         {limited: true, resets: "19:18"},
	"u-5h-ov-membzero":       {limited: true, resets: "19:18"},
	"u-5h-ov-noprov":         {limited: true, resets: "19:18"},
	"u-5h-ov-orgdis":         {limited: true, resets: "19:18"},
	"u-5h-ov-out":            {limited: true, resets: "19:18"},
	"u-5h-ov-out-esc":        {limited: true, resets: "19:43"},
	"u-7d":                   {limited: true, resets: "Dec 16 16:18"},
	"u-7d-opus":              {limited: true, resets: "Dec 16 16:18"},
	"u-7d-stop":              {limited: true, resets: "Dec 16 16:33"},
	"u-7d-wait":              {limited: true, resets: "Dec 16 16:33"},
	"u-ov-cap":               {limited: true, resets: "19:25"},
	"u-ov-cap-esc":           {limited: true, resets: "19:43"},
	"u-ov-group0":            {limited: true, resets: "19:25"},
	"u-ov-group0-esc":        {limited: true, resets: "19:43"},
	"u-ov-orgdis":            {limited: true, resets: "19:25"},
	"u-ov-out":               {limited: true, resets: "19:25"},
	"u-ov-out-esc":           {limited: true, resets: "19:43"},
	"u-ov-svc":               {limited: true, resets: "19:25"},
	"u-ov-svc-esc":           {limited: true, resets: "19:43"},
	"u-overage-rej":          {limited: true, resets: "19:18"},
	"u-overage-rej-esc":      {limited: true, resets: "19:43"},
	// An API key's credit balance run out: no reset time.
	"k-credit-low": {limited: true},
	// An API key's per-minute rate limit ("∷ API Error: Request rejected
	// (429) · … per-minute rate limit", its retries spent): the turn stopped
	// on it and did not do its work. No reset time.
	"k-429": {limited: true, rate: limitRateMinute},
	// Not at a limit: answered turns (one after a warning that the limit is
	// near), and errors that are not a limit.
	"w-approach":    {},
	"w-approach-ok": {},
	"plain-oauth":   {},
	"r-plain":       {},
	"tls-disc":      {},
	"e-disabled":    {},
	"e-onhold7":     {},
	// Signed out ("Please run /login · API Error: 401/403 …"), not limited.
	"e-onhold":   {signedOut: true},
	"e-onhold2":  {signedOut: true},
	"e-onhold3":  {signedOut: true},
	"e-onhold4":  {signedOut: true},
	"e-onhold5":  {signedOut: true},
	"e-onhold6":  {signedOut: true},
	"r-onhold":   {signedOut: true},
	"tls-onhold": {signedOut: true},
}

var claude2341Name = regexp.MustCompile(`^(.+)-(\d+)x(\d+)(-after)?\.ansi$`)

func TestHarnessLimitClaude2341Screens(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "claude-limits-2.1.341", "*.ansi"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no screens: %v", err)
	}
	// The day they were captured, before any of the resets they show.
	now := time.Date(2026, 12, 11, 17, 0, 0, 0, time.UTC)
	seen := map[string]bool{}
	for _, f := range files {
		m := claude2341Name.FindStringSubmatch(filepath.Base(f))
		if m == nil {
			t.Errorf("%s: not <case>-<cols>x<rows>[-after].ansi", f)
			continue
		}
		want, ok := claude2341Screens[m[1]]
		if !ok {
			t.Errorf("%s: no expectation for %q", f, m[1])
			continue
		}
		seen[m[1]] = true
		cols, _ := strconv.Atoi(m[2])
		rows, _ := strconv.Atoi(m[3])
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := testScreen(t, cols, rows)
		s.Write([]byte(strings.Join(strings.Split(strings.TrimRight(string(raw), "\n"), "\n"), "\r\n")))
		render := stripANSI(s.Render())
		tail := harnessTail(render, harnessRowsFor("claude"))
		name := filepath.Base(f)
		limited, at := harnessLimitIn(tail, "claude", now)
		if limited != want.limited {
			t.Errorf("%s: limited=%v, want %v\n%s", name, limited, want.limited, tail)
			continue
		}
		if limited {
			got := ""
			if !at.IsZero() {
				got = at.UTC().Format("15:04")
				if strings.Contains(want.resets, " ") {
					got = at.UTC().Format("Jan 2 15:04")
				}
			}
			if got != want.resets {
				t.Errorf("%s: resets %q, want %q", name, got, want.resets)
			}
		}
		if s := harnessLimitScan(tail, "claude", now); s.rate != want.rate {
			t.Errorf("%s: rate limit %q, want %q", name, s.rate, want.rate)
		}
		if out := harnessProblemIn(harnessHealthTail(render, harnessRowsFor("claude")), "claude"); out != want.signedOut {
			t.Errorf("%s: signed out=%v, want %v", name, out, want.signedOut)
		}
	}
	for c := range claude2341Screens {
		if !seen[c] {
			t.Errorf("%s: no screen in testdata", c)
		}
	}
}

// Rows Claude Code 2.1.341 draws under its notice are its own; an answer
// under an old notice is the agent working again, not the limit.
func TestHarnessLimitClaude2341RowsUnderNotice(t *testing.T) {
	box := "\n" + claudeBoxWith("")
	for _, tc := range []struct {
		screen string
		want   bool
	}{
		{"  ⎿  You've hit your limit · resets 7:43pm (UTC)\n     /upgrade to increase your usage limit.\n∷ Usage limit reached · set to continue automatically at 7:43pm\n∷ Automatic continue cancelled · /rate-limit-options to wait again" + box, true},
		{"  ⎿  You've hit your 5-hour limit · resets 7:43pm (UTC)\n     Your admin can enable extra usage at\n     https://claude.ai/admin-settings/usage.\n∷ Automatic continue cancelled · /rate-limit-options to wait again" + box, true},
		// An answer under the notice: the agent went on.
		{"  ⎿  You've hit your limit · resets 7:43pm (UTC)\n     /upgrade to increase your usage limit.\n∷ Usage limit reached · set to continue automatically at 7:43pm\n● Done: the tests pass now." + box, false},
		{"  ⎿  You've hit your limit · resets 7:43pm (UTC)\n∷ Automatic continue cancelled · /rate-limit-options to wait again\n● I hit the usage limit earlier, so I waited for it to reset." + box, false},
		// A sentence under it that speaks of something else.
		{"  ⎿  You've hit your 5-hour limit · resets 7:43pm (UTC)\n     That row is new in this version." + box, false},
		{"  ⎿  You've hit your 5-hour limit · resets 7:43pm (UTC)\n     /usage shows the rest of the week." + box, false},
		// The new wordings, as a sentence that goes on.
		{"  ⎿  This service is disabled for your org, so the deploy waits." + box, false},
		{"● You've hit your 5-hour limit · resets 7:43pm (UTC) is the new row I added." + box, false},
	} {
		if hit, _ := harnessLimitIn(tc.screen, "claude", time.Date(2026, 12, 11, 17, 0, 0, 0, time.UTC)); hit != tc.want {
			t.Errorf("hit=%v, want %v:\n%s", hit, tc.want, tc.screen)
		}
	}
}

// Claude Code 2.1.341 with its retries spent on a 429 ends the turn on
// "∷ API Error: Request rejected (429) · <the service's words>" and is back
// at its empty box: the turn stopped on a rate limit and did not do its
// work, and nothing says when it may go on. Recorded live (2026-12-19:
// "This request would exceed your account's rate limit. Please try again
// later.", read as done) and captured from the CLI (k-429). It reads as
// limited, with no reset time, and as a rate limit, not a usage limit: what
// it waits on is sending it again, not a reset. Which one, as the service's
// words say: a per-minute limit, gone in a moment, or the account's, which
// may hold a while.
func TestClaudeRateLimitIsLimited(t *testing.T) {
	now := time.Date(2026, 12, 19, 14, 38, 0, 0, time.UTC)
	live := readLimitScreen(t, "claude-ratelimit-80", "claude")
	at120 := "∷ API Error: Request rejected (429) · Number of request tokens has exceeded your per-minute rate limit\n\n" + claudeBoxWith("")
	for _, c := range []struct{ name, screen, rate string }{
		{"live, the account's", live, limitRateAccount},
		{"per-minute, 120 columns", at120, limitRateMinute},
		{"the account's, 120 columns", "∷ API Error: Request rejected (429) · This request would exceed your account's rate limit. Please try again later.\n\n" + claudeBoxWith(""), limitRateAccount},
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
	// A usage limit is not a rate limit.
	if s := harnessLimitScan("  ⎿  You've hit your session limit · resets 3pm (UTC)\n\n"+claudeBoxWith(""), "claude", now); s.n == 0 || s.rate != "" {
		t.Errorf("a usage limit: n=%d rate=%q, want limited, not a rate limit", s.n, s.rate)
	}

	// The session holds it, and says it is a rate limit, until the agent
	// works again.
	defer func() { harnessNow = time.Now }()
	harnessNow = func() time.Time { return now }
	a := &Agent{}
	turn, end := now.Add(-2*time.Second), now.Add(-time.Second)
	a.noteHarnessLimit(live, "claude", false, turn, end, "rate_limit")
	a.noteHarnessLimit(live, "claude", false, turn, end, "rate_limit")
	if l, at := a.harnessLimitedNow(); !l || !at.IsZero() {
		t.Fatalf("limited=%v resets=%v, want limited with no reset time", l, at)
	}
	if r := a.harnessRateLimit(); r != limitRateAccount {
		t.Errorf("held as rate limit %q, want the account's", r)
	}
	a.noteHarnessLimit("● Done: the tests pass now.\n\n"+claudeBoxWith(""), "claude", true, now, time.Time{}, "")
	if l, _ := a.harnessLimitedNow(); l || a.harnessRateLimit() != "" {
		t.Error("at work again: still a rate limit")
	}

	// Prose that mentions a 429 is not the notice: an answer, a tool's
	// output the answer goes on under, a person's message, a quote, the
	// words without the CLI's glyph.
	for _, screen := range []string{
		"● API Error: Request rejected (429) · Number of request tokens has exceeded your per-minute rate limit\n\n" + claudeBoxWith(""),
		"● The service answered API Error: Request rejected (429), so I waited and tried again.\n\n" + claudeBoxWith(""),
		"  ⎿  API Error: Request rejected (429) · Number of request tokens has exceeded your per-minute rate limit\n● That was the test's stand-in; the real call went through.\n\n" + claudeBoxWith(""),
		"❯ API Error: Request rejected (429) · This request would exceed your account's rate limit.\n\n" + claudeBoxWith(""),
		"  \"API Error: Request rejected (429) · This request would exceed your account's rate limit.\"\n\n" + claudeBoxWith(""),
		"API Error: Request rejected (429) · This request would exceed your account's rate limit.\n\n" + claudeBoxWith(""),
		"∷ API Error: Request rejected (429) · Number of request tokens has exceeded your per-minute rate limit\n● Retried: it went through, and the tests pass.\n\n" + claudeBoxWith(""),
	} {
		if hit, _ := harnessLimitIn(screen, "claude", now); hit {
			t.Errorf("read as limited:\n%s", screen)
		}
	}
}
