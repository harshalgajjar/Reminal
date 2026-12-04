// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"regexp"
	"sort"
	"testing"
)

// sortedMarks is marks in one order, to compare as a set.
func sortedMarks(s string) string {
	rs := []rune(s)
	sort.Slice(rs, func(i, j int) bool { return rs[i] < rs[j] })
	return string(rs)
}

// The marks the rules read are every CLI's in harnessCLIMarks together. A
// change to the table changes what every CLI's screen is read by, so the
// sets are pinned here: a new mark is added on purpose, with this test.
func TestTheScreenModelReadsEveryCLIsMarks(t *testing.T) {
	for _, c := range []struct{ name, got, want string }{
		{"prompt", screenMarks.prompt, ">›❯"},
		{"reply", screenMarks.reply, "⏺●•✦◆"},
		{"sub", screenMarks.sub, "⎿└"},
		{"answer", screenMarks.answer, "●⎿⏺•✦◆└"},
		{"notice", screenMarks.notice, "■✕●⏺⎿"},
		{"status", screenMarks.status, "✻"},
		{"limit echo answer", limitEchoAnswerMarks, "⏺●⎿"},
	} {
		if sortedMarks(c.got) != sortedMarks(c.want) {
			t.Errorf("%s marks: %q, want %q", c.name, c.got, c.want)
		}
	}
}

// A CLI's marked sign-in rows are read by its notice marks in the table:
// Claude Code's, drawn "⏺" by some fonts where others draw "●", read alike.
func TestAMarkedRowIsReadByItsCLIsNoticeMarks(t *testing.T) {
	for _, mark := range []string{"●", "⏺", "⎿"} {
		signedOut := "❯ hello\n" + mark + " Not signed in to Claude. Run /login first.\n\n❯  \n  ⏵⏵ accept edits on\n  ? for shortcuts"
		if !harnessProblemIn(harnessTail(signedOut, harnessRows), "claude") {
			t.Errorf("led by %q: not read as signed out:\n%s", mark, signedOut)
		}
		refused := "❯ hello\n" + mark + " AWS credentials expired or invalid · run `aws sso login --profile dev` and retry · API Error: 401 ExpiredTokenException\n❯  "
		if !harnessKeyRefusedBy(harnessTail(refused, harnessRows), "claude") {
			t.Errorf("led by %q: not read as a credential refused:\n%s", mark, refused)
		}
	}
	// A mark that is no notice mark of Claude Code's, in its conversation, is
	// not its row.
	other := "❯ hello\n■ Not signed in to Claude. Run /login first.\n❯ hi\n⏺ Hello.\n❯  \n  status line\n  ? for shortcuts"
	if harnessProblemIn(harnessTail(other, harnessRows), "claude") {
		t.Errorf("led by Codex's mark: read as Claude Code's:\n%s", other)
	}
}

// A known CLI's screen is read by its own marks: Qwen Code leads its info
// rows with "●", Claude Code's reply, so on Qwen Code's screen "●" after the
// person's message is no reply, and its notice stays current; its own "◆"
// reply works it past. With the CLI not known, every CLI's marks are read,
// "●" a reply among them.
func TestAKnownCLIIsReadByItsOwnMarks(t *testing.T) {
	notice := "✕ Refresh token expired or invalid. Please use /auth to re-authenticate.\n\n> hi\n\n"
	idle := "\n╭──────────────────────────────────────────╮\n│ >   Type your message                     │\n╰──────────────────────────────────────────╯\n  ~/project        no sandbox        qwen3-coder"
	info := notice + "●︎ YOLO mode on\n" + idle
	if !harnessProblemIn(info, "qwen") {
		t.Errorf("Qwen Code's info row after a message read as its reply:\n%s", info)
	}
	reply := notice + "◆︎ Done: the tests pass.\n" + idle
	if harnessProblemIn(reply, "qwen") {
		t.Errorf("Qwen Code's reply after a message did not work its notice past:\n%s", reply)
	}
	if harnessProblemIn(info, "") {
		t.Errorf("with the CLI not known, every CLI's marks are read and \"●\" is a reply:\n%s", info)
	}
}

// The paused header is Claude Code's: led by a prompt, status or sub-row
// mark, or by Claude Code's own reply mark. Another CLI's reply mark leads
// its agent's own words, never this status.
func TestAPausedHeaderIsLedOnlyByItsOwnMarks(t *testing.T) {
	if got, want := sortedMarks(retryPausedLeads), sortedMarks("●⏺⎿└✻>›❯"); got != want {
		t.Errorf("paused header leads: %q, want %q", got, want)
	}
	for _, c := range []struct {
		row, prog string
		want      retryKind
	}{
		{"⏺ Session paused", "claude", harnessRetryOwn},
		{"✦ Session paused while you look over the plan, say go when ready.", "gemini", harnessRetryNone},
		{"◆ Session paused until the migration review is done.", "", harnessRetryNone},
		{"◆︎ Session paused until the migration review is done.", "qwen", harnessRetryNone},
	} {
		if got := harnessRetryRow(c.row, c.prog); got != c.want {
			t.Errorf("harnessRetryRow(%q, %q) = %v, want %v", c.row, c.prog, got, c.want)
		}
	}
}

// charClass makes each mark a glyph of its own in "[…]": a "-" between two
// is no range, and "]", "^" and "\" are themselves.
func TestCharClassTakesEachMarkAlone(t *testing.T) {
	re := regexp.MustCompile(`^[` + charClass(`a-z]^\`) + `]$`)
	for _, s := range []string{"a", "-", "z", "]", "^", `\`} {
		if !re.MatchString(s) {
			t.Errorf("%q is a mark and was not matched", s)
		}
	}
	if re.MatchString("m") {
		t.Error(`"a-z" was read as a range`)
	}
}
