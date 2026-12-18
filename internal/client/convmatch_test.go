// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"testing"
	"time"
)

// The conversation holding the newest line sent in this terminal is this
// session's: three siblings in one folder each say their own words and each
// gets its own; one that switched (a /clear, then words) gets the new one;
// one whose words two conversations hold (the same "go on" sent everywhere
// at once) is told by its older lines; words sent long before a
// conversation wrote them, or none of it, are no match.
func TestConvByPromptsIsTheConversationOfTheWordsSentHere(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	conv := func(id string, said ...storedSaid) storedConv {
		return storedConv{ID: id, Cwd: "/w", Start: at(0), Said: said}
	}
	said := func(s int, text string) storedSaid { return storedSaid{At: at(s), Text: text} }
	sent := func(s int, text string) typedLine { return newTypedLine(at(s), text) }
	convs := []storedConv{
		conv("A", said(10, "my number is 101"), said(60, "go on")),
		conv("B", said(20, "my number is 102"), said(60, "go on")),
		conv("C", said(30, "my number is 103")),
		conv("D", said(50, "after the clear, 104")),
	}
	cases := []struct {
		name string
		sent []typedLine
		want string
	}{
		{"its own words", []typedLine{sent(9, "my number is 101")}, "A"},
		{"a sibling's own", []typedLine{sent(19, "my number is 102")}, "B"},
		{"typed with other spacing", []typedLine{sent(29, "my  number is 103 ")}, "C"},
		{"switched: the newest line's", []typedLine{sent(29, "my number is 103"), sent(40, "/clear"), sent(49, "after the clear, 104")}, "D"},
		{"the same words everywhere: the older lines tell", []typedLine{sent(19, "my number is 102"), sent(59, "go on")}, "B"},
		{"the same words, nothing older", []typedLine{sent(59, "go on")}, ""},
		{"written long after it was sent", []typedLine{sent(10-int(saidWithin/time.Second)-5, "my number is 101")}, ""},
		{"not written yet: the older line's", []typedLine{sent(9, "my number is 101"), sent(70, "not there yet")}, "A"},
		{"never sent anything", nil, ""},
		// Typed while the agent was busy: it wrote it when its turn came,
		// minutes after (within saidWithin).
		{"queued while busy", []typedLine{sent(30-240, "my number is 103")}, "C"},
		// A paste over several lines, kept with its line ends as one message.
		{"a paste over lines", []typedLine{sent(49, "after the\nclear,\n104")}, "D"},
	}
	for _, c := range cases {
		if got, _ := convByPrompts(convs, c.sent); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
