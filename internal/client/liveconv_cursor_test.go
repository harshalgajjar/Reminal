// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// writeCursorChat writes a chat the way the Cursor CLI (2026.12.15) keeps
// one: its transcript, <CURSOR_DATA_DIR>/projects/<folder, letters and
// digits only>/agent-transcripts/<id>/<id>.jsonl, lines of
// {"role":...,"message":{"content":[{"type":"text","text":...}]}} with no
// times, the person's words in <user_query> after the context it adds; a
// helper agent's transcript under subagents/; and the chat's
// <CURSOR_CONFIG_DIR>/chats/<md5 of the folder>/<id>/meta.json (unless
// noMeta).
func writeCursorChat(t *testing.T, cfg, data, cwd, id string, created time.Time, noMeta bool, said ...string) string {
	t.Helper()
	if !noMeta {
		sum := md5.Sum([]byte(cwd))
		dir := filepath.Join(cfg, "chats", hex.EncodeToString(sum[:]), id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		meta := `{"schemaVersion":1,"createdAtMs":` + strconv.FormatInt(created.UnixMilli(), 10) +
			`,"hasConversation":true,"title":"t","cwd":"` + cwd + `"}`
		if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(meta), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(data, "projects", cursorProjectSlug(cwd), "agent-transcripts", id)
	if err := os.MkdirAll(filepath.Join(dir, "subagents"), 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"type":"metadata","metadata":{"overview":"x"}}` + "\n"
	for i, s := range said {
		body += fmt.Sprintf(`{"role":"user","message":{"content":[{"type":"text","text":%q}]}}`+"\n", "<timestamp>now</timestamp>\n<user_query>\n"+s+"\n</user_query>") +
			fmt.Sprintf(`{"role":"assistant","message":{"content":[{"type":"text","text":"noted %d"},{"type":"tool_use","name":"Shell","input":{"command":"ls"}}]}}`+"\n", i)
	}
	body += `{"type":"turn_ended","status":"success"}` + "\nnot json at all\n"
	p := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := `{"role":"user","message":{"content":[{"type":"text","text":"helper words"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "subagents", "99999999-9999-4999-8999-999999999999.jsonl"), []byte(sub), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// cursorProjectSlug is the Cursor CLI's name for a folder's project.
func TestCursorProjectSlug(t *testing.T) {
	for in, want := range map[string]string{
		"/Users/me/my repo.v2/": "Users-me-my-repo-v2",
		"/w":                    "w",
		`C:\code\x`:             "C-code-x",
	} {
		if got := cursorProjectSlug(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func cursorDirs(t *testing.T) (cfg, data string) {
	cfg, data = t.TempDir(), t.TempDir()
	t.Setenv("CURSOR_CONFIG_DIR", cfg)
	t.Setenv("CURSOR_DATA_DIR", data)
	return cfg, data
}

const (
	cursorA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	cursorB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	cursorC = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	cursorD = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	cursorE = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
)

// The Cursor CLI's transcripts, read tolerantly: each chat's id, the
// person's words (out of the context it wraps them in), its start from the
// chat's meta.json; the assistant's lines, a helper agent's transcript and
// lines it does not know passed over. A chat whose meta.json names another
// folder (two folders can share a project name), one not written since and
// one not named as an id are not this folder's.
func TestCursorStoreReadsItsTranscripts(t *testing.T) {
	cfg, data := cursorDirs(t)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeCursorChat(t, cfg, data, "/w/a b", cursorA, t0, false, "my number is 101", "and again")
	writeCursorChat(t, cfg, data, "/w/a b", cursorB, t0, true, "my number is 102")
	writeCursorChat(t, cfg, data, "/w/a-b", cursorC, t0, false, "my number is 101")
	old := writeCursorChat(t, cfg, data, "/w/a b", cursorD, t0, false, "old")
	_ = os.Chtimes(old, t0.Add(-48*time.Hour), t0.Add(-48*time.Hour))
	writeCursorChat(t, cfg, data, "/w/a b", "not-an-id; rm", t0, true, "x")
	got := cursorStore("/w/a b", t0.Add(-time.Minute))
	if len(got) != 2 {
		t.Fatalf("got %d conversations: %+v", len(got), got)
	}
	for _, c := range got {
		switch c.ID {
		case cursorA:
			if len(c.Said) != 2 || c.Said[0].Text != "my number is 101" || !c.Start.Equal(t0) {
				t.Fatalf("read %+v", c)
			}
		case cursorB:
			if len(c.Said) != 1 || c.Said[0].Text != "my number is 102" {
				t.Fatalf("read %+v", c)
			}
		default:
			t.Fatalf("read %+v", c)
		}
	}
}

// Three cursor-agent terminals in one folder each get their own chat by the
// words sent in each; one that switched gets the chat it switched to; one
// that never sent anything gets none, and words only another folder's chat
// holds never give that one.
func TestCursorReaderGivesEachTerminalItsOwn(t *testing.T) {
	cfg, data := cursorDirs(t)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	for i, id := range []string{cursorA, cursorB, cursorC} {
		n := i + 1
		writeCursorChat(t, cfg, data, "/w", id, t0.Add(time.Duration(n)*time.Second), false, fmt.Sprintf("my number is 10%d", n))
	}
	writeCursorChat(t, cfg, data, "/w", cursorD, t0.Add(time.Minute), false, "a new start")
	writeCursorChat(t, cfg, data, "/elsewhere", cursorE, t0, false, "only over there")
	sent := func(n int) []typedLine {
		return []typedLine{newTypedLine(t0.Add(time.Duration(10*n)*time.Second), fmt.Sprintf("my number is 10%d", n))}
	}
	for _, prog := range []string{"cursor-agent", "grok", "agent-host"} {
		f := liveConvs[prog]
		if f == nil {
			t.Fatalf("%s has no reader", prog)
		}
		for i, want := range []string{cursorA, cursorB, cursorC} {
			n := i + 1
			if got, _ := f(liveProc{pid: 100 + n, cwd: "/w", started: t0, sent: sent(n)}); got != want {
				t.Errorf("%s %d: got %q, want %q", prog, n, got, want)
			}
		}
		switched := append(sent(1), newTypedLine(t0.Add(60*time.Second), "/new-chat"), newTypedLine(t0.Add(69*time.Second), "a new start"))
		if got, _ := f(liveProc{pid: 111, cwd: "/w", started: t0, sent: switched}); got != cursorD {
			t.Errorf("%s switched: got %q, want %q", prog, got, cursorD)
		}
		if got, _ := f(liveProc{pid: 200, cwd: "/w", started: t0}); got != "" {
			t.Errorf("%s never sent anything: got %q", prog, got)
		}
		other := []typedLine{newTypedLine(t0.Add(79*time.Second), "only over there")}
		if got, _ := f(liveProc{pid: 201, cwd: "/w", started: t0, sent: other}); got != "" {
			t.Errorf("%s another folder's: got %q", prog, got)
		}
	}
}
