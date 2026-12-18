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
)

// piSaid is the entries pi 1.10 appends for one thing the person said
// (SessionManager): their message, a "message" entry whose message has role
// "user" and a list of text parts; the model's answer; a tool's result
// (role "toolResult"); an extension's own entry ("custom"); and a kind this
// does not know.
func piSaid(s storedSaid) string {
	at := s.At.UTC().Format("2006-01-02T15:04:05.000Z")
	ms := s.At.UnixMilli()
	return fmt.Sprintf(`{"type":"message","id":"a1","parentId":"p","timestamp":%q,"message":{"role":"user","content":[{"type":"text","text":%q}],"timestamp":%d},"new_field":1}`, at, s.Text, ms) + "\n" +
		fmt.Sprintf(`{"type":"message","id":"a2","parentId":"a1","timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":"noted"}],"api":"x","provider":"p","model":"m","usage":{},"stopReason":"stop","timestamp":%d}}`, at, ms) + "\n" +
		fmt.Sprintf(`{"type":"message","id":"a3","parentId":"a2","timestamp":%q,"message":{"role":"toolResult","toolCallId":"t","toolName":"x","content":[{"type":"text","text":"tool says"}],"isError":false,"timestamp":%d}}`, at, ms) + "\n" +
		fmt.Sprintf(`{"type":"custom","id":"a4","parentId":"a3","timestamp":%q,"customType":"ext","data":{"text":"an extension's"}}`, at) + "\n" +
		fmt.Sprintf(`{"type":"some_new_kind","id":"a5","parentId":"a4","timestamp":%q,"message":{"role":"user","content":"not the person's"}}`, at) + "\n"
}

// writePiConv writes a session as pi 1.10 keeps it: <PI_CODING_AGENT_DIR,
// else ~/.pi/agent>/sessions/--<cwd, its first "/" dropped and "/" "\" ":"
// made "-">--/<header time, ":" and "." made "-">_<id>.jsonl, its first line
// the header {"type":"session","version","id","timestamp","cwd"}, then
// entries.
func writePiConv(t *testing.T, agentDir, cwd, id string, start time.Time, said ...storedSaid) string {
	t.Helper()
	dir := filepath.Join(agentDir, "sessions", "--"+strings.ReplaceAll(strings.TrimPrefix(cwd, "/"), "/", "-")+"--")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ts := start.UTC().Format("2006-01-02T15:04:05.000Z")
	body := fmt.Sprintf(`{"type":"session","version":3,"id":%q,"timestamp":%q,"cwd":%q}`, id, ts, cwd) + "\n" +
		fmt.Sprintf(`{"type":"model_change","id":"3d8c0351","parentId":null,"timestamp":%q,"provider":"ollama","modelId":"m"}`, ts) + "\n"
	for _, s := range said {
		body += piSaid(s)
	}
	p := filepath.Join(dir, strings.NewReplacer(":", "-", ".", "-").Replace(ts)+"_"+id+".jsonl")
	if err := os.WriteFile(p, []byte(body+"not json at all\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	piA = "01a0d97c-acc3-79ec-b85c-fb567264b57e"
	piB = "01a0d97c-e5a1-7bf1-8a44-eccbdcfa889c"
	piC = "01a0d97d-0b12-7c3e-9f00-1234567890ab"
	piD = "01a0d97e-1c23-7d4f-8a11-234567890abc"
)

// pi's store, read as its resume reads it: a session's id, folder (the
// header's cwd, exactly: /w/proj and /w-proj share a folder name), start
// and the person's words with their times (also when a message's content is
// plain text); answers, tools' results, extensions' entries and kinds it
// does not know passed over. One not written since is not read.
func TestPiStoreReadsItsSessions(t *testing.T) {
	isolateHome(t)
	agent := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	writePiConv(t, agent, "/w/proj", piA, t0, storedSaid{At: t0.Add(10 * time.Second), Text: "my number is 101"}, storedSaid{At: t0.Add(11 * time.Second), Text: "and more"})
	p := writePiConv(t, agent, "/w/proj", piB, t0, storedSaid{At: t0.Add(20 * time.Second), Text: "my number is 102"})
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(f, `{"type":"message","id":"b1","parentId":"a5","timestamp":%q,"message":{"role":"user","content":"and more","timestamp":1}}`+"\n", t0.Add(21*time.Second).UTC().Format(time.RFC3339Nano))
	f.Close()
	writePiConv(t, agent, "/w-proj", piC, t0, storedSaid{At: t0.Add(5 * time.Second), Text: "my number is 101"})
	old := writePiConv(t, agent, "/w/proj", piD, t0.Add(-48*time.Hour), storedSaid{At: t0.Add(-48 * time.Hour), Text: "long ago"})
	_ = os.Chtimes(old, t0.Add(-48*time.Hour), t0.Add(-48*time.Hour))
	got := piStore("/w/proj", t0.Add(-time.Minute))
	if len(got) != 2 {
		t.Fatalf("got %d sessions: %+v", len(got), got)
	}
	for _, c := range got {
		if c.ID != piA && c.ID != piB || c.Cwd != "/w/proj" || !c.Start.Equal(t0) || len(c.Said) != 2 || c.Said[1].Text != "and more" {
			t.Fatalf("read %+v", c)
		}
		for _, s := range c.Said {
			if strings.Contains(s.Text, "tool says") || strings.Contains(s.Text, "not the person's") || strings.Contains(s.Text, "noted") {
				t.Fatalf("not the person's words: %+v", c)
			}
		}
	}
	if got := piStore("/w-proj", t0.Add(-time.Minute)); len(got) != 1 || got[0].ID != piC {
		t.Errorf("/w-proj: got %+v", got)
	}
	if convStores["pi"] == nil {
		t.Error("pi's store is not registered")
	}
}

// Three pi sessions in one folder each get their own session by the words
// sent in it; one that switched (/new, then words) gets the new one; one
// never sent anything gets none, so it starts afresh; one in another folder,
// even one whose name is kept under the same folder name, never gets one.
func TestPiReaderGivesEachSessionItsOwn(t *testing.T) {
	isolateHome(t)
	agent := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	for i, id := range []string{piA, piB, piC} {
		n := i + 1
		writePiConv(t, agent, "/w/proj", id, t0.Add(time.Duration(n)*time.Second),
			storedSaid{At: t0.Add(time.Duration(10*n) * time.Second), Text: fmt.Sprintf("my number is 10%d", n)})
	}
	f := liveConvs["pi"]
	if f == nil {
		t.Fatal("pi has no reader")
	}
	sent := func(n int) []typedLine {
		return []typedLine{newTypedLine(t0.Add(time.Duration(10*n-1)*time.Second), fmt.Sprintf("my number is 10%d", n))}
	}
	for i, want := range []string{piA, piB, piC} {
		n := i + 1
		if got, _ := f(liveProc{pid: 840 + n, cwd: "/w/proj", started: t0, sent: sent(n)}); got != want {
			t.Errorf("pi%d: got %q, want %q", n, got, want)
		}
	}
	if got, _ := f(liveProc{pid: 900, cwd: "/w/proj", started: t0}); got != "" {
		t.Errorf("never sent anything: got %q", got)
	}
	for _, other := range []string{"/w-proj", "/w/other"} {
		if got, _ := f(liveProc{pid: 901, cwd: other, started: t0, sent: sent(1)}); got != "" {
			t.Errorf("another folder %s: got %q", other, got)
		}
	}
	writePiConv(t, agent, "/w/proj", piD, t0.Add(40*time.Second), storedSaid{At: t0.Add(45 * time.Second), Text: "a fresh start"})
	switched := append(sent(2), newTypedLine(t0.Add(40*time.Second), "/new"), newTypedLine(t0.Add(44*time.Second), "a fresh start"))
	if got, _ := f(liveProc{pid: 842, cwd: "/w/proj", started: t0, sent: switched}); got != piD {
		t.Errorf("switched: got %q, want %q", got, piD)
	}
}
