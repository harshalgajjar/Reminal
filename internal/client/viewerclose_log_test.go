// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"strings"
	"testing"

	"reminal/internal/protocol"
)

// A viewer socket's close, as the relay tells it, is logged on one line: its
// close code and reason, how long since that socket last sent anything, why
// the page had dialled it, and why the page redialled after it (the reason
// the next socket gave in its first message: no echo, back, a hedge...).
// That is what tells a silent socket on a phone's link from a page that
// closed on purpose.
func TestViewerCloseLogLine(t *testing.T) {
	var m protocol.Message
	raw := `{"type":"closed","error":"viewer disconnected","count":1,"close_code":1006,"close_reason":"gone","idle_ms":8200,"why":"back","redial_why":"no echo","unknown_later":true}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("the relay's close does not decode: %v", err)
	}
	line := viewerCloseLine(m)
	for _, want := range []string{"code 1006", `reason "gone"`, "8200ms since its last frame", "dialled for: back", "redialled for: no echo", "1 still active"} {
		if !strings.Contains(line, want) {
			t.Errorf("close line %q lacks %q", line, want)
		}
	}
	if strings.Contains(line, "\n") {
		t.Errorf("close line spans lines: %q", line)
	}
}

func TestViewerCloseLogLineFromAnOlderRelay(t *testing.T) {
	// A relay that predates these fields: the line still comes, saying what
	// it does not know rather than inventing it.
	line := viewerCloseLine(protocol.Message{Type: protocol.TypeClosed, Error: "viewer disconnected", Count: 0})
	for _, want := range []string{"code ?", "last frame ?", "dialled for: ?", "redialled for: ?"} {
		if !strings.Contains(line, want) {
			t.Errorf("close line %q lacks %q", line, want)
		}
	}
}

func TestViewerCloseLogLineKeepsTheRelaysWordsShort(t *testing.T) {
	// The reason and the whys are the page's and the relay's words: kept to
	// one short, printable line whatever they say.
	m := protocol.Message{Type: protocol.TypeClosed, CloseCode: 1000, CloseReason: strings.Repeat("x", 500) + "\n\x1b[2J", Why: "hedge\nINJECTED", RedialWhy: strings.Repeat("y", 300), IdleMS: 10}
	line := viewerCloseLine(m)
	if len(line) > 300 || strings.ContainsAny(line, "\n\x1b") {
		t.Errorf("close line not kept short and printable: %q", line)
	}
}
