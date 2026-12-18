// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reminal/internal/session"
)

// writeClaudeConv writes a conversation as Claude Code 2.x keeps it
// (<config>/projects/<folder key>/<id>.jsonl): records with no time first,
// then each thing the person said as a "user" record (its words a string,
// or a list of text parts), each followed by a tool's result (also "user",
// not the person's words) and the answer; fields and record kinds this does
// not know among it, and a line that is not JSON.
func writeClaudeConv(t *testing.T, config, cwd, id string, start time.Time, said ...storedSaid) string {
	t.Helper()
	dir := filepath.Join(config, "projects", claudeStoreKey(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ts := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
	common := fmt.Sprintf(`"cwd":%q,"sessionId":%q,"version":"2.9.1","gitBranch":"main","new_field":{"x":1}`, cwd, id)
	body := `{"type":"mode","mode":"normal","sessionId":"` + id + `"}` + "\n" +
		`{"type":"file-history-snapshot","messageId":"m0","snapshot":{},"isSnapshotUpdate":false}` + "\n" +
		fmt.Sprintf(`{"parentUuid":null,"type":"user","message":{"role":"user","content":"<local-command-caveat>x</local-command-caveat>"},"isMeta":true,"uuid":"u0","timestamp":%q,%s}`, ts(start), common) + "\n"
	for i, s := range said {
		content := fmt.Sprintf("%q", s.Text)
		if i%2 == 1 {
			content = fmt.Sprintf(`[{"type":"text","text":%q},{"type":"image","source":{}}]`, s.Text)
		}
		body += fmt.Sprintf(`{"parentUuid":"p","isSidechain":false,"type":"user","message":{"role":"user","content":%s},"uuid":"u%d","timestamp":%q,"promptId":"x",%s}`, content, i, ts(s.At), common) + "\n" +
			fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t%d","name":"Bash","input":{}}]},"timestamp":%q,%s}`, i, ts(s.At), common) + "\n" +
			fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t%d","content":"tool says: helper words"}]},"toolUseResult":[],"timestamp":%q,%s}`, i, ts(s.At), common) + "\n" +
			fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"noted"}]},"timestamp":%q,%s}`, ts(s.At), common) + "\n"
	}
	p := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(p, []byte(body+"not json at all\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	claudeA = "820b88ea-9c71-4351-91d6-5a0fbb3c6f90"
	claudeB = "6d30e149-14d3-407d-b6a0-5e5a98c1e18c"
	claudeC = "5e34fecd-3a9c-41be-8ce4-7f6aea2ac1c0"
	claudeD = "7458276c-a263-465b-9479-c572d7bbec4a"
)

// Claude Code's folder key is the folder with every character but a letter
// or digit made "-" (each UTF-16 unit of one: the key is made in
// JavaScript); a long one is cut and ends in a hash, found by its start.
func TestClaudeProjectKey(t *testing.T) {
	for in, want := range map[string]string{
		"/Users/h/Desktop/server/GitHub/my-app": "-Users-h-Desktop-server-GitHub-my-app",
		"/tmp/my proj.x_y":                      "-tmp-my-proj-x-y",
		"/w/café/\U0001F600":                    "-w-caf----",
	} {
		if got := claudeStoreKey(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	long := "/" + strings.Repeat("a", 250)
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	key := "-" + strings.Repeat("a", 199) + "-1x2y3z"
	p := filepath.Join(cfg, "projects", key, claudeA+".jsonl")
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, []byte(`{"type":"user","message":{"content":"hi"},"timestamp":"`+time.Now().UTC().Format(time.RFC3339)+`","cwd":"`+long+`","sessionId":"`+claudeA+`"}`+"\n"), 0o600)
	if got := claudeStore(long, time.Now().Add(-time.Hour)); len(got) != 1 || got[0].ID != claudeA {
		t.Errorf("a long folder: got %+v", got)
	}
}

// Claude Code's store, read as its resume reads it: each conversation file
// in the folder's project, its id from its name, the person's words with
// their times (a string or text parts; a tool's result, a record marked
// meta, and lines it does not know passed over). Another folder's, and one
// not written since, are not this folder's.
func TestClaudeStoreReadsItsProjects(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeClaudeConv(t, cfg, "/w", claudeA, t0, storedSaid{At: t0.Add(10 * time.Second), Text: "my number is 101"}, storedSaid{At: t0.Add(11 * time.Second), Text: "and more"})
	writeClaudeConv(t, cfg, "/w", claudeB, t0.Add(time.Second), storedSaid{At: t0.Add(20 * time.Second), Text: "my number is 102"}, storedSaid{At: t0.Add(21 * time.Second), Text: "and more"})
	writeClaudeConv(t, cfg, "/elsewhere", claudeC, t0, storedSaid{At: t0.Add(5 * time.Second), Text: "my number is 101"})
	old := writeClaudeConv(t, cfg, "/w", claudeD, t0.Add(-48*time.Hour), storedSaid{At: t0.Add(-48 * time.Hour), Text: "long ago"})
	_ = os.Chtimes(old, t0.Add(-48*time.Hour), t0.Add(-48*time.Hour))
	// A helper agent's conversation, in a folder of its own under the project.
	sub := filepath.Join(cfg, "projects", claudeStoreKey("/w"), claudeA, "subagents")
	_ = os.MkdirAll(sub, 0o700)
	writeClaudeConv(t, cfg, "/w", "agent-a1b2c3d4", t0)
	_ = os.Rename(filepath.Join(cfg, "projects", claudeStoreKey("/w"), "agent-a1b2c3d4.jsonl"), filepath.Join(sub, "agent-a1b2c3d4.jsonl"))

	got := claudeStore("/w", t0.Add(-time.Minute))
	if len(got) != 2 {
		t.Fatalf("got %d conversations: %+v", len(got), got)
	}
	for _, c := range got {
		if c.ID != claudeA && c.ID != claudeB || c.Cwd != "/w" || c.Start.IsZero() || len(c.Said) != 2 || c.Said[1].Text != "and more" {
			t.Fatalf("read %+v", c)
		}
		for _, s := range c.Said {
			if strings.Contains(s.Text, "tool says") || strings.Contains(s.Text, "caveat") {
				t.Fatalf("not the person's words: %+v", c)
			}
		}
	}
	if convStores["claude"] == nil {
		t.Error("claude's store is not registered")
	}
}

// A conversation file can be very large (a long one runs to hundreds of
// megabytes): only its end, back to what was said since, is read, and a
// record far longer than a read's step is read whole.
func TestClaudeStoreReadsTheEnd(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	p := writeClaudeConv(t, cfg, "/w", claudeA, t0.Add(-72*time.Hour), storedSaid{At: t0.Add(-72 * time.Hour), Text: "long ago"})
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	ts := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
	big := strings.Repeat("x", 300<<10)
	fmt.Fprintf(f, `{"type":"user","message":{"role":"user","content":%q},"timestamp":%q,"cwd":"/w","sessionId":%q}`+"\n", "now this "+big, ts(t0.Add(10*time.Second)), claudeA)
	fmt.Fprintf(f, `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":%q}]},"timestamp":%q,"cwd":"/w","sessionId":%q}`+"\n", big, ts(t0.Add(11*time.Second)), claudeA)
	fmt.Fprintf(f, `{"type":"user","message":{"role":"user","content":"and that"},"timestamp":%q,"cwd":"/w","sessionId":%q}`, ts(t0.Add(12*time.Second)), claudeA) // no line end yet
	f.Close()
	got := claudeStore("/w", t0)
	if len(got) != 1 || len(got[0].Said) != 2 || !strings.HasPrefix(got[0].Said[0].Text, "now this x") || got[0].Said[1].Text != "and that" {
		t.Fatalf("got %d conversations: %.200v", len(got), got)
	}
	if !got[0].Start.Equal(t0.Add(-72 * time.Hour)) {
		t.Errorf("start %v, want %v", got[0].Start, t0.Add(-72*time.Hour))
	}
}

// Three Claude Code sessions in one folder each get their own conversation
// by the words sent in it; one that switched (/clear, then words) gets the
// new one; one never sent anything gets none, so it starts afresh.
func TestClaudeReaderGivesEachSessionItsOwn(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	for i, id := range []string{claudeA, claudeB, claudeC} {
		n := i + 1
		writeClaudeConv(t, cfg, "/w", id, t0.Add(time.Duration(n)*time.Second),
			storedSaid{At: t0.Add(time.Duration(10*n) * time.Second), Text: fmt.Sprintf("my number is 10%d", n)})
	}
	f := liveConvs["claude"]
	sent := func(n int) []typedLine {
		return []typedLine{newTypedLine(t0.Add(time.Duration(10*n-1)*time.Second), fmt.Sprintf("my number is 10%d", n))}
	}
	for i, want := range []string{claudeA, claudeB, claudeC} {
		n := i + 1
		if got, _ := f(liveProc{pid: 100 + n, cwd: "/w", started: t0, sent: sent(n)}); got != want {
			t.Errorf("claude%d: got %q, want %q", n, got, want)
		}
	}
	if got, _ := f(liveProc{pid: 200, cwd: "/w", started: t0}); got != "" {
		t.Errorf("never sent anything: got %q", got)
	}
	// The first session switched: /clear, then words, in a new conversation.
	writeClaudeConv(t, cfg, "/w", claudeD, t0.Add(40*time.Second), storedSaid{At: t0.Add(45 * time.Second), Text: "a fresh start"})
	switched := append(sent(1), newTypedLine(t0.Add(40*time.Second), "/clear"), newTypedLine(t0.Add(44*time.Second), "a fresh start"))
	if got, _ := f(liveProc{pid: 101, cwd: "/w", started: t0, sent: switched}); got != claudeD {
		t.Errorf("switched: got %q, want %q", got, claudeD)
	}
}

// The newer of the hook's report and the agent's own store wins: the hook
// may be days old (nothing sent through it since a restart), or newer than
// the last thing said in the store.
func TestAgentConvNewerWins(t *testing.T) {
	isolateHome(t)
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	const id = "AGCONV01"
	saidAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeClaudeConv(t, cfg, "/w", claudeA, saidAt.Add(-time.Minute), storedSaid{At: saidAt, Text: "hello there"})
	pid := os.Getpid() // a process whose folder is read: this one's
	wd, _ := os.Getwd()
	writeClaudeConv(t, cfg, wd, claudeB, saidAt.Add(-time.Minute), storedSaid{At: saidAt, Text: "hello there"})
	sent := []typedLine{newTypedLine(saidAt.Add(-time.Second), "hello there")}

	// No hook report at all: the store alone.
	if got := agentConv("claude", pid, id, sent); got != claudeB {
		t.Fatalf("no hook: got %q", got)
	}
	// A hook report older than what was said: the store.
	if err := session.WriteConv(id, "hook-conversation-1"); err != nil {
		t.Fatal(err)
	}
	p := convFile(t, id)
	_ = os.Chtimes(p, saidAt.Add(-time.Hour), saidAt.Add(-time.Hour))
	if got := agentConv("claude", pid, id, sent); got != claudeB {
		t.Fatalf("stale hook: got %q", got)
	}
	// A hook report newer than what was said: the hook.
	now := time.Now()
	_ = os.Chtimes(p, now, now)
	if got := agentConv("claude", pid, id, sent); got != "hook-conversation-1" {
		t.Fatalf("fresh hook: got %q", got)
	}
	// Nothing sent: the hook, as before.
	if got := agentConv("claude", pid, id, nil); got != "hook-conversation-1" {
		t.Fatalf("nothing sent: got %q", got)
	}
}
