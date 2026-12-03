// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import "testing"

// harnessRetryRow reads a row's words alone: a retry word needs a count or a
// time beside it, an API error must be retrying, and a paused header is read
// with the spaces out. Which rows to read, and the mark that tells a status
// from an agent's sentence, are the caller's — so a bare retry word, or an
// agent's own "I'll retry", is not a status here.
func TestHarnessRetryRowReadsTheStatusWording(t *testing.T) {
	for _, r := range []string{
		"API Error (529 Overloaded) · Retrying in 5 seconds",
		"⎿ API Error (503 Service Unavailable) · Retrying in 12s",
		"Reconnecting 2/5",
		"✻ Waiting for API response · will retry in 2m 40s · check your network",
		"Retrying… attempt 3 of 10",
		"Session paused",
		"Claude's safeguards flagged this message. Details: [cyber]",
		"Fable 5.2's safeguards stopped the response above · continuing once with that noted",
	} {
		if !harnessRetryRow(r, "claude") {
			t.Errorf("not read as a retry/pause status: %q", r)
		}
	}
	// Words that are not a status: a retry word with no count or time, an
	// agent's own sentence, and an unrelated row. (A prose row that happens
	// to carry the wording is left for the caller to rule out by its mark or
	// its place — the row's words alone cannot.)
	for _, r := range []string{
		"I'll retry the deploy once the build is green",
		"Let me reconnect the database and carry on",
		"the retry logic lives in retry.go",
		"● Reading the files",
		"Do you want to proceed?",
	} {
		if harnessRetryRow(r, "claude") {
			t.Errorf("read as a retry/pause status, but is not: %q", r)
		}
	}
}
