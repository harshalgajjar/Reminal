// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"regexp"
	"strings"
)

// retryKind is how a row's words read: not a retry or pause status at all, a
// generic retry a harness and a tool it runs both draw, or one that is the
// harness's own.
type retryKind int

const (
	harnessRetryNone retryKind = iota
	// harnessRetryGeneric is a retry word with a count or a time ("Retrying
	// in 5s", "attempt 3/10"), which a harness draws for its own request and
	// a tool it runs (a docker push, an npm install) draws for its. The
	// caller takes it on a free-standing row, not inside a tool's own block.
	harnessRetryGeneric
	// harnessRetryOwn is the harness's own retry or pause status — an API
	// error retrying, a paused header, or a per-CLI wording — taken even
	// inside a tool block, since a tool does not draw these.
	harnessRetryOwn
)

// harnessRetryRow reads one row's words, with the styling taken out, for a
// CLI's retry or pause status, and says which kind. It is the one place that
// wording lives, so the attention probe (the paused chooser it must not miss)
// and a stuck-retrying alert read the same table and cannot drift apart.
//
// It is only the words, and it rules out the ones that are plainly not a
// status wherever they appear: a row the agent leads with its own mark (●/•),
// and the words carried inside double quotes or code (a quoted notice, a line
// of source). An API error's own "(529 …)" is not a call — only a word run
// straight into "(" is. What stays — telling the harness's own retry on a
// tool's ⎿/└ block from the tool's, and how long a retry runs before it is
// stuck — is the caller's.
func harnessRetryRow(row, prog string) retryKind {
	low := strings.ToLower(stripANSI(row))
	if t := strings.TrimSpace(low); strings.HasPrefix(t, "●") || strings.HasPrefix(t, "•") {
		return harnessRetryNone
	}
	if harnessRetryQuotedOrCode.MatchString(low) {
		return harnessRetryNone
	}
	// Its own retry or pause status: an API error retrying, a paused header,
	// or a per-CLI wording that carries no count.
	if harnessRetryAPIErrorRe.MatchString(low) {
		return harnessRetryOwn
	}
	flat := strings.ReplaceAll(low, " ", "")
	for _, a := range retryPausedAnchors {
		if strings.Contains(flat, a) {
			return harnessRetryOwn
		}
	}
	for _, re := range harnessRetryExtra[prog] {
		if re.MatchString(low) {
			return harnessRetryOwn
		}
	}
	for _, re := range harnessRetryExtra[""] {
		if re.MatchString(low) {
			return harnessRetryOwn
		}
	}
	// A generic retry: a retry or reconnect word with a count or a time.
	if harnessRetryWordRe.MatchString(low) && harnessRetryWhenRe.MatchString(low) {
		return harnessRetryGeneric
	}
	return harnessRetryNone
}

// harnessRetryWordRe and harnessRetryWhenRe together say a row is a generic
// retry status: a retry or reconnect word, and a count, a time, or "will
// retry" beside it. Apart, a retry word is an agent's own sentence ("let me
// retry that"), and a bare count is any list. The names carry the harnessRetry
// prefix so they do not clash with a separate retry detector's own names.
var (
	harnessRetryWordRe = regexp.MustCompile(`(?i)\b(?:retry|retrying|reconnect|reconnecting)\b`)
	harnessRetryWhenRe = regexp.MustCompile(`(?i)\d+\s*/\s*\d+|\bin\s+\d+(?:\.\d+)?\s*(?:ms|s|secs?|seconds?|m|mins?|minutes?)\b|\bwill\s+retry\b|\battempt\s+\d+`)
	// harnessRetryAPIErrorRe is an API error that is retrying on its own row
	// ("API Error (529 Overloaded) · Retrying in 5 seconds").
	harnessRetryAPIErrorRe = regexp.MustCompile(`(?i)\bapi error\b[^·\n]{0,120}·\s*retrying\b`)
	// harnessRetryQuotedOrCode marks a row whose words are not a status: a
	// double quote or backtick (a quoted notice), a word run into "(" (a
	// call), or code punctuation. A single quote is left out — it is in
	// "won't" and "5.2's" as much as in a quote.
	harnessRetryQuotedOrCode = regexp.MustCompile("[\"`]|\\w\\(|[{};=]")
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
