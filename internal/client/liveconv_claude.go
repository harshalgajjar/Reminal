// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
)

func init() {
	convStores["claude"] = claudeStore
	convSaid["claude"] = func(cwd, conv string) (said, there bool) { return jsonlSaid(claudeDirs(cwd), conv, claudeRecord) }
	liveConvs["claude"] = func(p liveProc) (string, time.Time) {
		if len(p.sent) == 0 {
			return "", time.Time{} // nothing sent: no line to find it by
		}
		return convByPrompts(claudeStore(p.cwd, p.since()), p.sent)
	}
}

// claudeKeyMax is the longest folder key Claude Code uses as is; a longer
// one it cuts there and ends with "-" and a hash.
const claudeKeyMax = 200

// claudeStoreKey is the name of the folder Claude Code keeps folder
// cwd's conversations in, under <config>/projects (a long one cut: see
// claudeKeyMax).
func claudeStoreKey(cwd string) string { return jsKey(cwd) }

// claudeStore is Claude Code's conversations in folder cwd written to at or
// after since, read from the store its own `claude --resume` reads:
// <config>/projects/<folder key>/<id>.jsonl, a record per line, each with
// its time; the person's words are "user" records (message.content a
// string, or text parts). Only those are read; a tool's result (a "user"
// record too, of tool_result parts), a record marked meta or a summary, and
// fields and records this does not know, are passed over. A helper agent's
// conversation, in a folder under the project's, is no one's here. Several
// sessions in one folder share the project's folder, and nothing it keeps
// says which terminal is in which conversation: the lines sent in each
// (convByPrompts) do.
func claudeStore(cwd string, since time.Time) []storedConv {
	return jsonlStore(claudeDirs(cwd), cwd, since, claudeRecord)
}

// claudeDirs is the folders Claude Code keeps folder cwd's conversations in.
func claudeDirs(cwd string) []string {
	config := claudeConfigDir()
	if config == "" || cwd == "" {
		return nil
	}
	var dirs []string
	for _, f := range folderForms(cwd) {
		key := claudeStoreKey(f)
		if len(key) > claudeKeyMax {
			matches, _ := filepath.Glob(filepath.Join(config, "projects", key[:claudeKeyMax]+"-*"))
			dirs = append(dirs, matches...)
			continue
		}
		dirs = append(dirs, filepath.Join(config, "projects", key))
	}
	return dirs
}

// claudeRecord reads one record of a Claude Code conversation.
func claudeRecord(line []byte) (time.Time, string, bool) {
	var r struct {
		Type             string    `json:"type"`
		Timestamp        time.Time `json:"timestamp"`
		IsMeta           bool      `json:"isMeta"`
		IsSidechain      bool      `json:"isSidechain"`
		IsCompactSummary bool      `json:"isCompactSummary"`
		Message          struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &r) != nil {
		return time.Time{}, "", false
	}
	if r.Type != "user" || r.IsMeta || r.IsSidechain || r.IsCompactSummary {
		return r.Timestamp, "", false
	}
	var s string
	if json.Unmarshal(r.Message.Content, &s) == nil {
		return r.Timestamp, s, s != ""
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(r.Message.Content, &parts) != nil {
		return r.Timestamp, "", false
	}
	var text []string
	for _, p := range parts {
		switch p.Type {
		case "text":
			text = append(text, p.Text)
		case "tool_result":
			return r.Timestamp, "", false // a tool's result, not the person
		}
	}
	return r.Timestamp, strings.Join(text, "\n"), len(text) > 0
}
