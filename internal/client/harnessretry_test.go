// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import "testing"

// harnessRetryRow reads a row's words alone. The harness's own retry or pause
// (an API error retrying, a paused header, a per-CLI wording) is Own, taken
// even inside a tool's block; a bare retry word with a count is Generic, which
// a tool's own output carries too, so the caller takes it only on a
// free-standing row. A retry word with no count, an agent's ●/•-led row, and
// the words inside quotes or code are None — not a status at all.
func TestHarnessRetryRowReadsTheStatusWording(t *testing.T) {
	for _, c := range []struct {
		row  string
		want retryKind
	}{
		// Own: the harness's own retry or pause, drawn by nothing else.
		{"API Error (529 Overloaded) · Retrying in 5 seconds", harnessRetryOwn},
		{"⎿ API Error (503 Service Unavailable) · Retrying in 12s", harnessRetryOwn},
		// The raw JSON body an overload retry carries must not hide it.
		{"⎿ API Error (529 {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\"}}) · Retrying in 1 seconds… (attempt 1/10)", harnessRetryOwn},
		{"Session paused", harnessRetryOwn},
		{"⏺ Session paused", harnessRetryOwn},
		{"Claude's safeguards flagged this message. Details: [cyber]", harnessRetryOwn},
		{"Fable 5.2's safeguards stopped the response above · continuing once with that noted", harnessRetryOwn},
		// Generic: a retry word with a count or a time — a harness or a tool.
		{"Reconnecting 2/5", harnessRetryGeneric},
		{"✻ Waiting for API response · will retry in 2m 40s · check your network", harnessRetryGeneric},
		{"Retrying… attempt 3 of 10", harnessRetryGeneric},
		// None: a retry word with no count or time.
		{"I'll retry the deploy once the build is green", harnessRetryNone},
		{"the retry logic lives in retry.go", harnessRetryNone},
		{"Do you want to proceed?", harnessRetryNone},
		// None: the agent's own words, led by its mark — even when they carry
		// the wording (what the shared place must itself rule out).
		{"● I'll retry in 5 minutes if the API is still overloaded", harnessRetryNone},
		{"● The session paused overnight while I waited", harnessRetryNone},
		{"● I'll retry the deploy on 12/04", harnessRetryNone},
		// None: a continuation that mentions a paused session mid-row, not the
		// header "Session paused" at the row's start.
		{"   The session paused overnight while I waited", harnessRetryNone},
		// None: the words inside quotes or code, not a status row.
		{"It printed \"Retrying in 5 seconds\" and stopped", harnessRetryNone},
		{"for attempt 3 of 5: retry(fetch)", harnessRetryNone},
		{")}}class TC{limits;last", harnessRetryNone},
	} {
		if got := harnessRetryRow(c.row, "claude"); got != c.want {
			t.Errorf("harnessRetryRow(%q) = %d, want %d", c.row, got, c.want)
		}
	}
}

// Gemini CLI's own retry status carries no retry or reconnect word, so it is
// read by a per-CLI wording in harnessRetryExtra, and only for Gemini.
func TestHarnessRetryExtraReadsGeminisTryingToReach(t *testing.T) {
	for _, c := range []struct {
		row  string
		prog string
		want retryKind
	}{
		// As Gemini CLI 0.72.0 draws it: a spinner, then "Trying to reach
		// <model> (Attempt n/m)", with an optional "esc to cancel, Ns" tail.
		{"⠸ Trying to reach gemini-3.1-pro-preview (Attempt 3/3) (esc to cancel, 14s)", "gemini", harnessRetryOwn},
		{" ⠙ Trying to reach gemini-2.5-flash (Attempt 2/3)", "gemini", harnessRetryOwn},
		{"⠸ Trying to reach gemini-2.5-pro (Attempt 1/3) (esc to cancel, 1m 4s)", "gemini", harnessRetryOwn},
		// ANSI colour on the spinner and the words does not hide it.
		{"\x1b[33m⠸\x1b[0m Trying to reach \x1b[1mgemini-2.5-pro\x1b[0m (Attempt 2/3)", "gemini", harnessRetryOwn},
		// Only Gemini's: the same words from another CLI are not this wording.
		{"⠸ Trying to reach gemini-3.1-pro-preview (Attempt 3/3)", "claude", harnessRetryNone},
		// A person pasting the status at the prompt ("> …") is not it: the lead
		// is only whitespace and the spinner, and the row is end-anchored.
		{"> Trying to reach gemini-2.5-pro (Attempt 2/3) what does this mean?", "gemini", harnessRetryNone},
		{"> Trying to reach gemini-2.5-pro (Attempt 2/3)", "gemini", harnessRetryNone},
		// A reply mark, a list item, or the agent's own "●" row is not the
		// spinner.
		{"✦ Trying to reach gemini-2.5-pro (Attempt 2/3)", "gemini", harnessRetryNone},
		{"- Trying to reach gemini-2.5-pro (Attempt 2/3)", "gemini", harnessRetryNone},
		{"● Trying to reach gemini-3.1-pro-preview (Attempt 3/3)", "gemini", harnessRetryNone},
		// A spinner with no "(Attempt n/m)" — a thought subject — or an agent's
		// own sentence, is not it.
		{"⠸ Trying to reach the database (esc to cancel, 3s)", "gemini", harnessRetryNone},
		{"I'm still trying to reach the model, this is attempt 2 of 3", "gemini", harnessRetryNone},
	} {
		if got := harnessRetryRow(c.row, c.prog); got != c.want {
			t.Errorf("harnessRetryRow(%q, %q) = %d, want %d", c.row, c.prog, got, c.want)
		}
	}
}

// Kiro draws its organization-gateway wait/retry as a full sentence, which
// the generic rule rules out as prose; harnessRetryExtra["kiro"] reads it.
func TestHarnessRetryExtraReadsKirosGatewayStatus(t *testing.T) {
	for _, c := range []struct {
		row  string
		prog string
		want retryKind
	}{
		{"Your organization’s gateway is limiting requests. Retrying in 5 seconds.", "kiro", harnessRetryOwn},
		{"Your organization’s gateway is limiting requests. Retrying in 1 second.", "kiro", harnessRetryOwn},
		{"Your organization’s gateway returned an error. Retrying in 12 seconds.", "kiro", harnessRetryOwn},
		// The first, waiting form drops the "Retrying in …" tail.
		{"Your organization’s gateway is limiting requests.", "kiro", harnessRetryOwn},
		// A straight apostrophe, or leading whitespace, is still it.
		{"Your organization's gateway returned an error. Retrying in 3 seconds.", "kiro", harnessRetryOwn},
		{"   Your organization’s gateway is limiting requests. Retrying in 5 seconds.", "kiro", harnessRetryOwn},
		// The negatives use the waiting form (no "Retrying in …"): the
		// "Retrying in <time>" forms also read as a generic retry at runtime
		// (once the time is filled in), so only the waiting form isolates this
		// per-CLI wording.
		// Only kiro's: the same words from another CLI are not this wording.
		{"Your organization’s gateway is limiting requests.", "claude", harnessRetryNone},
		// A person pasting it at the prompt, or going on in words of their own,
		// is not it: end-anchored, and ">" is not an allowed lead.
		{"> Your organization’s gateway is limiting requests.", "kiro", harnessRetryNone},
		{"Your organization’s gateway is limiting requests. What does this mean?", "kiro", harnessRetryNone},
		// The agent's own "●"/"-" row is not the status.
		{"- Your organization’s gateway returned an error.", "kiro", harnessRetryNone},
	} {
		if got := harnessRetryRow(c.row, c.prog); got != c.want {
			t.Errorf("harnessRetryRow(%q, %q) = %d, want %d", c.row, c.prog, got, c.want)
		}
	}
}
