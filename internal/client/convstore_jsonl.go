// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
// read on a timer (every save of every session with an agent in front), so
// only its end is read: back from the last record to one written well
// before since, once; after that only what was added to it since it was
// last read (jsonlTails). Read whole at every save, each of a folder's
// conversations back to the first line sent (hours back), a session's host
// spent most of a CPU parsing them and collecting what that left.
func jsonlSaidSince(path string, since time.Time, read recordReader) []storedSaid {
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	jsonlTails.Lock()
	defer jsonlTails.Unlock()
	now := time.Now()
	for p, t := range jsonlTails.m {
		if now.Sub(t.used) > jsonlTailKeep {
			delete(jsonlTails.m, p)
		}
	}
	t := jsonlTails.m[path]
	if t != nil && since.After(t.since) {
		// Later than it was read for (its first line sent let go): what
		// was read, less what came before.
		t.said = slices.DeleteFunc(t.said, func(s storedSaid) bool { return s.At.Before(since) })
		t.since = since
	}
	if t == nil || !t.since.Equal(since) || !os.SameFile(t.fi, fi) || fi.Size() < t.size {
		said, end := jsonlSaidBack(path, since, read)
		t = &jsonlTail{fi: fi, size: end, since: since, said: said}
		jsonlTails.m[path] = t
	} else if fi.Size() > t.size {
		t.said, t.size = jsonlSaidAdded(path, t.size, since, read, t.said)
	}
	t.used = now
	return slices.Clone(t.said)
}

// jsonlTails is, by file, what jsonlSaidSince last read of it: the file
// (its identity: one written anew is read anew), how far it was read (to the
// end of its last whole line), for what since, and what the person said in
// it at or after since. One kept unused for jsonlTailKeep is let go.
var jsonlTails = struct {
	sync.Mutex
	m map[string]*jsonlTail
}{m: map[string]*jsonlTail{}}

type jsonlTail struct {
	fi    os.FileInfo
	size  int64
	since time.Time
	said  []storedSaid
	used  time.Time
}

const jsonlTailKeep = time.Hour

// jsonlSaidBack is jsonlSaidSince read from the file's end, and how far its
// whole lines run (a last line still being written is read again later).
func jsonlSaidBack(path string, since time.Time, read recordReader) ([]storedSaid, int64) {
	var said []storedSaid
	var tail int64 // a last line with no newline that reads as a record
	end := eachLineBackAt(path, func(line []byte, whole bool) bool {
		at, text, ok := read(line)
		if !whole {
			if at.IsZero() && !ok {
				return true // still being written: read once it ends
			}
			tail = int64(len(line)) // whole but for its newline: read
		}
		if ok && !at.Before(since) {
			said = append(said, storedSaid{At: at, Text: text})
		}
		return at.IsZero() || !at.Before(since.Add(-jsonlSlack))
	})
	slices.Reverse(said)
	return said, end + tail
}

// jsonlSaidAdded reads file path's whole lines from offset from on, adding
// what the person said at or after since to said; and how far it read.
func jsonlSaidAdded(path string, from int64, since time.Time, read recordReader, said []storedSaid) ([]storedSaid, int64) {
	f, err := os.Open(path)
	if err != nil {
		return said, from
	}
	defer f.Close()
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return said, from
	}
	r := bufio.NewReaderSize(f, 64<<10)
	off := from
	for {
		// One line: its bytes counted whole, kept up to jsonlLineMax (a
		// longer one is passed over, as reading back stops at one).
		var line []byte
		var n int64
		long := false
		for {
			chunk, err := r.ReadSlice('\n')
			n += int64(len(chunk))
			if !long {
				if long = len(line)+len(chunk) > jsonlLineMax; long {
					line = nil
				} else {
					line = append(line, chunk...)
				}
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if err != nil {
				return said, off // no whole line more: read on later
			}
			break
		}
		off += n
		if body := bytes.TrimSpace(line); len(body) > 0 {
			if at, text, ok := read(body); ok && !at.Before(since) {
				said = append(said, storedSaid{At: at, Text: text})
			}
		}
	}
}

// eachLineBack calls each with the lines of file path, last first, until it
// says stop (false), the file's start, or a line longer than jsonlLineMax.
func eachLineBack(path string, each func(line []byte) bool) {
	eachLineBackAt(path, func(line []byte, _ bool) bool { return each(line) })
}

// eachLineBackAt is eachLineBack telling, with each line,
// whether it ends in a newline (whole: the file's last line, with none, may
// still be being written), and returns how far the file's whole lines run
// (just past its last newline; 0 for none).
func eachLineBackAt(path string, each func(line []byte, whole bool) bool) (wholeEnd int64) {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0
	}
	off := fi.Size()
	var rest []byte // the part of a line read so far, its start not yet
	step := int64(64 << 10)
	found := false // the file's last newline
	for off > 0 {
		n := min(step, off)
		off -= n
		buf := make([]byte, n, n+int64(len(rest)))
		if _, err := f.ReadAt(buf, off); err != nil {
			return wholeEnd
		}
		rest = append(buf, rest...)
		for {
			i := bytes.LastIndexByte(rest, '\n')
			if i < 0 {
				break
			}
			line := rest[i+1:]
			whole := found
			if !found {
				found, wholeEnd = true, off+int64(i)+1
			}
			rest = rest[:i]
			if len(bytes.TrimSpace(line)) > 0 && !each(line, whole) {
				return wholeEnd
			}
		}
		if len(rest) > jsonlLineMax {
			return wholeEnd
		}
		// A line longer than a step: read the next as long, so a long one
		// takes few reads.
		step = max(step, int64(len(rest)))
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		each(rest, found)
	}
	return wholeEnd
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
