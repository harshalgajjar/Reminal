// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func init() {
	convStores["pi"] = piStore
	convSaid["pi"] = piConvSaid
	liveConvs["pi"] = func(p liveProc) (string, time.Time) {
		if len(p.sent) == 0 {
			return "", time.Time{} // nothing sent: no line to find it by
		}
		return convByPrompts(piStore(p.cwd, p.since()), p.sent)
	}
}

// piSessionDirName is the folder pi keeps folder cwd's sessions in
// (getDefaultSessionDirPath): cwd with its first "/" or "\" dropped and
// every "/" "\" ":" made "-", between "--" and "--". Two folders may share
// one (/w/proj and /w-proj).
func piSessionDirName(cwd string) string {
	cwd = strings.TrimPrefix(strings.TrimPrefix(cwd, "/"), `\`)
	return "--" + strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(cwd) + "--"
}

// piStore is pi's sessions in folder cwd written to at or after since, read
// from the store its own resume reads (pi 1.10, SessionManager):
// <PI_CODING_AGENT_DIR, else ~/.pi/agent>/sessions/<folder name>/
// <time>_<id>.jsonl, an entry per line. The first is the header
// {"type":"session","id","timestamp","cwd"}; the person's words are
// "message" entries whose message has role "user" and text (or parts with
// text), each with its time. Only those are read: answers, tools' results,
// extensions' entries, and fields and entries this does not know, are
// passed over. Folders share a folder name, so a session is cwd's only when
// its header's cwd is cwd exactly.
func piStore(cwd string, since time.Time) []storedConv {
	root := piAgentDir()
	if root == "" || cwd == "" {
		return nil
	}
	forms := folderForms(cwd)
	var out []storedConv
	seen := map[string]bool{}
	for _, form := range forms {
		paths, _ := filepath.Glob(filepath.Join(root, "sessions", piSessionDirName(form), "*.jsonl"))
		for _, p := range paths {
			if seen[p] {
				continue
			}
			seen[p] = true
			fi, err := os.Stat(p)
			if err != nil || !fi.Mode().IsRegular() || fi.ModTime().Before(since) {
				continue
			}
			id, start, dir, ok := piHead(p)
			if !ok || !slices.Contains(forms, dir) {
				continue
			}
			out = append(out, storedConv{ID: id, Cwd: cwd, Start: start, Said: jsonlSaidSince(p, since, piRecord)})
		}
	}
	return out
}

// piConvSaid is convSaid for pi: session <id> is <time>_<id>.jsonl in its
// folder's sessions folder, so it is found by that alone.
func piConvSaid(cwd, conv string) (said, there bool) {
	root := piAgentDir()
	if root == "" || cwd == "" || !liveConvRe.MatchString(conv) {
		return false, false
	}
	forms := folderForms(cwd)
	for _, form := range forms {
		paths, _ := filepath.Glob(filepath.Join(root, "sessions", piSessionDirName(form), "*_"+conv+".jsonl"))
		for _, p := range paths {
			if id, _, dir, ok := piHead(p); ok && id == conv && slices.Contains(forms, dir) {
				return jsonlFirstSaid(p, piRecord)
			}
		}
	}
	return false, false
}

// piHead reads the header of pi session file path: its id, when it started,
// and its folder.
func piHead(path string) (id string, start time.Time, cwd string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", start, "", false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var h struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		Timestamp string `json:"timestamp"`
		Cwd       string `json:"cwd"`
	}
	if !sc.Scan() || json.Unmarshal(sc.Bytes(), &h) != nil || h.Type != "session" || !liveConvRe.MatchString(h.ID) || h.Cwd == "" {
		return "", start, "", false
	}
	start, _ = time.Parse(time.RFC3339Nano, h.Timestamp)
	return h.ID, start, h.Cwd, true
}

// piRecord reads one entry of a pi session: the person's words are a
// "message" entry whose message has role "user". Its time is the entry's,
// else the message's (milliseconds).
func piRecord(line []byte) (time.Time, string, bool) {
	var r struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Message   struct {
			Role      string          `json:"role"`
			Content   json.RawMessage `json:"content"`
			Timestamp int64           `json:"timestamp"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &r) != nil {
		return time.Time{}, "", false
	}
	at, err := time.Parse(time.RFC3339Nano, r.Timestamp)
	if err != nil && r.Message.Timestamp > 0 {
		at = time.UnixMilli(r.Message.Timestamp)
	}
	if r.Type != "message" || r.Message.Role != "user" {
		return at, "", false
	}
	text, ok := textParts(r.Message.Content)
	return at, text, ok
}
