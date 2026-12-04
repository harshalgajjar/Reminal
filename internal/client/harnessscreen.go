// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"strings"
	"unicode"
)

// How the bottom of an agent CLI's screen is read for its health: signed
// out, or its key refused (harnesshealth.go reads it through this model).
//
// Rows. The tail (harnessHealthTail) is read as rows (loginLines), each in
// lower case with its whitespace gone, the blank ones kept: a blank row ends
// a paragraph, and a wrapped row is never joined across one.
//
// Regions. The last harnessLineRows rows with anything on them are the
// bottom: the CLI's status line and its prompt box, its state now. Every row
// above is the conversation: the agent's answers, its tools' output, the
// person's messages, and the CLI's notices as they were drawn, some of them
// long ago.
//
// Marks. A row is told apart by what leads it, before its first letter or
// digit (its lead). Each CLI declares its marks in harnessCLIMarks, once: the
// person's message (prompt), the first row of the model's answer (reply), a
// row under another (sub), and its notices (notice), which its marked
// sign-in rows are also read by (loginMarked).
//
// Person turns. A row led by a prompt mark is the person's: a message they
// sent, echoed ("› fix the tests"), unless it is a slash or a shell command
// ("› /permissions", "! ls"), which the CLI answers by itself.
//
// The one rule (noticeCurrent): a notice on the bottom rows is current; on a
// conversation row it is current until a later turn follows it, a person's
// message and then a reply under it (turnAfter). A reply alone is not one:
// CLIs draw their local info rows with a reply's mark (Codex's "•", Qwen
// Code's "●"), and those need no sign-in. Every notice kind reads through it:
// Claude Code's notice row, a refused key (noticeAt), and a sign-in table's
// row led by a notice mark (signInAt). A sign-in screen's rows carry no such
// mark (a menu's cursor, or nothing), so a screen still drawn is current.
//
// The rules read the marks of the CLI in front when it is known and in
// harnessCLIMarks (marksFor): one CLI's mark can be another's for something
// else (Qwen Code's info rows lead with "●", Claude Code's reply). When the
// CLI is not known (a shell after it exited, an agent run from a path the
// probe does not know), or has no marks of its own in the table, every CLI's
// marks are read together (screenMarks).
//
// Adding a CLI: its marks go in harnessCLIMarks; its sign-in screens and
// login notices in harnessLoginScreens, its refused key in harnessKeyRefusals
// (harnesshealth.go); each row with a case in harnesshealth_rows_test.go,
// and a notice it draws in the conversation with one in
// TestAMarkedLoginNoticeWorkedPastIsNotTheAgents (worked past, and current).

// cliMarks are what a CLI leads its rows with (see the model above). A
// CLI's own local rows (info: "• Permissions updated to …") are not listed:
// no rule reads them, and the person-turn rule keeps them from reading as a
// reply (several CLIs lead them with a reply's mark).
type cliMarks struct {
	prompt string // a person's message, echoed, or the prompt it is typed at
	reply  string // the first row of the model's answer
	sub    string // a row under another: tool output, a local command's
	notice string // a notice's row: an error, a sign-in lapsed
	status string // its own status rows: a turn's spinner, its time
}

// harnessCLIMarks are each CLI's marks, as drawn (from its source or a
// recorded screen). A CLI with none of its own is read by the others'. Its
// notice marks are also what its marked sign-in rows must be led by
// (loginMarked, noticeMarksOf).
var harnessCLIMarks = map[string]cliMarks{
	// Claude Code draws its dot as "⏺" or "●", by the terminal's font.
	"claude": {prompt: "❯", reply: "⏺●", sub: "⎿", notice: "●⏺⎿", status: "✻"},
	// Codex leads its own info rows (new_info_event) with its reply's "•",
	// and a command's output under it with "└".
	"codex":  {prompt: "›", reply: "•", sub: "└", notice: "■"},
	"gemini": {prompt: ">", reply: "✦", notice: "✕"},
	// Qwen Code leads its answers with "◆" and its info rows with "●"
	// (Claude Code's reply mark), each with a text-presentation selector
	// after it (testdata/voice-screens/qwen-idle.txt).
	"qwen": {prompt: ">", reply: "◆", notice: "✕"},
}

// markSet is the marks a screen is read by: one CLI's, or every CLI's.
type markSet struct {
	prompt, reply, sub, notice, status string
	answer                             string // what opens an agent's text: reply and sub
}

// marksFor is the marks prog's screen is read by: its own, when it has them
// in harnessCLIMarks; every CLI's (screenMarks) when it is not known.
func marksFor(prog string) markSet {
	if m, ok := harnessCLIMarks[prog]; ok {
		return markSet{prompt: m.prompt, reply: m.reply, sub: m.sub, notice: m.notice, status: m.status, answer: m.reply + m.sub}
	}
	return screenMarks
}

// noticeMarksOf is prog's notice marks; a CLI with none in harnessCLIMarks
// is a mistake in the tables, found when the package starts.
func noticeMarksOf(prog string) string {
	m := harnessCLIMarks[prog].notice
	if m == "" {
		panic("harnessCLIMarks has no notice marks for " + prog)
	}
	return m
}

// screenMarks are every CLI's marks together: what a screen is read by when
// its CLI is not known.
var screenMarks = func() (all markSet) {
	for _, m := range harnessCLIMarks {
		all.prompt = addMarks(all.prompt, m.prompt)
		all.reply = addMarks(all.reply, m.reply)
		all.answer = addMarks(all.answer, m.reply+m.sub)
		all.notice = addMarks(all.notice, m.notice)
		all.status = addMarks(all.status, m.status)
		all.sub = addMarks(all.sub, m.sub)
	}
	return all
}()

// addMarks is set with marks' glyphs it lacks added.
func addMarks(set, marks string) string {
	for _, r := range marks {
		if !strings.ContainsRune(set, r) {
			set += string(r)
		}
	}
	return set
}

// personCommandLeads mark a person's row as a command the CLI answers by
// itself (a slash command, a shell one), not a message to the model.
const personCommandLeads = "/!"

// harnessLineRows is how many rows with anything on them the bottom is: a
// CLI's own status line and what sits right above its prompt. Higher up is
// the conversation, where an agent's tools print what other programs said:
// a `netlify status` answering "Not logged in. Please log in to see site
// status." is the site's login, not the agent's, and it once held the
// agent's mail and told its supervisor it could not work.
const harnessLineRows = 3

// harnessFrameGlyphs are the sides a dialog draws its rows between: not the
// row's words, so a row that wraps inside one is read as one.
const harnessFrameGlyphs = "│┃║"

// loginLines is a tail's rows, as the model above reads them.
type loginLines struct {
	rows []string
	// drawn is each row as drawn (its case and spaces kept, ANSI already
	// stripped): rows is the flattened form read by the matchers and keyed on,
	// drawn is what a matched row is logged from — redacted — so a device code
	// or a refused key's token is not written out flattened and unmasked.
	drawn []string
	// bottomFrom is where the bottom starts: rows before it are the
	// conversation.
	bottomFrom int
	// marks are what the rows are told apart by (marksFor).
	marks markSet
}

// harnessFlatRows is tail's rows, read by prog's marks ("" when the CLI is
// not known).
func harnessFlatRows(tail, prog string) loginLines {
	l := loginLines{marks: marksFor(prog)}
	for _, row := range strings.Split(tail, "\n") {
		l.drawn = append(l.drawn, row)
		l.rows = append(l.rows, strings.ToLower(strings.Join(strings.Fields(row), "")))
	}
	l.bottomFrom = len(l.rows)
	for n := 0; l.bottomFrom > 0 && n < harnessLineRows; {
		if l.bottomFrom--; l.rows[l.bottomFrom] != "" {
			n++
		}
	}
	return l
}

// wordAt is where s's first letter or digit is, -1 if it has none.
func wordAt(s string) int {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}

// lead is what leads row j, before its first letter or digit; ok false for
// a row with no words (blank, a rule, an empty prompt).
func (l loginLines) lead(j int) (lead string, ok bool) {
	at := wordAt(l.rows[j])
	if at < 0 {
		return "", false
	}
	return l.rows[j][:at], true
}

// core is row i from its first letter or digit, its dialog's side gone, and
// what leads it; ok false if it is no row of a CLI's (no words, or opened by
// a quote, a list item or a heading: an agent's own text).
func (l loginLines) core(i int) (lead, core string, ok bool) {
	lead, ok = l.lead(i)
	if !ok || strings.ContainsAny(lead, limitQuoteGlyphs+limitProseGlyphs) {
		return "", "", false
	}
	return lead, strings.TrimRight(l.rows[i][len(lead):], harnessFrameGlyphs), true
}

// noticeCurrent reports whether a notice read at row i is still the agent's
// state: on the bottom rows, always; on a conversation row, while no later
// turn follows it. The one rule every notice kind reads through.
func (l loginLines) noticeCurrent(i int) bool {
	return i >= l.bottomFrom || !l.turnAfter(i)
}

// turnAfter reports whether a later turn follows row i: a person's message
// below it (not a slash or a shell command), then a reply below that. Only
// conversation rows are read: the bottom's status line and prompt box are
// never a turn (an empty prompt draws its own placeholder text, and a
// person's status line can start with "●"). A sub-row ("⎿": a local
// command's output, a backed-out /login) is no reply, and neither is a row
// with a reply's mark that no message of the person's came before (a CLI's
// info row).
func (l loginLines) turnAfter(i int) bool {
	asked := false
	for j := i + 1; j < l.bottomFrom; j++ {
		lead, ok := l.lead(j)
		if !ok || lead == "" {
			continue
		}
		if strings.ContainsAny(lead, l.marks.prompt) {
			asked = asked || !strings.ContainsAny(lead, personCommandLeads)
			continue
		}
		if asked && strings.ContainsAny(lead, l.marks.reply) {
			return true
		}
	}
	return false
}

// noticeAt reports whether row i is one of rs, a table whose rows are all
// notices (a refused key), and still current.
func (l loginLines) noticeAt(i int, rs []loginRow) bool {
	return l.noticeCurrent(i) && harnessLoginRowIn(l, i, rs)
}

// signInAt reports whether row i is one of rs, a table of sign-in screens and
// notices, and still current: a row led by a notice mark is a notice, read
// through noticeCurrent; any other is a screen's, drawn now.
func (l loginLines) signInAt(i int, rs []loginRow) bool {
	if lead, _, ok := l.core(i); ok && strings.ContainsAny(lead, l.marks.notice) && !l.noticeCurrent(i) {
		return false
	}
	return harnessLoginRowIn(l, i, rs)
}

// inAnswer reports whether row i is a person's text at the prompt ("❯ …"),
// or in the same paragraph as one or as an answer's first row: the rows
// above it, up to one with no words (a blank row, an input box's rule, an
// empty prompt). "● The staging API returned 401:" then "Authentication
// required." is an agent's answer, not a CLI's status line. The row itself
// may be a CLI's notice led by an answer's mark ("● …"); only a prompt's
// makes it the person's.
func (l loginLines) inAnswer(i int) bool {
	for j := i; j >= 0; j-- {
		lead, ok := l.lead(j)
		if !ok {
			return false
		}
		marks := l.marks.answer + l.marks.prompt
		if j == i {
			marks = l.marks.prompt
		}
		if strings.ContainsAny(lead, marks) {
			return true
		}
	}
	return false
}

// charClass is marks as the inside of a regular expression's "[…]": each
// one a glyph of its own, never a range or the class's end ("-", "]", "^"
// and "\" escaped).
func charClass(marks string) string {
	var b strings.Builder
	for _, r := range marks {
		if strings.ContainsRune(`\]^-`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
