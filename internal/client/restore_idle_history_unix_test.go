// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A session gone quiet does not keep its history rendered between restore
// saves: once a save finds no output since the last dump, the rendered
// history that dump carried (some 4-6 MB for a long coloured scrollback) is
// let go, and the next dump renders it again, the same.
func TestAQuietSessionLetsGoOfItsRenderedHistory(t *testing.T) {
	isolateHome(t)
	a := quietShell(t, `i=1; while [ $i -le 3000 ]; do printf '\033[32mline %d\033[0m of the history\n' $i; i=$((i+1)); done; printf '$ '`)
	a.sessionID, a.pin = "QUIET001", "123456"
	a.scrollbackLines = 10000
	a.screen.SetMaxLines(a.scrollbackLines)
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(a.shown(t), "line 3000\x1b[0m of the history") || !strings.HasSuffix(a.shown(t), "$ ") {
		if time.Now().After(deadline) {
			t.Fatalf("the shell's output never came: %q", a.shown(t))
		}
		time.Sleep(20 * time.Millisecond)
	}

	dump := func(name string) scrollbackDump {
		t.Helper()
		p := filepath.Join(t.TempDir(), name)
		if err := a.writeScrollbackDumpTo(p, func(b []byte) ([]byte, error) { return b, nil }); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var d scrollbackDump
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	held := func() (cache, screen bool) {
		a.screenMu.Lock()
		defer a.screenMu.Unlock()
		a.screen.mu.Lock()
		defer a.screen.mu.Unlock()
		return a.histCache != nil, a.screen.history != nil || a.screen.mainHistory != nil
	}

	a.saveRestore() // output since the last dump: dumped
	if c, s := held(); !c || !s {
		t.Fatalf("fixture: the save's dump kept no rendered history (cache %v, screen %v)", c, s)
	}
	before := dump("before")
	if len(before.History) < 3000 {
		t.Fatalf("fixture: the dump carried %d lines of history", len(before.History))
	}

	a.saveRestore() // nothing since: the session is quiet
	if c, s := held(); c || s {
		t.Errorf("a quiet session still holds its rendered history after a save (the dump's cache %v, the screen's %v)", c, s)
	}

	after := dump("after")
	if !slices.Equal(before.History, after.History) || before.HistoryCols != after.HistoryCols || before.NextSeq != after.NextSeq || len(before.Entries) != len(after.Entries) {
		t.Errorf("the dump after the history was let go differs: %d lines (cols %d, seq %d, %d entries), before %d (cols %d, seq %d, %d entries)",
			len(after.History), after.HistoryCols, after.NextSeq, len(after.Entries), len(before.History), before.HistoryCols, before.NextSeq, len(before.Entries))
	}
}
