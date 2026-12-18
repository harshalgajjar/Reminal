// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"slices"
	"testing"

	"reminal/internal/crypto"
)

// Letting go of the rendered history changes nothing a dump or a join is
// given: on the main screen it is rendered again, the same; on the alternate
// screen, where it cannot be (the terminal formats only the screen it is
// on), the one kept from the main screen is kept.
func TestForgettingTheRenderedHistoryChangesNothingShown(t *testing.T) {
	key, _ := crypto.NewSessionKey()
	box, _ := crypto.NewBox(key)
	a := handoverAgent(t, box)
	for i := 1; i <= 500; i++ {
		a.record([]byte(fmt.Sprintf("\x1b[3%dmline %d\x1b[0m\r\n", i%7+1, i)))
	}
	history := func() []string {
		a.screenMu.Lock()
		defer a.screenMu.Unlock()
		return slices.Clone(a.renderedHistory())
	}
	main := history()
	if len(main) < 470 {
		t.Fatalf("fixture: %d lines of history", len(main))
	}
	a.forgetRenderedHistory()
	if got := history(); !slices.Equal(got, main) {
		t.Fatalf("on the main screen: %d lines after, %d before", len(got), len(main))
	}

	a.record([]byte("\x1b[?1049h\x1b[H\x1b[2Ja full-screen program"))
	alt := history()
	a.forgetRenderedHistory()
	if got := history(); !slices.Equal(got, alt) || len(got) == 0 {
		t.Fatalf("on the alternate screen: %d lines after, %d before", len(got), len(alt))
	}
	a.screenMu.Lock()
	kept := a.screen.mainHistory != nil
	a.screenMu.Unlock()
	if !kept {
		t.Fatal("the main screen's history was let go on the alternate screen: it cannot be rendered again there")
	}
}
