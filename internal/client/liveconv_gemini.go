// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func init() {
	convStores["gemini"] = geminiStore
	convSaid["gemini"] = geminiConvSaid
	liveConvs["gemini"] = func(p liveProc) (string, time.Time) {
		if len(p.sent) == 0 {
			return "", time.Time{} // nothing sent: no line to find it by
		}
		return convByPrompts(geminiStore(p.cwd, p.since()), p.sent)
	}
}

// geminiDir is where Gemini CLI keeps its files: <GEMINI_CLI_HOME, else the
// home folder>/.gemini.
func geminiDir() string {
	if home := strings.TrimSpace(agentEnv("GEMINI_CLI_HOME")); home != "" {
		return filepath.Join(home, ".gemini")
	}
	return homeUnder(".gemini")
}

// geminiHead is what the first line of a Gemini CLI conversation file says
// of it.
type geminiHead struct {
	SessionID   string `json:"sessionId"`
	ProjectHash string `json:"projectHash"`
	StartTime   string `json:"startTime"`
	Kind        string `json:"kind"`
}

// geminiStore is Gemini CLI's conversations in folder cwd written to at or
// after since, read from the store its own `gemini --resume` reads (0.74.1,
// ChatRecordingService): <its folder>/tmp/<project>/chats/
// session-<time>-<id8>.jsonl, a record per line. The first is the header:
// the conversation's id (sessionId), its folder's sha256 (projectHash), its
// start and its kind; the person's words are "user" records with text parts,
// each with its time. Only those are read: the model's answers, a tool's
// result (a "user" record with no text), "$set" records, and fields and
// records this does not know, are passed over. The <project> folder's name
// is Gemini CLI's own choice (projects.json; older versions the hash), so
// the folder is known by projectHash, not by that name. A subagent's
// conversation (another kind, kept in a folder of its own) is not one a
// session is in.
//
// When several start in one folder within seconds, one may delete another's
// file before anything was said in it, and that one's later records land in
// a file with no header. Nothing in it says its id (its name has only the
// first 8 characters, and Gemini CLI's own resume cannot find it by id
// either), so it is read as a conversation with no id, in the folder of the
// other conversations kept beside it: the session whose words are there is
// in no conversation known (convByPrompts gives ""), rather than in a
// sibling's that holds some of the same words.
func geminiStore(cwd string, since time.Time) []storedConv {
	base := geminiDir()
	if base == "" || cwd == "" {
		return nil
	}
	ours := map[string]bool{}
	for _, f := range folderForms(cwd) {
		sum := sha256.Sum256([]byte(f))
		ours[hex.EncodeToString(sum[:])] = true
	}
	dirOurs := map[string]bool{} // a chats folder: whether it is cwd's
	isOurs := func(dir string) bool {
		if v, ok := dirOurs[dir]; ok {
			return v
		}
		v := false
		paths, _ := filepath.Glob(filepath.Join(dir, "session-*.jsonl"))
		for _, p := range paths {
			if h, ok := geminiChatHead(p); ok {
				v = ours[h.ProjectHash]
				break
			}
		}
		dirOurs[dir] = v
		return v
	}
	paths, _ := filepath.Glob(filepath.Join(base, "tmp", "*", "chats", "session-*.jsonl"))
	var out []storedConv
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.ModTime().Before(since) {
			continue
		}
		c := storedConv{Cwd: cwd}
		if h, ok := geminiChatHead(p); ok {
			if !ours[h.ProjectHash] || h.Kind != "" && h.Kind != "main" || !liveConvRe.MatchString(h.SessionID) {
				continue
			}
			c.ID = h.SessionID
			c.Start, _ = time.Parse(time.RFC3339Nano, h.StartTime)
		} else {
			if !isOurs(filepath.Dir(p)) {
				continue
			}
			c.Start = jsonlStart(p, geminiRecord)
		}
		c.Said = jsonlSaidSince(p, since, geminiRecord)
		out = append(out, c)
	}
	return out
}

// geminiConvSaid is convSaid for Gemini CLI: conversation <id>'s file name ends
// in its id's first 8 characters, and its header names it and its folder.
func geminiConvSaid(cwd, conv string) (said, there bool) {
	base := geminiDir()
	if base == "" || cwd == "" || !liveConvRe.MatchString(conv) || len(conv) < 8 {
		return false, false
	}
	ours := map[string]bool{}
	for _, f := range folderForms(cwd) {
		sum := sha256.Sum256([]byte(f))
		ours[hex.EncodeToString(sum[:])] = true
	}
	paths, _ := filepath.Glob(filepath.Join(base, "tmp", "*", "chats", "session-*-"+conv[:8]+".jsonl"))
	for _, p := range paths {
		if h, ok := geminiChatHead(p); ok && h.SessionID == conv && ours[h.ProjectHash] && (h.Kind == "" || h.Kind == "main") {
			return jsonlFirstSaid(p, geminiRecord)
		}
	}
	return false, false
}

// geminiChatHead is the header of the Gemini CLI conversation file path:
// its first line, when that names a conversation and its folder.
func geminiChatHead(path string) (geminiHead, bool) {
	var h geminiHead
	f, err := os.Open(path)
	if err != nil {
		return h, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	if !sc.Scan() || json.Unmarshal(sc.Bytes(), &h) != nil {
		return h, false
	}
	return h, h.SessionID != "" && h.ProjectHash != ""
}

// geminiRecord reads one record of a Gemini CLI conversation: the person's
// words are a "user" record whose content is text, or parts with text.
func geminiRecord(line []byte) (time.Time, string, bool) {
	var r struct {
		Type      string          `json:"type"`
		Timestamp string          `json:"timestamp"`
		Content   json.RawMessage `json:"content"`
	}
	if json.Unmarshal(line, &r) != nil {
		return time.Time{}, "", false
	}
	at, _ := time.Parse(time.RFC3339Nano, r.Timestamp)
	if r.Type != "user" {
		return at, "", false
	}
	text, ok := textParts(r.Content)
	return at, text, ok
}

// textParts is the text of a message's content as these agents keep it:
// a string, or a list of parts of which those with text are read.
func textParts(content json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s, s != ""
	}
	var parts []struct {
		Text *string `json:"text"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return "", false
	}
	var text []string
	for _, p := range parts {
		if p.Text != nil {
			text = append(text, *p.Text)
		}
	}
	return strings.Join(text, "\n"), len(text) > 0
}
