// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"strings"
	"testing"

	"reminal/internal/crypto"
)

// An agent's TUI draws the blank after its "⏺" with a cursor move to a
// column, not a space (Claude Code). Read off the output stream with the
// paint stripped, the row was "⏺xx" in every transcript and search, in what
// scrolled off and on the screen alike. Read from the session's own copy of
// the terminal (what scrolled off, then the screen), it is what was shown.
func TestATranscriptReadsCursorMovedRowsAsShown(t *testing.T) {
	box, err := crypto.NewBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	scr, err := newSessionScreen(40, 6, defaultScreenLines)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(scr.Close)
	a := &Agent{box: box, buf: newScrollback(1 << 20), screen: scr}
	out := func(s string) {
		t.Helper()
		enc, err := box.Encrypt([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		a.buf.Append(enc)
		if _, err := scr.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	// A row drawn as Claude Code draws it, scrolled off by what follows;
	// then another, still on the screen.
	out("⏺\x1b[3Gscrolled off row\r\n")
	for i := 0; i < 10; i++ {
		out("line\r\n")
	}
	out("⏺\x1b[3Gon the screen\r\n")

	body, err := a.handleTranscriptControl()
	if err != nil {
		t.Fatal(err)
	}
	var tr struct {
		Text      string `json:"text"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(body), &tr); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"⏺ scrolled off row", "⏺ on the screen"} {
		if !strings.Contains(tr.Text, want) {
			t.Errorf("read_transcript lost the row's space: want %q in\n%s", want, tr.Text)
		}
	}
	if tr.Truncated {
		t.Error("a short transcript said truncated")
	}

	body, err = a.handleSearchControl("⏺ (scrolled|on the)")
	if err != nil {
		t.Fatal(err)
	}
	var hits struct {
		Hits []string `json:"hits"`
	}
	if err := json.Unmarshal([]byte(body), &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits.Hits) != 2 {
		t.Errorf("search_sessions found %d of the 2 rows by what they show: %q", len(hits.Hits), hits.Hits)
	}
}
