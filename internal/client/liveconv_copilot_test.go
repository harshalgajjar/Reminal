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

// writeCopilotSession writes a session the way Copilot CLI 1.0.128 keeps
// one: <COPILOT_HOME>/session-state/<id>/workspace.yaml (its folder) and
// events.jsonl, session.start first, then the person's user.message events
// (shapes from the CLI's own session-events schema), among them a helper
// agent's message, the assistant's, an event and fields this does not know,
// and a line that is not JSON.
func writeCopilotSession(t *testing.T, home, id, cwd string, start time.Time, said ...storedSaid) string {
	t.Helper()
	dir := filepath.Join(home, "session-state", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ts := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
	ws := "id: " + id + "\ncwd: " + cwd + "\nclient_name: github/cli\nuser_named: false\ncreated_at: " + ts(start) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "workspace.yaml"), []byte(ws), 0o600); err != nil {
		t.Fatal(err)
	}
	body := `{"type":"session.start","data":{"sessionId":"` + id + `","version":1,"producer":"copilot-agent","copilotVersion":"1.0.128","startTime":"` + ts(start) + `","context":{"cwd":"` + cwd + `"},"new_field":{"x":1}},"id":"e0","timestamp":"` + ts(start) + `","parentId":null}` + "\n" +
		`{"type":"session.model_change","data":{"newModel":"m"},"id":"e1","timestamp":"` + ts(start) + `","parentId":"e0"}` + "\n"
	for i, s := range said {
		body += fmt.Sprintf(`{"type":"user.message","data":{"content":%q,"transformedContent":"<current_datetime>x</current_datetime>\n%s","attachments":[],"agentMode":"interactive","delivery":"idle"},"id":"u%d","timestamp":"%s","parentId":"e1"}`+"\n", s.Text, s.Text, i, ts(s.At)) +
			fmt.Sprintf(`{"type":"user.message","agentId":"helper-1","data":{"content":"helper words %d"},"id":"h%d","timestamp":"%s","parentId":"u%d"}`+"\n", i, i, ts(s.At), i) +
			fmt.Sprintf(`{"type":"assistant.message","data":{"content":"noted","messageId":"m%d"},"id":"a%d","timestamp":"%s","parentId":"u%d"}`+"\n", i, i, ts(s.At), i)
	}
	p := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(p, []byte(body+"not json at all\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	copilotA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	copilotB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	copilotC = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	copilotD = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	copilotE = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
)

// Copilot's store, read as its resume reads it: each session's id, folder
// and start, the person's messages with their times; a helper agent's
// messages, other events and fields it does not know passed over; another
// folder's session, one not written since and a folder not named as an id
// are not this folder's conversations.
func TestCopilotStoreReadsItsSessions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COPILOT_HOME", home)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeCopilotSession(t, home, copilotA, "/w", t0, storedSaid{At: t0.Add(10 * time.Second), Text: "my number is 101"}, storedSaid{At: t0.Add(30 * time.Second), Text: "and again"})
	writeCopilotSession(t, home, copilotB, "/w", t0.Add(time.Second), storedSaid{At: t0.Add(20 * time.Second), Text: "my number is 102"})
	writeCopilotSession(t, home, copilotC, "/elsewhere", t0, storedSaid{At: t0.Add(5 * time.Second), Text: "my number is 101"})
	old := writeCopilotSession(t, home, copilotD, "/w", t0.Add(-48*time.Hour))
	_ = os.Chtimes(old, t0.Add(-48*time.Hour), t0.Add(-48*time.Hour))
	writeCopilotSession(t, home, "not-an-id; rm", "/w", t0, storedSaid{At: t0.Add(5 * time.Second), Text: "x"})
	got := copilotStore("/w", t0.Add(-time.Minute))
	if len(got) != 2 {
		t.Fatalf("got %d conversations: %+v", len(got), got)
	}
	for _, c := range got {
		if c.Cwd != "/w" || c.Start.IsZero() || (c.ID != copilotA && c.ID != copilotB) {
			t.Fatalf("read %+v", c)
		}
		if c.ID == copilotA && (len(c.Said) != 2 || c.Said[0].Text != "my number is 101" || !c.Said[0].At.Equal(t0.Add(10*time.Second))) {
			t.Fatalf("read %+v", c)
		}
	}
	if _, ok := convStores["copilot"]; !ok {
		t.Error("copilot has no store reader")
	}
}

// Three copilot terminals in one folder each get their own session by the
// words sent in each; one that switched gets the session it switched to;
// one that never sent anything gets none, and words only another folder's
// session holds never give that one.
func TestCopilotReaderGivesEachTerminalItsOwn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COPILOT_HOME", home)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	for i, id := range []string{copilotA, copilotB, copilotC} {
		n := i + 1
		writeCopilotSession(t, home, id, "/w", t0.Add(time.Duration(n)*time.Second),
			storedSaid{At: t0.Add(time.Duration(10*n) * time.Second), Text: fmt.Sprintf("my number is 10%d", n)})
	}
	// Terminal 1 later started a new session (/new) and said more there.
	writeCopilotSession(t, home, copilotD, "/w", t0.Add(time.Minute), storedSaid{At: t0.Add(70 * time.Second), Text: "a new start"})
	writeCopilotSession(t, home, copilotE, "/elsewhere", t0, storedSaid{At: t0.Add(80 * time.Second), Text: "only over there"})
	f := liveConvs["copilot"]
	sent := func(n int) []typedLine {
		return []typedLine{newTypedLine(t0.Add(time.Duration(10*n-1)*time.Second), fmt.Sprintf("my number is 10%d", n))}
	}
	for i, want := range []string{copilotA, copilotB, copilotC} {
		n := i + 1
		if got, _ := f(liveProc{pid: 100 + n, cwd: "/w", started: t0, sent: sent(n)}); got != want {
			t.Errorf("copilot%d: got %q, want %q", n, got, want)
		}
	}
	switched := append(sent(1), newTypedLine(t0.Add(60*time.Second), "/new"), newTypedLine(t0.Add(69*time.Second), "a new start"))
	if got, _ := f(liveProc{pid: 111, cwd: "/w", started: t0, sent: switched}); got != copilotD {
		t.Errorf("switched: got %q, want %q", got, copilotD)
	}
	if got, _ := f(liveProc{pid: 200, cwd: "/w", started: t0}); got != "" {
		t.Errorf("never sent anything: got %q", got)
	}
	other := []typedLine{newTypedLine(t0.Add(79*time.Second), "only over there")}
	if got, _ := f(liveProc{pid: 201, cwd: "/w", started: t0, sent: other}); got != "" {
		t.Errorf("another folder's: got %q", got)
	}
}
