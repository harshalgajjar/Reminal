// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeRollout writes a Codex rollout as codex-cli 0.179 does
// (sessions/YYYY/MM/DD/rollout-<time>-<id>.jsonl): session_meta first, then
// the conversation, other record kinds and fields it does not know among it.
func writeRollout(t *testing.T, home, id, cwd, source string, start time.Time, said ...storedSaid) string {
	t.Helper()
	dir := filepath.Join(home, "sessions", start.Format("2006"), start.Format("01"), start.Format("02"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ts := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
	body := `{"timestamp":"` + ts(start) + `","ordinal":0,"type":"session_meta","payload":{"session_id":"` + id + `","id":"` + id + `","timestamp":"` + ts(start) + `","cwd":"` + cwd + `","originator":"codex-tui","cli_version":"0.179.0","source":` + source + `,"new_field":{"x":1}}}` + "\n" +
		`{"timestamp":"` + ts(start) + `","ordinal":1,"type":"world_state","payload":{"full":true}}` + "\n" +
		`{"timestamp":"` + ts(start) + `","ordinal":2,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>cwd</environment_context>"}]}}` + "\n"
	for i, s := range said {
		body += fmt.Sprintf(`{"timestamp":"%s","ordinal":%d,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":%q}]}}`+"\n", ts(s.At), 3+2*i, s.Text) +
			fmt.Sprintf(`{"timestamp":"%s","ordinal":%d,"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"noted"}]}}`+"\n", ts(s.At), 4+2*i)
	}
	p := filepath.Join(dir, "rollout-"+start.Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
	if err := os.WriteFile(p, []byte(body+"not json at all\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	codexA = "01a2871a-87e1-74a3-95eb-08c790cfb522"
	codexB = "01a2871a-8992-7bb0-ab89-53ce877688cc"
	codexC = "01a2871a-9310-7272-90dd-124c3163a2e1"
)

// Codex's store, read as its resume reads it: each rollout's id, folder and
// start from session_meta, the person's messages with their times; other
// records and fields it does not know passed over; a helper agent's
// rollout, another folder's, and one not written since are not this
// folder's conversations.
func TestCodexStoreReadsItsRollouts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeRollout(t, home, codexA, "/w", `"cli"`, t0, storedSaid{At: t0.Add(10 * time.Second), Text: "my number is 101"})
	writeRollout(t, home, codexB, "/w", `"cli"`, t0.Add(time.Second), storedSaid{At: t0.Add(20 * time.Second), Text: "my number is 102"})
	writeRollout(t, home, codexC, "/elsewhere", `"cli"`, t0, storedSaid{At: t0.Add(5 * time.Second), Text: "my number is 101"})
	writeRollout(t, home, "01a2871a-aaaa-7272-90dd-124c3163a2e1", "/w", `{"subagent":{"depth":1}}`, t0, storedSaid{At: t0.Add(15 * time.Second), Text: "helper"})
	old := writeRollout(t, home, "01a2871a-bbbb-7272-90dd-124c3163a2e1", "/w", `"cli"`, t0.Add(-48*time.Hour))
	_ = os.Chtimes(old, t0.Add(-48*time.Hour), t0.Add(-48*time.Hour))
	got := codexStore("/w", t0.Add(-time.Minute))
	if len(got) != 2 {
		t.Fatalf("got %d conversations: %+v", len(got), got)
	}
	for _, c := range got {
		if c.Cwd != "/w" || len(c.Said) != 2 || c.Said[1].Text == "" || c.Start.IsZero() {
			t.Fatalf("read %+v", c)
		}
	}
}

// Three codex terminals in one folder share Codex's one server, and each
// gets its own conversation by the words sent in it: the rig's failure
// (codex1 back on codex3's conversation) is the case. One never sent
// anything gets none, so it starts afresh.
func TestCodexReaderGivesEachTerminalItsOwn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	for i, id := range []string{codexA, codexB, codexC} {
		n := i + 1
		writeRollout(t, home, id, "/w", `"cli"`, t0.Add(time.Duration(n)*time.Second),
			storedSaid{At: t0.Add(time.Duration(10*n) * time.Second), Text: fmt.Sprintf("my number is 10%d", n)})
	}
	f := liveConvs["codex"]
	for i, want := range []string{codexA, codexB, codexC} {
		n := i + 1
		sent := []typedLine{newTypedLine(t0.Add(time.Duration(10*n-1)*time.Second), fmt.Sprintf("my number is 10%d", n))}
		if got, _ := f(liveProc{pid: 100 + n, cwd: "/w", started: t0, sent: sent}); got != want {
			t.Errorf("codex%d: got %q, want %q", n, got, want)
		}
	}
	if got, _ := f(liveProc{pid: 200, cwd: "/w", started: t0}); got != "" {
		t.Errorf("never sent anything: got %q", got)
	}
}
