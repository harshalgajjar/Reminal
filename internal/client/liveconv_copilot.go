// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func init() {
	convStores["copilot"] = copilotStore
	convSaid["copilot"] = copilotConvSaid
	liveConvs["copilot"] = func(p liveProc) (string, time.Time) {
		return convByPrompts(copilotStore(p.cwd, p.since()), p.sent)
	}
}

// copilotConfigDir is where Copilot CLI keeps its files, as it decides:
// COPILOT_HOME when set (here, or in the person's login shell), else
// ~/.copilot.
func copilotConfigDir() string { return dirEnv("COPILOT_HOME", ".copilot") }

// copilotStore is Copilot CLI's sessions in folder cwd written to at or
// after since, read from the store its own `copilot --resume` reads:
// <home>/session-state/<session id>/, workspace.yaml naming its folder and
// events.jsonl its events, one per line ({type, data, timestamp}, as the
// CLI's published session-events schema has them): session.start (its
// id, start and folder), and user.message (data.content, the person's
// message as shown). A helper agent's message (agentId set), other events,
// and fields this does not know are passed over. Nothing Copilot keeps says
// which terminal is in which session: the lines sent in each
// (convByPrompts) do.
func copilotStore(cwd string, since time.Time) []storedConv {
	home := copilotConfigDir()
	if home == "" || cwd == "" {
		return nil
	}
	dir := filepath.Join(home, "session-state")
	entries, _ := os.ReadDir(dir)
	var out []storedConv
	for _, e := range entries {
		id := e.Name()
		if !e.IsDir() || !liveConvRe.MatchString(id) {
			continue
		}
		events := filepath.Join(dir, id, "events.jsonl")
		if fi, err := os.Stat(events); err != nil || fi.ModTime().Before(since) {
			continue
		}
		c := copilotEvents(events)
		c.ID = id
		if folder := copilotSessionCwd(filepath.Join(dir, id)); folder != "" {
			c.Cwd = folder // where it is now, if it moved since it started
		}
		if samePath(c.Cwd, cwd) {
			out = append(out, c)
		}
	}
	return out
}

// copilotConvSaid is convSaid for Copilot CLI: session <id> is its own folder,
// session-state/<id>, so it is found by that alone.
func copilotConvSaid(cwd, conv string) (said, there bool) {
	home := copilotConfigDir()
	if home == "" || cwd == "" || !liveConvRe.MatchString(conv) {
		return false, false
	}
	dir := filepath.Join(home, "session-state", conv)
	events := filepath.Join(dir, "events.jsonl")
	if _, err := os.Stat(events); err != nil {
		return false, false
	}
	c := copilotEvents(events)
	if folder := copilotSessionCwd(dir); folder != "" {
		c.Cwd = folder
	}
	if !samePath(c.Cwd, cwd) {
		return false, false
	}
	return len(c.Said) > 0, true
}

// copilotEvents reads one session's events: its folder and start, and what
// the person said in it.
func copilotEvents(path string) storedConv {
	var c storedConv
	f, err := os.Open(path)
	if err != nil {
		return c
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		b := sc.Bytes()
		// Only these two kinds are read; the rest is not parsed at all.
		start := bytes.Contains(b, []byte(`"session.start"`))
		if !start && !bytes.Contains(b, []byte(`"user.message"`)) {
			continue
		}
		var ev struct {
			Type      string    `json:"type"`
			AgentID   string    `json:"agentId"`
			Timestamp time.Time `json:"timestamp"`
			Data      struct {
				Content   string    `json:"content"`
				StartTime time.Time `json:"startTime"`
				Context   struct {
					Cwd string `json:"cwd"`
				} `json:"context"`
			} `json:"data"`
		}
		if json.Unmarshal(b, &ev) != nil {
			continue
		}
		switch {
		case ev.Type == "session.start" && c.Start.IsZero():
			c.Start, c.Cwd = ev.Data.StartTime, ev.Data.Context.Cwd
		case ev.Type == "user.message" && ev.AgentID == "" && ev.Data.Content != "":
			c.Said = append(c.Said, storedSaid{At: ev.Timestamp, Text: ev.Data.Content})
		}
	}
	return c
}

// copilotSessionCwd is the folder workspace.yaml in dir says ("" if none).
func copilotSessionCwd(dir string) string {
	f, err := os.Open(filepath.Join(dir, "workspace.yaml"))
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for i := 0; i < 64 && sc.Scan(); i++ {
		if v, ok := strings.CutPrefix(sc.Text(), "cwd:"); ok {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}
