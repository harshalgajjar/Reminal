// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// longTranscript is n bytes of numbered terminal lines, as a busy session's
// 192 KiB tail looks.
func longTranscript(n int) string {
	var b strings.Builder
	for i := 0; b.Len() < n+200; i++ {
		fmt.Fprintf(&b, "line %07d some build output at /src/pkg/file.go:%d\n", i, i)
	}
	s := b.String()
	return s[len(s)-n:]
}

type transcriptReply struct {
	Text      string `json:"text"`
	Cut       string `json:"cut"`
	Truncated bool   `json:"truncated"`
}

func readTranscriptReply(t *testing.T, out string) transcriptReply {
	t.Helper()
	var r transcriptReply
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("reply is not JSON: %v\n%s", err, out)
	}
	return r
}

func TestReadTranscriptSchemaTakesLinesAndMaxBytes(t *testing.T) {
	for _, tool := range mcpToolList() {
		if tool["name"] != "read_transcript" {
			continue
		}
		props := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
		for _, k := range []string{"lines", "max_bytes"} {
			if _, ok := props[k]; !ok {
				t.Errorf("read_transcript schema has no %q", k)
			}
		}
		return
	}
	t.Fatal("no read_transcript tool")
}

// The ask that returned 190 KB: lines:3 of a long session is its last three
// lines and a small header.
func TestReadTranscriptLines3IsThreeLines(t *testing.T) {
	text := longTranscript(192*1024) + "\n\n"
	meta := transcriptMeta{ID: "ABCDEFGH", Name: "work", Path: "/src", Machine: "this machine"}
	t0 := time.Now()
	out := formatTranscriptJSON(meta, text, transcriptViewArgs(map[string]any{"lines": float64(3)}))
	took := time.Since(t0)
	t.Logf("lines:3 of %d bytes -> %d bytes in %v", len(text), len(out), took)
	if len(out) > 1024 {
		t.Errorf("lines:3 returned %d bytes, want at most 1024", len(out))
	}
	r := readTranscriptReply(t, out)
	lines := strings.Split(r.Text, "\n")
	want := strings.Split(strings.TrimRight(text, "\n"), "\n")
	want = want[len(want)-3:]
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("text = %q, want the last 3 lines %q", r.Text, want)
	}
	if r.Cut == "" || !r.Truncated {
		t.Errorf("cut = %q truncated = %v, want it said older output was left out", r.Cut, r.Truncated)
	}
}

// No amount asked: the newest 32 KB, not the session's whole 192 KB, cut at a
// line, and said.
func TestReadTranscriptDefaultIsBudgeted(t *testing.T) {
	text := longTranscript(192 * 1024)
	out := formatTranscriptJSON(transcriptMeta{ID: "A"}, text, transcriptViewArgs(nil))
	t.Logf("no amount asked, %d bytes -> %d bytes", len(text), len(out))
	r := readTranscriptReply(t, out)
	if len(r.Text) > defaultTranscriptBytes {
		t.Errorf("default returned %d bytes of text, want at most %d", len(r.Text), defaultTranscriptBytes)
	}
	if !strings.HasPrefix(r.Text, "line ") || !strings.HasSuffix(text, r.Text) {
		t.Errorf("default text does not start on a whole line of the tail: %q", r.Text[:40])
	}
	if r.Cut == "" || !r.Truncated {
		t.Errorf("cut = %q truncated = %v, want it said", r.Cut, r.Truncated)
	}
	more := readTranscriptReply(t, formatTranscriptJSON(transcriptMeta{ID: "A"}, text,
		transcriptViewArgs(map[string]any{"max_bytes": "100000"})))
	if n := len(more.Text); n <= defaultTranscriptBytes || n > 100000 {
		t.Errorf("max_bytes 100000 returned %d bytes", n)
	}
}

// A short transcript comes back whole and unmarked, as before.
func TestReadTranscriptShortIsWhole(t *testing.T) {
	text := "$ ls\na b\n$ "
	for _, args := range []map[string]any{nil, {"lines": float64(10)}} {
		r := readTranscriptReply(t, formatTranscriptJSON(transcriptMeta{ID: "A"}, text, transcriptViewArgs(args)))
		if r.Cut != "" || r.Truncated {
			t.Errorf("%v: cut = %q truncated = %v for a short transcript", args, r.Cut, r.Truncated)
		}
		if args == nil && r.Text != text {
			t.Errorf("default changed a short transcript: %q", r.Text)
		}
	}
}

// Lines and the byte budget together: whichever is smaller wins.
func TestReadTranscriptLinesHeldToMaxBytes(t *testing.T) {
	text := strings.Repeat(strings.Repeat("x", 99)+"\n", 50)
	r := readTranscriptReply(t, formatTranscriptJSON(transcriptMeta{ID: "A"}, text,
		transcriptView{Lines: 20, MaxBytes: 250}))
	if len(r.Text) > 250 || strings.Count(r.Text, "\n") != 1 {
		t.Errorf("lines:20 max_bytes:250 = %d bytes, %d newlines; want two whole lines", len(r.Text), strings.Count(r.Text, "\n"))
	}
	if !strings.Contains(r.Cut, "last 20 line") || !strings.Contains(r.Cut, "250 bytes") {
		t.Errorf("cut = %q, want both limits named", r.Cut)
	}
}

func TestTailBytesKeepsWholeCharacters(t *testing.T) {
	s := strings.Repeat("é", 100) // one line, two bytes a character
	got, cut := tailBytes(s, 51)
	if !cut || !utf8.ValidString(got) || len(got) != 50 {
		t.Errorf("tailBytes = %d bytes valid=%v cut=%v", len(got), utf8.ValidString(got), cut)
	}
}

func TestArgWhole(t *testing.T) {
	for _, c := range []struct {
		v    any
		want int
	}{{float64(3), 3}, {"7", 7}, {float64(-2), 0}, {"x", 0}, {nil, 0}, {true, 0}} {
		if got := argWhole(map[string]any{"n": c.v}, "n"); got != c.want {
			t.Errorf("argWhole(%v) = %d, want %d", c.v, got, c.want)
		}
	}
}

// The tail is read from the end: three lines of a 64 MiB transcript cost the
// three lines. A pass over the whole text takes milliseconds; this, well
// under one.
func TestReadTranscriptTailReadsFromTheEnd(t *testing.T) {
	text := strings.Repeat("some line of build output that goes on a while\n", (64<<20)/48)
	v := transcriptView{Lines: 3, MaxBytes: defaultTranscriptBytes}
	best := time.Hour
	for range 5 {
		t0 := time.Now()
		got, cut := v.shape(text)
		if d := time.Since(t0); d < best {
			best = d
		}
		if strings.Count(got, "\n") != 2 || cut == "" {
			t.Fatalf("shape = %q, %q", got, cut)
		}
	}
	t.Logf("lines:3 of %d MiB: %v", len(text)>>20, best)
	if best > time.Millisecond {
		t.Errorf("lines:3 of a %d MiB transcript took %v, want under 1ms (it must not scan the whole text)", len(text)>>20, best)
	}
}
