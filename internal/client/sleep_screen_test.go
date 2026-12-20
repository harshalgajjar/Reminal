// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reminal/internal/session"
)

// promptRedraw is the end of a shell's output as a sleeping session saved it
// (staging): readline drawing its prompt again over itself, with \r.
const promptRedraw = "root@x:~/w#\x1b[0m\r\x1b[24G\r\x1b[K\rroot@x:~/w# "

// saveSleeperDump saves out (a session's output) as session id's scrollback,
// as an agent saves it for restore: its ring, and, unless ringOnly (an older
// agent's dump), its rows as its terminal drew them.
func saveSleeperDump(t *testing.T, id, out string, ringOnly bool) {
	t.Helper()
	d := scrollbackDump{Version: scrollbackDumpVersion, NextSeq: 1, BaseCols: 80, BaseRows: 24,
		Entries: []scrollDumpEntry{{Seq: 1, Data: []byte(out)}}}
	if !ringOnly {
		e, err := newSessionScreen(80, 24, 1000)
		if err != nil {
			t.Fatal(err)
		}
		replayDump(e, &d)
		d.History = append(append([]string(nil), e.History()...), renderedScreenRows(e)...)
		d.HistoryCols = 80
		e.Close()
	}
	body, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := session.SealScrollback(id, body)
	if err != nil {
		t.Fatal(err)
	}
	p, err := session.RestoreScrollbackPath(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, sealed, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(p) })
}

func lastRow(screen string) string {
	rows := strings.Split(screen, "\n")
	return rows[len(rows)-1]
}

// The screen a wake answers with is the one the terminal drew: a prompt the
// shell drew again over itself (\r) is one prompt on its row, not two joined
// (the page held a person's keys behind Send on every wake: its live prompt
// never matched "root@x:~/w#root@x:~/w#"). From an older agent's dump (its
// ring alone) too.
func TestSleeperScreenIsItsRenderedRows(t *testing.T) {
	out := ""
	for i := 1; i <= 60; i++ {
		out += fmt.Sprintf("line %02d\r\n", i)
	}
	out += promptRedraw
	for _, ringOnly := range []bool{false, true} {
		id := "WAKEROW1"
		if ringOnly {
			id = "WAKEROW2"
		}
		saveSleeperDump(t, id, out, ringOnly)
		screen, ok := sleeperScreen(id)
		if !ok {
			t.Fatalf("ring only %v: no screen", ringOnly)
		}
		if got := lastRow(screen); got != "root@x:~/w#" {
			t.Errorf("ring only %v: last row %q, want the prompt once", ringOnly, got)
		}
		rows := strings.Split(screen, "\n")
		if len(rows) != lastScreenRows || rows[0] != "line 22" || rows[len(rows)-2] != "line 60" {
			t.Errorf("ring only %v: %d rows, %q .. %q, want the last %d rows", ringOnly, len(rows), rows[0], rows[len(rows)-2], lastScreenRows)
		}
	}
}

// Output with nothing drawn over itself is shown as it was: the rows its
// text has, the same as its output as text (sleeperTranscript) but for blanks
// at a row's end, which the page trims.
func TestSleeperScreenOfPlainOutput(t *testing.T) {
	out := ""
	for i := 1; i <= 60; i++ {
		out += fmt.Sprintf("line %02d\r\n", i)
	}
	out += "root@x:~/w# ls\r\nfile1  file2\r\nroot@x:~/w# "
	saveSleeperDump(t, "WAKEROW3", out, false)
	screen, _ := sleeperScreen("WAKEROW3")
	var want []string
	for i := 61 - (lastScreenRows - 3); i <= 60; i++ {
		want = append(want, fmt.Sprintf("line %02d", i))
	}
	want = append(want, "root@x:~/w# ls", "file1  file2", "root@x:~/w#")
	if got := trimRows(screen); got != strings.Join(want, "\n") {
		t.Fatalf("screen\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}
	text, _, _ := sleeperTranscript("WAKEROW3")
	if got, asText := trimRows(screen), trimRows(lastRows(text)); got != asText {
		t.Fatalf("screen\n%s\nnot its output as text\n%s", got, asText)
	}
}

// lastRows is the last lastScreenRows lines of text.
func lastRows(text string) string {
	rows := strings.Split(strings.TrimRight(text, "\n"), "\n")
	return strings.Join(rows[max(len(rows)-lastScreenRows, 0):], "\n")
}

// trimRows is s with the blanks at each row's end taken off.
func trimRows(s string) string {
	rows := strings.Split(s, "\n")
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	return strings.Join(rows, "\n")
}
