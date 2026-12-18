// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"testing"
	"time"
)

// Lines typed in one burst with a Return between them (text of several
// paragraphs typed in by a program, or pasted where the terminal has no
// bracketed paste) are sent lines of their own here, but an agent that reads
// the burst as one paste keeps them as ONE message. That message holds those
// lines, in order: its conversation is this session's. Lines sent apart, or
// in another order, are not one message.
func TestOneMessageHoldsTheLinesOfABurst(t *testing.T) {
	t0 := time.Now().Add(-time.Hour)
	paras := []string{"Your note, said again: here is line one.", "A notice: (quoted) lines come from the program.", "/not a command here"}
	stored := "Your note, said again: here is line one.\n\nA notice: (quoted) lines come from the program.\n/not a command here"
	own := storedConv{ID: "own", Said: []storedSaid{{At: t0.Add(2 * time.Second), Text: stored}}}
	other := storedConv{ID: "other", Said: []storedSaid{{At: t0.Add(2 * time.Second), Text: "something else"}}}
	burst := func(gap time.Duration, order ...int) []typedLine {
		var out []typedLine
		for k, i := range order {
			out = append(out, newTypedLine(t0.Add(time.Duration(k)*gap), paras[i]))
		}
		return out
	}
	if got, _ := convByPrompts([]storedConv{other, own}, burst(0, 0, 1, 2)); got != "own" {
		t.Errorf("one burst, kept as one message: got %q, want own", got)
	}
	if got, _ := convByPrompts([]storedConv{other, own}, append([]typedLine{newTypedLine(t0.Add(-time.Minute), "earlier words")}, burst(time.Millisecond, 0, 1, 2)...)); got != "own" {
		t.Errorf("a burst after an earlier line: got %q, want own", got)
	}
	if got, _ := convByPrompts([]storedConv{other, own}, burst(0, 1, 0, 2)); got != "" {
		t.Errorf("the lines in another order: got %q, want none", got)
	}
	if got, _ := convByPrompts([]storedConv{other, own}, burst(time.Minute, 0, 1, 2)); got != "" {
		t.Errorf("the lines sent a minute apart: got %q, want none", got)
	}
	if got, _ := convByPrompts([]storedConv{other, own}, burst(0, 0, 1)); got != "" {
		t.Errorf("only part of the message sent here: got %q, want none", got)
	}
}
