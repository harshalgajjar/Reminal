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
// status wherever they appear: a row the agent leads with its own mark (retryProseLeads),
// and the words carried inside double quotes or code (a quoted notice, a line
// of source). An API error's own "(529 …)" is not a call — only a word run
// straight into "(" is. What stays — telling the harness's own retry on a
// tool's ⎿/└ block from the tool's, and how long a retry runs before it is
// stuck — is the caller's.
func harnessRetryRow(row, prog string) retryKind {
	low := strings.ToLower(stripANSI(row))
	if t := strings.TrimSpace(low); strings.ContainsAny(firstRune(t), retryProseLeads) {
		return harnessRetryNone
	}
	// Its own retry or pause status that nothing else draws — before the
	// quote/code guard, since an API error carries its raw JSON body ("API
	// Error (529 {"type":"error",…}) · Retrying …") and a per-CLI wording
	// may carry punctuation of its own.
	if harnessRetryAPIErrorRe.MatchString(low) {
		return harnessRetryOwn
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
	// Not a status: the words inside double quotes or code.
	if harnessRetryQuotedOrCode.MatchString(low) {
		return harnessRetryNone
	}
	// A paused header, only where it begins the row's words (after an
	// optional mark, and the model's name for the safeguards wording), so an
	// agent's indented continuation ("The session paused overnight…") is not
	// taken for the header "Session paused".
	if retryPausedStartRe.MatchString(low) {
		return harnessRetryOwn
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
	// ("API Error (529 Overloaded) · Retrying in 5 seconds", or with the raw
	// body: "API Error (529 {"type":"error",…}) · Retrying in 1 seconds").
	// The span to the "·" is wide enough for a JSON body.
	harnessRetryAPIErrorRe = regexp.MustCompile(`(?i)\bapi error\b[^·\n]{0,400}·\s*retrying\b`)
	// harnessRetryQuotedOrCode marks a row whose words are not a status: a
	// double quote or backtick (a quoted notice), a word run into "(" (a
	// call), or code punctuation. A single quote is left out — it is in
	// "won't" and "5.2's" as much as in a quote.
	harnessRetryQuotedOrCode = regexp.MustCompile("[\"`]|\\w\\(|[{};=]")
)

// retryPausedAnchors mark a model's own paused screen: it stopped on its
// safeguards, or sits between automatic retries, above a chooser only the
// person can resolve. Flattened — lowercased, spaces removed — so styling and
// redrawn spaces do not matter. attnPausedChooser reads them across the rows
// of a chooser's region, which its own shape test guards; harnessRetryRow,
// which reads one row with no such guard, takes them only at the row's start
// (retryPausedStartRe).
var retryPausedAnchors = []string{
	"sessionpaused",
	"safeguardsflaggedthismessage",
	"safeguardsstoppedtheresponse",
}

// retryPausedStartRe is the paused headers where they begin a row's words:
// an optional mark (retryPausedLeads), then "Session paused", or the model's
// name and the safeguards wording. Anchored so an agent's continuation that
// mentions a paused session mid-sentence is not one.
var retryPausedStartRe = regexp.MustCompile(`^[\s` + charClass(retryPausedLeads) + `]*(?:session paused|[^·\n]{0,24}['’]s safeguards (?:flagged this message|stopped the response))`)

// retryPausedLeads are the marks a paused header may be led by: any CLI's
// prompt, status and sub-row marks, and Claude Code's reply marks. These
// headers are Claude Code's; another CLI's reply mark ("✦ Session paused
// while you look over the plan", Gemini CLI's) leads its agent's own words.
var retryPausedLeads = screenMarks.prompt + screenMarks.status + screenMarks.sub + harnessCLIMarks["claude"].reply

// harnessRetryExtra are a CLI's own retry or pause wordings that the generic
// rule does not take, by CLI ("" for any). Each is added only once the CLI's
// screen is confirmed to draw it as a status row — never a loose word — so a
// new or reworded one is a wording-watch finding, not a guess here.
var harnessRetryExtra = map[string][]*regexp.Regexp{
	// Gemini CLI, between automatic retries of a model request, draws a
	// spinner row "Trying to reach <model> (Attempt n/m)" with an optional
	// "(esc to cancel, Ns)" tail (confirmed on the 0.72.0 screen). It carries
	// no retry or reconnect word, so the generic rule does not take it. Led
	// only by whitespace and the braille spinner Gemini draws here — not a
	// prompt ">" or a reply mark — and anchored to the row's end after the
	// status and its tail, so a person pasting the status at the prompt
	// ("> Trying to reach … (Attempt 2/3) what is this?") is not read as it.
	// The model name is one token (no spaces).
	"gemini": {regexp.MustCompile(`(?i)^[\s⠀-⣿]*trying to reach \S{1,80} \(attempt \d+\s*/\s*\d+\)(?:\s*\(esc to cancel[^)]{0,20}\))?\s*$`)},
	// Kiro CLI, when it routes through an organization's gateway, draws an
	// info row while it waits: "Your organization’s gateway is limiting
	// requests. Retrying in 5 seconds." or, after a gateway error, "Your
	// organization’s gateway returned an error. Retrying in 5 seconds."
	// (the wait "Retrying in …" is dropped on the first, waiting form). It
	// is a full sentence, so the generic retry rule rules it out as prose;
	// it is kiro's own retry/pause status. Led only by whitespace, anchored
	// to the row's end, so a person pasting it at the prompt is not read as
	// it. The apostrophe is the curly one kiro draws (or a straight ').
	"kiro": {regexp.MustCompile(`(?i)^[\s⠀-⣿]*your organization['’]s gateway (?:is limiting requests|returned an error)\.(?: retrying in [0-9a-z ]{1,24}\.)?\s*$`)},
}

// retryProseLeads are the marks a row of the agent's own prose is led by, as
// the retry reader tells them: not every CLI's reply mark (screenMarks), as
// Claude Code leads its paused header ("⏺ Session paused") with "⏺", one of
// its reply marks, and that header is a status.
const retryProseLeads = "●•"
