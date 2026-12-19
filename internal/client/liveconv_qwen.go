// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func init() {
	convStores["qwen"] = qwenStore
	convSaid["qwen"] = func(cwd, conv string) (said, there bool) { return jsonlSaid(qwenDirs(cwd), conv, qwenRecord) }
	liveConvs["qwen"] = func(p liveProc) (string, time.Time) {
		if len(p.sent) == 0 {
			return "", time.Time{} // nothing sent: no line to find it by
		}
		return convByPrompts(qwenStore(p.cwd, p.since()), p.sent)
	}
}

// qwenDir is where Qwen Code keeps its conversations (its Storage's runtime
// folder): QWEN_RUNTIME_DIR when set, else QWEN_HOME, else ~/.qwen.
func qwenDir() string {
	if dir := strings.TrimSpace(agentEnv("QWEN_RUNTIME_DIR")); dir != "" {
		return dir
	}
	return dirEnv("QWEN_HOME", ".qwen")
}

// qwenProjectKey is the name of the folder Qwen Code keeps folder cwd's
// conversations in, under <its folder>/projects (sanitizeCwd: on Windows,
// lower-cased first).
func qwenProjectKey(cwd string) string {
	if runtime.GOOS == "windows" {
		cwd = strings.ToLower(cwd)
	}
	return jsKey(cwd)
}

// qwenStore is Qwen Code's conversations in folder cwd written to at or
// after since, read from the store its own `qwen --resume` reads (0.30,
// ChatRecordingService): <its folder>/projects/<folder key>/chats/<id>.jsonl,
// a record per line, each with its time; the person's words are "user"
// records (provenance real_user) whose message has text parts. Only those
// are read; a tool's result (a record of its own), a prompt a mod sent, and
// fields and records this does not know, are passed over. Several sessions
// in one folder share it, and nothing it keeps says which terminal is in
// which conversation: the lines sent in each (convByPrompts) do.
func qwenStore(cwd string, since time.Time) []storedConv {
	return jsonlStore(qwenDirs(cwd), cwd, since, qwenRecord)
}

// qwenDirs is the folders Qwen Code keeps folder cwd's conversations in.
func qwenDirs(cwd string) []string {
	base := qwenDir()
	if base == "" || cwd == "" {
		return nil
	}
	var dirs []string
	for _, f := range folderForms(cwd) {
		dirs = append(dirs, filepath.Join(base, "projects", qwenProjectKey(f), "chats"))
	}
	return dirs
}

// qwenRecord reads one record of a Qwen Code conversation.
func qwenRecord(line []byte) (time.Time, string, bool) {
	var r struct {
		Type       string    `json:"type"`
		Timestamp  time.Time `json:"timestamp"`
		Provenance string    `json:"provenance"`
		Message    struct {
			Parts []struct {
				Text *string `json:"text"`
			} `json:"parts"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &r) != nil {
		return time.Time{}, "", false
	}
	if r.Type != "user" || r.Provenance != "" && r.Provenance != "real_user" {
		return r.Timestamp, "", false
	}
	var text []string
	for _, p := range r.Message.Parts {
		if p.Text != nil {
			text = append(text, *p.Text)
		}
	}
	return r.Timestamp, strings.Join(text, "\n"), len(text) > 0
}
