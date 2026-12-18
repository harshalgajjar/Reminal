// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// geminiTS is a time as Gemini CLI writes it (toISOString).
func geminiTS(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// geminiSaid is the records Gemini CLI 0.74.1 appends for one thing the
// person said (ChatRecordingService): their message, a "user" record whose
// content is a list of text parts; the model's answer with a tool call; the
// tool's result, a "user" record with no text; an "info" record; a "$set"
// of the conversation's metadata; and a kind this does not know.
func geminiSaid(s storedSaid) string {
	at := geminiTS(s.At)
	return fmt.Sprintf(`{"id":"m1","timestamp":%q,"type":"user","content":[{"text":%q}],"new_field":1}`, at, s.Text) + "\n" +
		fmt.Sprintf(`{"id":"m2","timestamp":%q,"type":"gemini","content":"noted","toolCalls":[{"id":"t","name":"x","args":{}}],"model":"m"}`, at) + "\n" +
		fmt.Sprintf(`{"id":"m3","timestamp":%q,"type":"user","content":[{"functionResponse":{"name":"x","response":{"output":"tool says"}}}]}`, at) + "\n" +
		fmt.Sprintf(`{"id":"m4","timestamp":%q,"type":"info","content":"an info line"}`, at) + "\n" +
		fmt.Sprintf(`{"$set":{"lastUpdated":%q}}`, at) + "\n" +
		fmt.Sprintf(`{"id":"m5","timestamp":%q,"type":"some_new_kind","content":[{"text":"not the person's"}]}`, at) + "\n"
}

// writeGeminiConv writes a conversation as Gemini CLI 0.74.1 keeps it:
// <GEMINI_CLI_HOME, else home>/.gemini/tmp/<project>/chats/
// session-<YYYY-MM-DDTHH-MM>-<id8>.jsonl, its first line the header
// (sessionId, projectHash: sha256 of the folder, startTime, lastUpdated,
// kind), then the records of each thing said. project is the folder's name
// there, which Gemini CLI picks (projects.json; older versions the hash).
func writeGeminiConv(t *testing.T, home, project, cwd, id, kind string, start time.Time, said ...storedSaid) string {
	t.Helper()
	sum := sha256.Sum256([]byte(cwd))
	body := fmt.Sprintf(`{"sessionId":%q,"projectHash":%q,"startTime":%q,"lastUpdated":%q,"kind":%q}`,
		id, hex.EncodeToString(sum[:]), geminiTS(start), geminiTS(start), kind) + "\n"
	for _, s := range said {
		body += geminiSaid(s)
	}
	name := "session-" + start.UTC().Format("2006-01-02T15-04") + "-" + id[:8] + ".jsonl"
	return writeGeminiFile(t, filepath.Join(home, ".gemini", "tmp", project, "chats", name), body+"not json at all\n")
}

func writeGeminiFile(t *testing.T, p, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	gemA = "6b229456-6e4c-4a3c-9d7e-1f2a3b4c5d6e"
	gemB = "7c33a567-7f5d-4b4d-8e8f-2a3b4c5d6e7f"
	gemC = "8d44b678-8a6e-4c5e-9f90-3b4c5d6e7f80"
	gemD = "9e55c789-9b7f-4d6f-8a01-4c5d6e7f8091"
)

// Gemini CLI's store, read as its resume reads it: a conversation's id,
// folder (projectHash, whatever the project folder is named), start and the
// person's words with their times; the model's answers, tools' results,
// info lines, "$set" lines and kinds it does not know passed over. Another
// folder's (even in a project folder of the same name), a subagent's, and
// one not written since, are not this folder's. GEMINI_CLI_HOME moves it.
func TestGeminiStoreReadsItsChats(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GEMINI_CLI_HOME", "")
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeGeminiConv(t, home, "g", "/g", gemA, "main", t0, storedSaid{At: t0.Add(10 * time.Second), Text: "my number is 101"}, storedSaid{At: t0.Add(11 * time.Second), Text: "and more"})
	sum := sha256.Sum256([]byte("/g"))
	writeGeminiConv(t, home, hex.EncodeToString(sum[:]), "/g", gemB, "", t0, storedSaid{At: t0.Add(20 * time.Second), Text: "my number is 102"}, storedSaid{At: t0.Add(21 * time.Second), Text: "and more"})
	writeGeminiConv(t, home, "g", "/elsewhere", gemC, "main", t0, storedSaid{At: t0.Add(5 * time.Second), Text: "my number is 101"})
	writeGeminiConv(t, home, "g", "/g", gemC, "subagent", t0, storedSaid{At: t0.Add(5 * time.Second), Text: "a subagent's task"})
	old := writeGeminiConv(t, home, "g", "/g", gemD, "main", t0.Add(-48*time.Hour), storedSaid{At: t0.Add(-48 * time.Hour), Text: "long ago"})
	_ = os.Chtimes(old, t0.Add(-48*time.Hour), t0.Add(-48*time.Hour))
	got := geminiStore("/g", t0.Add(-time.Minute))
	if len(got) != 2 {
		t.Fatalf("got %d conversations: %+v", len(got), got)
	}
	for _, c := range got {
		if c.ID != gemA && c.ID != gemB || c.Cwd != "/g" || !c.Start.Equal(t0) || len(c.Said) != 2 || c.Said[1].Text != "and more" {
			t.Fatalf("read %+v", c)
		}
		for _, s := range c.Said {
			if strings.Contains(s.Text, "tool says") || strings.Contains(s.Text, "not the person's") || strings.Contains(s.Text, "noted") {
				t.Fatalf("not the person's words: %+v", c)
			}
		}
	}
	if convStores["gemini"] == nil {
		t.Error("gemini's store is not registered")
	}
	moved := t.TempDir()
	t.Setenv("GEMINI_CLI_HOME", moved)
	writeGeminiConv(t, moved, "g", "/g", gemC, "main", t0, storedSaid{At: t0.Add(5 * time.Second), Text: "moved"})
	if got := geminiStore("/g", t0.Add(-time.Minute)); len(got) != 1 || got[0].ID != gemC {
		t.Errorf("GEMINI_CLI_HOME: got %+v", got)
	}
}

// Three Gemini CLI sessions in one folder each get their own conversation by
// the words sent in it; one that switched (/clear, then words) gets the new
// one; one never sent anything gets none, so it starts afresh; one in
// another folder never gets one of these.
func TestGeminiReaderGivesEachSessionItsOwn(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GEMINI_CLI_HOME", "")
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	for i, id := range []string{gemA, gemB, gemC} {
		n := i + 1
		writeGeminiConv(t, home, "g", "/g", id, "main", t0.Add(time.Duration(n)*time.Second),
			storedSaid{At: t0.Add(time.Duration(10*n) * time.Second), Text: fmt.Sprintf("my number is 10%d", n)})
	}
	f := liveConvs["gemini"]
	if f == nil {
		t.Fatal("gemini has no reader")
	}
	sent := func(n int) []typedLine {
		return []typedLine{newTypedLine(t0.Add(time.Duration(10*n-1)*time.Second), fmt.Sprintf("my number is 10%d", n))}
	}
	for i, want := range []string{gemA, gemB, gemC} {
		n := i + 1
		if got, _ := f(liveProc{pid: 840 + n, cwd: "/g", started: t0, sent: sent(n)}); got != want {
			t.Errorf("gemini%d: got %q, want %q", n, got, want)
		}
	}
	if got, _ := f(liveProc{pid: 900, cwd: "/g", started: t0}); got != "" {
		t.Errorf("never sent anything: got %q", got)
	}
	if got, _ := f(liveProc{pid: 901, cwd: "/other", started: t0, sent: sent(1)}); got != "" {
		t.Errorf("another folder: got %q", got)
	}
	writeGeminiConv(t, home, "g", "/g", gemD, "main", t0.Add(40*time.Second), storedSaid{At: t0.Add(45 * time.Second), Text: "a fresh start"})
	switched := append(sent(2), newTypedLine(t0.Add(40*time.Second), "/clear"), newTypedLine(t0.Add(44*time.Second), "a fresh start"))
	if got, _ := f(liveProc{pid: 842, cwd: "/g", started: t0, sent: switched}); got != gemD {
		t.Errorf("switched: got %q, want %q", got, gemD)
	}
}

// Several Gemini CLI started in one folder within seconds: one deletes an
// earlier one's file before anything was said in it, and that one's later
// records land in a file with no header. Nothing in it says its id (its
// name has only the first 8 characters, and Gemini CLI's own resume cannot
// find it by id either), so that session's conversation is not known: "",
// never a sibling's that holds some of the same words; its siblings still
// get their own. A headerless file in another folder's project is not read.
func TestGeminiHeaderlessFileIsNoOnesConversation(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GEMINI_CLI_HOME", "")
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeGeminiConv(t, home, "g", "/g", gemB, "main", t0.Add(2*time.Second),
		storedSaid{At: t0.Add(20 * time.Second), Text: "hello"}, storedSaid{At: t0.Add(21 * time.Second), Text: "b only"})
	name := "session-" + t0.UTC().Format("2006-01-02T15-04") + "-" + gemA[:8] + ".jsonl"
	writeGeminiFile(t, filepath.Join(home, ".gemini", "tmp", "g", "chats", name),
		geminiSaid(storedSaid{At: t0.Add(25 * time.Second), Text: "hello"})+geminiSaid(storedSaid{At: t0.Add(30 * time.Second), Text: "only here"}))
	writeGeminiFile(t, filepath.Join(home, ".gemini", "tmp", "o", "chats", name), geminiSaid(storedSaid{At: t0.Add(30 * time.Second), Text: "hello"}))
	got := geminiStore("/g", t0.Add(-time.Minute))
	if len(got) != 2 {
		t.Fatalf("got %d conversations: %+v", len(got), got)
	}
	for _, c := range got {
		if c.ID == "" && len(c.Said) != 2 || c.ID != "" && c.ID != gemB {
			t.Errorf("read %+v", c)
		}
	}
	f := liveConvs["gemini"]
	a := []typedLine{newTypedLine(t0.Add(24*time.Second), "hello"), newTypedLine(t0.Add(29*time.Second), "only here")}
	if got, _ := f(liveProc{pid: 841, cwd: "/g", started: t0, sent: a}); got != "" {
		t.Errorf("headerless: got %q, want none", got)
	}
	b := []typedLine{newTypedLine(t0.Add(19*time.Second), "hello"), newTypedLine(t0.Add(21*time.Second), "b only")}
	if got, _ := f(liveProc{pid: 842, cwd: "/g", started: t0, sent: b}); got != gemB {
		t.Errorf("its sibling: got %q, want %q", got, gemB)
	}
}
