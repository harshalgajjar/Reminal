// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
)

// An agent that keeps each conversation as a file of JSON lines named by
// its id (<id>.jsonl, one record per line, each with its time) is read here:
// Claude Code and Qwen Code. Each says, per record, when it was written and
// what the person said in it, if anything (a recordReader).

// recordReader reads one record of a conversation file: when it was
// written (zero when it does not say), and the person's words in it, if it
// is theirs (ok).
type recordReader func(line []byte) (at time.Time, text string, ok bool)

// jsonlStore is the conversations in the folders dirs (one per file,
// <id>.jsonl), written to at or after since. Each is named by its file, and
// cwd is its folder.
func jsonlStore(dirs []string, cwd string, since time.Time, read recordReader) []storedConv {
	var out []storedConv
	seen := map[string]bool{}
	for _, dir := range dirs {
		paths, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		for _, p := range paths {
			if seen[p] {
				continue
			}
			seen[p] = true
			fi, err := os.Stat(p)
			if err != nil || !fi.Mode().IsRegular() || fi.ModTime().Before(since) {
				continue
			}
			id := strings.TrimSuffix(filepath.Base(p), ".jsonl")
			if !liveConvRe.MatchString(id) {
				continue
			}
			c := storedConv{ID: id, Cwd: cwd, Start: jsonlStart(p, read), Said: jsonlSaidSince(p, since, read)}
			out = append(out, c)
		}
	}
	return out
}

// jsonlSaid says whether conversation conv, in the first of the folders dirs
// to have it (<conv>.jsonl), has anything the person said in it, and
// whether any has it. It is read from its start, and only to the person's
// first words: in a conversation that has any, they are near its start,
// however long it has grown.
func jsonlSaid(dirs []string, conv string, read recordReader) (said, there bool) {
	if !liveConvRe.MatchString(conv) {
		return false, false
	}
	for _, dir := range dirs {
		if said, there := jsonlFirstSaid(filepath.Join(dir, conv+".jsonl"), read); there {
			return said, true
		}
	}
	return false, false
}

// jsonlFirstSaid says whether the conversation file path has anything the
// person said in it, read from its start to their first words, and whether
// it could be read.
func jsonlFirstSaid(path string, read recordReader) (said, there bool) {
	f, err := os.Open(path)
	if err != nil {
		return false, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), jsonlLineMax)
	for sc.Scan() {
		if _, text, ok := read(sc.Bytes()); ok && text != "" {
			return true, true
		}
	}
	return false, true
}

// jsonlHead is how many records at a file's start are looked through for
// its first time.
const jsonlHead = 64

// jsonlStart is when the conversation in file path started: its first
// record's time.
func jsonlStart(path string, read recordReader) time.Time {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), jsonlLineMax)
	for i := 0; i < jsonlHead && sc.Scan(); i++ {
		if at, _, _ := read(sc.Bytes()); !at.IsZero() {
			return at
		}
	}
	return time.Time{}
}

// jsonlLineMax is the longest record read; a longer one ends the reading.
const jsonlLineMax = 16 << 20

// jsonlSlack is how far before since a record may be and still not end the
// reading: a file's records are in the order written, give or take.
const jsonlSlack = time.Hour

// jsonlSaidSince is what the person said in file path at or after since, in
// order. A long conversation's file runs to hundreds of megabytes and is
// read on a timer, so only its end is read: back from the last record to
// one written well before since.
func jsonlSaidSince(path string, since time.Time, read recordReader) []storedSaid {
	var said []storedSaid
	eachLineBack(path, func(line []byte) bool {
		at, text, ok := read(line)
		if ok && !at.Before(since) {
			said = append(said, storedSaid{At: at, Text: text})
		}
		return at.IsZero() || !at.Before(since.Add(-jsonlSlack))
	})
	slices.Reverse(said)
	return said
}

// eachLineBack calls each with the lines of file path, last first, until it
// says stop (false), the file's start, or a line longer than jsonlLineMax.
func eachLineBack(path string, each func(line []byte) bool) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return
	}
	off := fi.Size()
	var rest []byte // the part of a line read so far, its start not yet
	step := int64(64 << 10)
	for off > 0 {
		n := min(step, off)
		off -= n
		buf := make([]byte, n, n+int64(len(rest)))
		if _, err := f.ReadAt(buf, off); err != nil {
			return
		}
		rest = append(buf, rest...)
		for {
			i := bytes.LastIndexByte(rest, '\n')
			if i < 0 {
				break
			}
			line := rest[i+1:]
			rest = rest[:i]
			if len(bytes.TrimSpace(line)) > 0 && !each(line) {
				return
			}
		}
		if len(rest) > jsonlLineMax {
			return
		}
		// A line longer than a step: read the next as long, so a long one
		// takes few reads.
		step = max(step, int64(len(rest)))
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		each(rest)
	}
}

// jsKey is folder made a file name the way Claude Code and Qwen Code make
// one in JavaScript (replace(/[^a-zA-Z0-9]/g, "-")): every character but a
// letter or digit becomes "-", one per UTF-16 unit.
func jsKey(folder string) string {
	var b strings.Builder
	for _, r := range folder {
		switch {
		case r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'):
			b.WriteRune(r)
		case utf16.RuneLen(r) == 2:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// folderForms is cwd and, when it differs, cwd with its links followed: an
// agent keys its store by the folder as it saw it, which either may be.
func folderForms(cwd string) []string {
	forms := []string{cwd}
	if real, err := filepath.EvalSymlinks(cwd); err == nil && real != cwd {
		forms = append(forms, real)
	}
	return forms
}
