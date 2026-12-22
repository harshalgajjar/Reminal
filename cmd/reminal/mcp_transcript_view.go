// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// defaultTranscriptBytes is the most of a transcript read_transcript hands
// back unless the caller asks for more with max_bytes: the newest 32 KiB, a
// few screens. The session keeps up to 192 KiB; handing all of it to every
// read filled a caller's context with history it did not ask for.
const defaultTranscriptBytes = 32 * 1024

// transcriptView is how much of a transcript a read_transcript caller wants:
// the last Lines lines (0: no line limit), held to MaxBytes (0: the default).
type transcriptView struct {
	Lines    int
	MaxBytes int
}

// transcriptViewArgs reads lines and max_bytes from a tool call; a missing,
// unreadable or negative value is 0, the default.
func transcriptViewArgs(args map[string]any) transcriptView {
	return transcriptView{Lines: argWhole(args, "lines"), MaxBytes: argWhole(args, "max_bytes")}
}

// argWhole is a non-negative whole number from a tool call, 0 when absent.
func argWhole(args map[string]any, key string) int {
	var n int
	switch v := args[key].(type) {
	case float64:
		n = int(v)
	case string:
		if _, err := fmt.Sscan(strings.TrimSpace(v), &n); err != nil {
			return 0
		}
	}
	return max(n, 0)
}

// shape is the part of text the caller asked for — its last v.Lines lines,
// then at most v.MaxBytes bytes of the newest of them — and words saying
// what was left out, "" when nothing was. It reads text from the end, so a
// short tail of a long transcript costs the tail, not the transcript.
func (v transcriptView) shape(text string) (string, string) {
	var cut []string
	if v.Lines > 0 {
		text = strings.TrimRight(text, "\n")
		var more bool
		if text, more = tailLines(text, v.Lines); more {
			cut = append(cut, fmt.Sprintf("the last %d line(s)", v.Lines))
		}
	}
	budget := v.MaxBytes
	if budget <= 0 {
		budget = defaultTranscriptBytes
	}
	var clipped bool
	if text, clipped = tailBytes(text, budget); clipped {
		cut = append(cut, fmt.Sprintf("the newest %d bytes", budget))
	}
	if len(cut) == 0 {
		return text, ""
	}
	return text, "older output left out: showing " + strings.Join(cut, ", cut to ") +
		"; pass lines (the last N lines) or max_bytes for a different amount"
}

// tailLines is the last n lines of s, and whether any came before them.
func tailLines(s string, n int) (string, bool) {
	end := len(s)
	for range n {
		i := strings.LastIndexByte(s[:end], '\n')
		if i < 0 {
			return s, false
		}
		end = i
	}
	return s[end+1:], true
}

// tailBytes is at most the last limit bytes of s, starting on a whole
// character and, where the cut fell inside a line, at the next line; and
// whether anything was dropped.
func tailBytes(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	at := len(s) - limit
	if s[at-1] != '\n' {
		if i := strings.IndexByte(s[at:], '\n'); i >= 0 && at+i+1 < len(s) {
			at += i + 1
		}
	}
	for at < len(s) && !utf8.RuneStart(s[at]) {
		at++
	}
	return s[at:], true
}
