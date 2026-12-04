// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"sort"
	"testing"
)

// The marks the rules read are every CLI's in harnessCLIMarks together. A
// change to the table changes what every CLI's screen is read by, so the
// sets are pinned here: a new mark is added on purpose, with this test.
func TestTheScreenModelReadsEveryCLIsMarks(t *testing.T) {
	sorted := func(s string) string {
		rs := []rune(s)
		sort.Slice(rs, func(i, j int) bool { return rs[i] < rs[j] })
		return string(rs)
	}
	for _, c := range []struct{ name, got, want string }{
		{"prompt", screenMarks.prompt, limitPromptGlyphs},
		{"reply", screenMarks.reply, "⏺●•✦"},
		{"answer", screenMarks.answer, limitAnswerGlyphs + "⏺•✦"},
		{"notice", screenMarks.notice, "■✕●⏺⎿"},
	} {
		if sorted(c.got) != sorted(c.want) {
			t.Errorf("%s marks: %q, want %q", c.name, c.got, c.want)
		}
	}
}
