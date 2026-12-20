// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func init() {
	convStores["codex"] = codexStore
	convSaid["codex"] = codexConvSaid
	liveConvs["codex"] = func(p liveProc) (string, time.Time) { return convByPrompts(codexStore(p.cwd, p.since()), p.sent) }
}

// codexConfigDir is where Codex CLI keeps its files: CODEX_HOME when set
// (here, or in the person's login shell), else ~/.codex.
func codexConfigDir() string { return dirEnv("CODEX_HOME", ".codex") }

// codexStore is Codex's conversations in folder cwd written to at or after
// since, read from the store its own `codex resume` reads:
// <home>/sessions/YYYY/MM/DD/rollout-<time>-<id>.jsonl, a session_meta line
// first (its id, cwd and start), then the conversation, the person's
// messages among it (response_item, role user). Only those are read; other
// lines, and fields this does not know, are passed over. A helper agent's
// rollout (its source not a plain word such as "cli") is no one's
// conversation here. Codex runs one server for every codex terminal on a
// computer, and nothing it keeps says which terminal is in which
// conversation: the lines sent in each (convByPrompts) do.
func codexStore(cwd string, since time.Time) []storedConv {
	home := codexConfigDir()
	if home == "" || cwd == "" {
		return nil
	}
	var out []storedConv
	// Only the days the rollouts written since may be filed under (local
	// and UTC dates, either side).
	seen := map[string]bool{}
	for d := since.Add(-24 * time.Hour); !d.After(time.Now().Add(24 * time.Hour)); d = d.Add(12 * time.Hour) {
		for _, day := range []time.Time{d.Local(), d.UTC()} {
			dir := filepath.Join(home, "sessions", day.Format("2006"), day.Format("01"), day.Format("02"))
			if seen[dir] {
				continue
			}
			seen[dir] = true
			paths, _ := filepath.Glob(filepath.Join(dir, "rollout-*.jsonl"))
			for _, p := range paths {
				if fi, err := os.Stat(p); err != nil || fi.ModTime().Before(since) {
					continue
				}
				if c, ok := codexRollout(p); ok && samePath(c.Cwd, cwd) {
					out = append(out, c)
				}
			}
		}
	}
	return out
}

// codexConvSaid is convSaid for Codex: rollout <id> is filed under the day it
// started, its name ending in its id, so it is found by that alone.
func codexConvSaid(cwd, conv string) (said, there bool) {
	home := codexConfigDir()
	if home == "" || !liveConvRe.MatchString(conv) {
		return false, false
	}
	paths, _ := filepath.Glob(filepath.Join(home, "sessions", "*", "*", "*", "rollout-*-"+conv+".jsonl"))
	for _, p := range paths {
		if c, ok := codexRollout(p); ok && c.ID == conv && samePath(c.Cwd, cwd) {
			return len(c.Said) > 0, true
		}
	}
	return false, false
}

// codexRollout reads one rollout: its conversation, if it is a person's.
func codexRollout(path string) (storedConv, bool) {
	f, err := os.Open(path)
	if err != nil {
		return storedConv{}, false
	}
	defer f.Close()
	var c storedConv
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	first := true
	for sc.Scan() {
		var line struct {
			Timestamp time.Time       `json:"timestamp"`
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil {
			continue
		}
		if first {
			first = false
			var meta struct {
				ID        string          `json:"id"`
				Cwd       string          `json:"cwd"`
				Timestamp time.Time       `json:"timestamp"`
				Source    json.RawMessage `json:"source"`
			}
			var source string
			if line.Type != "session_meta" || json.Unmarshal(line.Payload, &meta) != nil || !liveConvRe.MatchString(meta.ID) ||
				len(meta.Source) > 0 && json.Unmarshal(meta.Source, &source) != nil {
				return storedConv{}, false // not a rollout, or a helper agent's
			}
			c.ID, c.Cwd, c.Start = meta.ID, meta.Cwd, meta.Timestamp
			continue
		}
		if line.Type != "response_item" {
			continue
		}
		var msg struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(line.Payload, &msg) != nil || msg.Type != "message" || msg.Role != "user" {
			continue
		}
		var text []string
		for _, part := range msg.Content {
			text = append(text, part.Text)
		}
		c.Said = append(c.Said, storedSaid{At: line.Timestamp, Text: strings.Join(text, "\n")})
	}
	return c, c.ID != ""
}

// samePath: a and b name the same folder (a link such as /tmp on macOS is
// followed when either exists).
func samePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}
