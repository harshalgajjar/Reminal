// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A session that went quiet after a long coloured output, then cleared its
// scrollback, gets a fresh terminal for its copy of the screen, holding the
// same screen and scrollback: a wasm instance never gives memory back, so
// what the output took is the session's for good, unless the instance is
// made again. Made again, nothing a viewer or a dump is given differs.
func TestAQuietSessionGetsAFreshTerminalWithTheSameScreen(t *testing.T) {
	isolateHome(t)
	out := filepath.Join(t.TempDir(), "out")
	var b strings.Builder
	for i := 0; i < 30000; i++ {
		fmt.Fprintf(&b, "%08d", i)
		for k := 0; k < 6; k++ {
			fmt.Fprintf(&b, "\x1b[3%d;4%dm%s", (i+k)%7+1, k%7, strings.Repeat("y", 30))
		}
		b.WriteString("\x1b[0m\n")
	}
	if err := os.WriteFile(out, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	a := quietShell(t, `read go; cat `+out+`; printf '\033[H\033[2J\033[3Jafter the clear\n\033[1;33m$ \033[0m'`)
	a.sessionID, a.pin = "QUIET002", "123456"
	a.scrollbackLines = 10000
	a.screenMu.Lock()
	a.screen.Close()
	a.screen = testScreen(t, 200, 50)
	a.screen.SetMaxLines(a.scrollbackLines)
	a.screenMu.Unlock()
	if _, err := a.term.Write([]byte("go\n")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		a.screenMu.Lock()
		r := a.screen.Render()
		a.screenMu.Unlock()
		if strings.Contains(r, "after the clear") && strings.Contains(r, "$ ") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the output never came: %q", r)
		}
		time.Sleep(50 * time.Millisecond)
	}

	type shown struct {
		history       []string
		render        string
		cursor        string
		alt           bool
		rows, cols, h int
	}
	look := func() shown {
		a.screenMu.Lock()
		defer a.screenMu.Unlock()
		s := a.screen
		return shown{slices.Clone(s.History()), s.Render(), fmt.Sprint(s.CursorPosition()), s.IsAltScreen(), s.HistoryLen(), s.Width(), s.Height()}
	}

	a.saveRestore() // output since the last dump: dumped, the history read
	before := look()
	grown := a.screen.t.MemorySize()

	a.saveRestore() // nothing since: the session is quiet
	now := a.screen.t.MemorySize()
	t.Logf("its terminal held %.1f MiB, made again %.1f MiB", float64(grown)/(1<<20), float64(now)/(1<<20))
	if grown < 16<<20 {
		t.Fatalf("fixture: the output grew the terminal to %.1f MiB only", float64(grown)/(1<<20))
	}
	if now > grown/4 {
		t.Fatalf("a quiet session still holds %.1f MiB of the %.1f its output grew: its memory is never given back", float64(now)/(1<<20), float64(grown)/(1<<20))
	}
	after := look()
	if !slices.Equal(after.history, before.history) {
		t.Errorf("history after the terminal was made again: %d lines, before %d", len(after.history), len(before.history))
	}
	if after.render != before.render || after.cursor != before.cursor || after.alt != before.alt || after.rows != before.rows || after.cols != before.cols || after.h != before.h {
		t.Errorf("the screen after the terminal was made again differs:\nafter  %+v\nbefore %+v", after, before)
	}
}
