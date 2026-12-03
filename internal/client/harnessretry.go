// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"regexp"
	"strings"
)

// A CLI retrying a failed request, or paused between retries, keeps drawing —
// a countdown, a spinner — so its screen never settles and reads as working,
// though nothing is moving forward. harnessRetryRow says whether one row is a
// CLI's own retry or pause status, as its words read with the styling taken
// out. It is the one place that wording lives, so the attention probe (the
// paused chooser it must not miss) and a stuck-retrying alert read the same
// table and cannot drift apart. It is only the words: which rows to read, the
// mark that tells a CLI's own status from an agent's sentence about retrying,
// and how long a retry runs before it is stuck, are the caller's.
func harnessRetryRow(row, prog string) bool {
	low := strings.ToLower(stripANSI(row))
	// Its retry or reconnect status: a retry word with a count or a time
	// ("Retrying in 5s", "attempt 3/10", "Reconnecting 2/5", "will retry"),
	// or an API error that is retrying. A retry word alone is an agent's
	// sentence about retrying ("I'll retry the deploy"), not a status.
	if retryWordRe.MatchString(low) && retryWhenRe.MatchString(low) {
		return true
	}
	if retryAPIErrorRe.MatchString(low) {
		return true
	}
	// Its paused status: the header a model draws above a chooser only the
	// person can answer (its safeguards flagged the message, or it stopped),
	// read with the spaces out as the anchors are.
	flat := strings.ReplaceAll(low, " ", "")
	for _, a := range retryPausedAnchors {
		if strings.Contains(flat, a) {
			return true
		}
	}
	// A CLI's own words for it that carry no count — added per CLI only once
	// its screen is confirmed to draw them as a status (harnessRetryExtra),
	// so a loose word is never taken for one.
	for _, re := range harnessRetryExtra[prog] {
		if re.MatchString(low) {
			return true
		}
	}
	for _, re := range harnessRetryExtra[""] {
		if re.MatchString(low) {
			return true
		}
	}
	return false
}

// retryWordRe and retryWhenRe together say a row is a retry status: a retry or
// reconnect word, and a count, a time, or "will retry" beside it. Apart, a
// retry word is an agent's own sentence ("let me retry that"), and a bare
// count is any list.
var (
	retryWordRe = regexp.MustCompile(`(?i)\b(?:retry|retrying|reconnect|reconnecting)\b`)
	retryWhenRe = regexp.MustCompile(`(?i)\d+\s*/\s*\d+|\bin\s+\d+(?:\.\d+)?\s*(?:ms|s|secs?|seconds?|m|mins?|minutes?)\b|\bwill\s+retry\b|\battempt\s+\d+`)
	// retryAPIErrorRe is an API error that is retrying on its own row ("API
	// Error (529 Overloaded) · Retrying in 5 seconds"): the error, then
	// retrying, within the row.
	retryAPIErrorRe = regexp.MustCompile(`(?i)\bapi error\b[^·\n]{0,120}·\s*retrying\b`)
)

// retryPausedAnchors mark a model's own paused screen: it stopped on its
// safeguards, or sits between automatic retries, above a chooser only the
// person can resolve. Flattened — lowercased, spaces removed — so styling and
// redrawn spaces do not matter. Read here and by attnPausedChooser, which adds
// the chooser's shape to them.
var retryPausedAnchors = []string{
	"sessionpaused",
	"safeguardsflaggedthismessage",
	"safeguardsstoppedtheresponse",
}

// harnessRetryExtra are a CLI's own retry or pause wordings that carry no
// count or time, by CLI ("" for any). Each is added only once the CLI's
// screen is confirmed to draw it as a status row — never a loose word — so a
// new or reworded one is a wording-watch finding, not a guess here.
var harnessRetryExtra = map[string][]*regexp.Regexp{}
