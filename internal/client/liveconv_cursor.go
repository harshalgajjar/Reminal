// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The Cursor CLI (cursor-agent; its Grok Build runs as grok or agent-host)
// keeps each chat in <config>/chats/<md5 of the folder>/<chat id>/: a SQLite
// store (store.db) and meta.json (createdAtMs, cwd). The person's words are
// in store.db only as its binary records, but the CLI also writes each
// chat's transcript as it goes, for its own agents to read back:
// <data>/projects/<folder>/agent-transcripts/<chat id>/<chat id>.jsonl, one
// message a line. That and meta.json are what is read here, tolerantly; the
// transcript keeps no times, so its lines are matched on their words
// alone (convByPrompts).
func init() {
	for _, prog := range []string{"cursor-agent", "grok", "agent-host"} {
		convStores[prog] = cursorStore
		convSaid[prog] = cursorConvSaid
		liveConvs[prog] = func(p liveProc) (string, time.Time) {
			return convByPrompts(cursorStore(p.cwd, p.since()), p.sent)
		}
	}
}

// cursorConfigDir is where the Cursor CLI keeps its chats, as it decides:
// CURSOR_CONFIG_DIR, else $XDG_CONFIG_HOME/cursor, else ~/.cursor.
func cursorConfigDir() string {
	if d := strings.TrimSpace(agentEnv("CURSOR_CONFIG_DIR")); d != "" {
		return d
	}
	if x := strings.TrimSpace(agentEnv("XDG_CONFIG_HOME")); x != "" {
		return filepath.Join(x, "cursor")
	}
	return homeUnder(".cursor")
}

// cursorDataDir is where it keeps its projects' files (transcripts among
// them): CURSOR_DATA_DIR, else ~/.cursor.
func cursorDataDir() string { return dirEnv("CURSOR_DATA_DIR", ".cursor") }

var cursorSlugRe = regexp.MustCompile(`[^a-zA-Z0-9]+`)

// cursorProjectSlug is the name the Cursor CLI gives folder cwd's project:
// every run of other than letters and digits one "-", none at either end.
func cursorProjectSlug(cwd string) string {
	return strings.Trim(cursorSlugRe.ReplaceAllString(cwd, "-"), "-")
}

// cursorStore is the Cursor CLI's chats in folder cwd written to at or
// after since: each one's transcript (only its own, not a helper agent's
// under subagents/), with its start and folder from its meta.json. Two
// folders can share a project name; a chat whose meta.json names another
// folder is not this one's.
func cursorStore(cwd string, since time.Time) []storedConv {
	data := cursorDataDir()
	slug := cursorProjectSlug(cwd)
	if data == "" || slug == "" {
		return nil
	}
	dir := filepath.Join(data, "projects", slug, "agent-transcripts")
	entries, _ := os.ReadDir(dir)
	var out []storedConv
	for _, e := range entries {
		id := e.Name()
		if !e.IsDir() || !liveConvRe.MatchString(id) {
			continue
		}
		path := filepath.Join(dir, id, id+".jsonl")
		if fi, err := os.Stat(path); err != nil || fi.ModTime().Before(since) {
			continue
		}
		folder, made := cursorChatMeta(id)
		if folder != "" && !samePath(folder, cwd) {
			continue
		}
		out = append(out, storedConv{ID: id, Cwd: cwd, Start: made, Said: cursorTranscript(path)})
	}
	return out
}

// cursorConvSaid is convSaid for the Cursor CLI: chat <id>'s transcript is in a
// folder of its id, so it is found by that alone.
func cursorConvSaid(cwd, conv string) (said, there bool) {
	data := cursorDataDir()
	slug := cursorProjectSlug(cwd)
	if data == "" || slug == "" || !liveConvRe.MatchString(conv) {
		return false, false
	}
	path := filepath.Join(data, "projects", slug, "agent-transcripts", conv, conv+".jsonl")
	if _, err := os.Stat(path); err != nil {
		return false, false
	}
	if folder, _ := cursorChatMeta(conv); folder != "" && !samePath(folder, cwd) {
		return false, false
	}
	return len(cursorTranscript(path)) > 0, true
}

// cursorChatMeta is the folder and start chat id's meta.json gives, if it
// has one. id is a liveConvRe id, so nothing in it is read as a pattern.
func cursorChatMeta(id string) (string, time.Time) {
	paths, _ := filepath.Glob(filepath.Join(cursorConfigDir(), "chats", "*", id, "meta.json"))
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		var meta struct {
			Cwd         string `json:"cwd"`
			CreatedAtMs int64  `json:"createdAtMs"`
		}
		err = json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&meta)
		f.Close()
		if err != nil {
			continue
		}
		var made time.Time
		if meta.CreatedAtMs > 0 {
			made = time.UnixMilli(meta.CreatedAtMs)
		}
		return meta.Cwd, made
	}
	return "", time.Time{}
}

// cursorTranscript is what the person said in a transcript: its user lines'
// text, out of the <user_query> the CLI wraps the words in (after context it
// adds) when it does. No times: the transcript keeps none.
func cursorTranscript(path string) []storedSaid {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var said []storedSaid
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var line struct {
			Role    string `json:"role"`
			Message struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil || line.Role != "user" {
			continue
		}
		var text []string
		for _, part := range line.Message.Content {
			if part.Type == "text" {
				text = append(text, userQuery(part.Text))
			}
		}
		if len(text) > 0 {
			said = append(said, storedSaid{Text: strings.Join(text, "\n")})
		}
	}
	return said
}

// userQuery is the words inside the last <user_query>...</user_query> in s,
// or s when it has none.
func userQuery(s string) string {
	i := strings.LastIndex(s, "<user_query>")
	if i < 0 {
		return strings.TrimSpace(s)
	}
	rest := s[i+len("<user_query>"):]
	if j := strings.Index(rest, "</user_query>"); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimSpace(rest)
}
