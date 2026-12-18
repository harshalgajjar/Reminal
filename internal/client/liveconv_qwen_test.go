// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"reminal/internal/session"
)

// writeQwenConv writes a conversation as Qwen Code 0.30 records it
// (ChatRecordingService: <QWEN_HOME, else ~/.qwen>/projects/<folder
// key>/chats/<id>.jsonl): a record per line, each with its time, the
// person's words a "user" record whose message has text parts; a tool's
// result a record of its own, a prompt a mod sent marked as such, and
// fields and kinds this does not know among it.
func writeQwenConv(t *testing.T, base, cwd, id string, start time.Time, said ...storedSaid) string {
	t.Helper()
	dir := filepath.Join(base, "projects", qwenProjectKey(cwd), "chats")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ts := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
	rec := func(at time.Time, typ, prov, rest string) string {
		return fmt.Sprintf(`{"uuid":"u","parentUuid":null,"sessionId":%q,"timestamp":%q,"type":%q,"provenance":%q,"cwd":%q,"version":"0.30.6","gitBranch":"main","new_field":1,%s}`, id, ts(at), typ, prov, cwd, rest) + "\n"
	}
	body := rec(start, "system", "system", `"subtype":"session_start"`)
	for _, s := range said {
		body += rec(s.At, "user", "real_user", fmt.Sprintf(`"executionContext":{"modelId":"m"},"message":{"role":"user","parts":[{"text":%q}]},"promptId":"p"`, s.Text)) +
			rec(s.At, "assistant", "assistant_output", `"message":{"role":"model","parts":[{"functionCall":{"name":"x"}}]}`) +
			rec(s.At, "tool_result", "tool_result", `"message":{"role":"user","parts":[{"functionResponse":{"name":"x","response":{"output":"tool says"}}}]}`) +
			rec(s.At, "user", "mod_prompt", `"message":{"role":"user","parts":[{"text":"a mod's prompt"}]}`) +
			rec(s.At, "assistant", "assistant_output", `"message":{"role":"model","parts":[{"text":"noted"}]}`)
	}
	p := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(p, []byte(body+"not json at all\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	qwenA = "9671bd00-644b-4a9a-8dbf-e3012970d53f"
	qwenB = "a02dd491-be08-4ef1-a78f-7b3eaf1e41b0"
	qwenC = "b13ee5a2-0000-4000-8000-000000000003"
	qwenD = "c24ff6b3-1111-4111-8111-000000000004"
)

// Qwen Code's store, read as its resume reads it: <home>/projects/<the
// folder, every character but a letter or digit made "-">/chats/<id>.jsonl,
// the person's words with their times; a tool's result, a mod's prompt and
// lines it does not know passed over. Another folder's, and one not
// written since, are not this folder's. QWEN_HOME moves its home.
func TestQwenStoreReadsItsChats(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("QWEN_HOME", "")
	t.Setenv("QWEN_RUNTIME_DIR", "")
	base := filepath.Join(home, ".qwen")
	if got := qwenProjectKey("/tmp/my proj.x_y"); got != "-tmp-my-proj-x-y" {
		t.Errorf("folder key: got %q", got)
	}
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeQwenConv(t, base, "/q", qwenA, t0, storedSaid{At: t0.Add(10 * time.Second), Text: "my number is 101"}, storedSaid{At: t0.Add(11 * time.Second), Text: "and more"})
	writeQwenConv(t, base, "/q", qwenB, t0, storedSaid{At: t0.Add(20 * time.Second), Text: "my number is 102"}, storedSaid{At: t0.Add(21 * time.Second), Text: "and more"})
	writeQwenConv(t, base, "/elsewhere", qwenC, t0, storedSaid{At: t0.Add(5 * time.Second), Text: "my number is 101"})
	old := writeQwenConv(t, base, "/q", qwenD, t0.Add(-48*time.Hour), storedSaid{At: t0.Add(-48 * time.Hour), Text: "long ago"})
	_ = os.Chtimes(old, t0.Add(-48*time.Hour), t0.Add(-48*time.Hour))
	got := qwenStore("/q", t0.Add(-time.Minute))
	if len(got) != 2 {
		t.Fatalf("got %d conversations: %+v", len(got), got)
	}
	for _, c := range got {
		if c.ID != qwenA && c.ID != qwenB || c.Cwd != "/q" || !c.Start.Equal(t0) || len(c.Said) != 2 || c.Said[1].Text != "and more" {
			t.Fatalf("read %+v", c)
		}
		for _, s := range c.Said {
			if strings.Contains(s.Text, "tool says") || strings.Contains(s.Text, "mod's") {
				t.Fatalf("not the person's words: %+v", c)
			}
		}
	}
	if convStores["qwen"] == nil {
		t.Error("qwen's store is not registered")
	}
	moved := t.TempDir()
	t.Setenv("QWEN_HOME", moved)
	writeQwenConv(t, moved, "/q", qwenC, t0, storedSaid{At: t0.Add(5 * time.Second), Text: "moved"})
	if got := qwenStore("/q", t0.Add(-time.Minute)); len(got) != 1 || got[0].ID != qwenC {
		t.Errorf("QWEN_HOME: got %+v", got)
	}
}

// Three Qwen Code sessions in one folder each get their own conversation by
// the words sent in it; one that switched (/clear, then words) gets the new
// one; one never sent anything gets none, so it starts afresh.
func TestQwenReaderGivesEachSessionItsOwn(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("QWEN_HOME", "")
	t.Setenv("QWEN_RUNTIME_DIR", "")
	base := filepath.Join(home, ".qwen")
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	for i, id := range []string{qwenA, qwenB, qwenC} {
		n := i + 1
		writeQwenConv(t, base, "/q", id, t0.Add(time.Duration(n)*time.Second),
			storedSaid{At: t0.Add(time.Duration(10*n) * time.Second), Text: fmt.Sprintf("my number is 10%d", n)})
	}
	f := liveConvs["qwen"]
	sent := func(n int) []typedLine {
		return []typedLine{newTypedLine(t0.Add(time.Duration(10*n-1)*time.Second), fmt.Sprintf("my number is 10%d", n))}
	}
	for i, want := range []string{qwenA, qwenB, qwenC} {
		n := i + 1
		if got, _ := f(liveProc{pid: 840 + n, cwd: "/q", started: t0, sent: sent(n)}); got != want {
			t.Errorf("qwen%d: got %q, want %q", n, got, want)
		}
	}
	if got, _ := f(liveProc{pid: 900, cwd: "/q", started: t0}); got != "" {
		t.Errorf("never sent anything: got %q", got)
	}
	writeQwenConv(t, base, "/q", qwenD, t0.Add(40*time.Second), storedSaid{At: t0.Add(45 * time.Second), Text: "a fresh start"})
	switched := append(sent(2), newTypedLine(t0.Add(40*time.Second), "/clear"), newTypedLine(t0.Add(44*time.Second), "a fresh start"))
	if got, _ := f(liveProc{pid: 842, cwd: "/q", started: t0, sent: switched}); got != qwenD {
		t.Errorf("switched: got %q, want %q", got, qwenD)
	}
}

// Gemini CLI resumes by id (--resume <uuid>: its own error text names it),
// so two in one folder each resume their own.
func TestGeminiResumeByID(t *testing.T) {
	r := session.Restore{Fg: "gemini", FgArgs: []string{"node", "/usr/local/bin/gemini"}, Conv: "6b229456-6e4c-4a3c-9d7e-1f2a3b4c5d6e"}
	if argv, _ := resumePlan(r, nil); !reflect.DeepEqual(argv, []string{"gemini", "--resume", r.Conv}) {
		t.Errorf("got %q", argv)
	}
	// Two in one folder, each with its own conversation: each resumes its own.
	g := session.Restore{ID: "G", Fg: "gemini", FgArgs: []string{"gemini"}, Cwd: "/w", Conv: "aaaaaaaa-0000-4000-8000-000000000001"}
	h := session.Restore{ID: "H", Fg: "gemini", FgArgs: []string{"gemini"}, Cwd: "/w", Conv: "bbbbbbbb-0000-4000-8000-000000000002"}
	for _, x := range []session.Restore{g, h} {
		if argv, _ := resumePlan(x, []session.Restore{g, h}); !reflect.DeepEqual(argv, []string{"gemini", "--resume", x.Conv}) {
			t.Errorf("%s: got %q", x.ID, argv)
		}
	}
}
