// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"
)

// OpenCode, and Kilo Code CLI (its fork, with the same commands), keep their
// conversations in one database for every folder, which this build cannot
// read. Each prints them through its own documented commands instead:
// `<agent> session list --format json` lists the sessions, each with its id,
// its folder ("directory") and when it was last written to ("updated", in
// milliseconds), and `<agent> export <id>` prints one as JSON: its "info"
// (id, directory, time.created) and its "messages", each an "info" (role,
// time.created) and its "parts". The person's words are a user message's
// "text" parts, less those the agent added itself ("synthetic" or
// "ignored"). Only those fields are read, tolerantly. A session is made on
// its first message, so one never sent anything has none, and needs none.
func init() {
	for _, agent := range []string{"opencode", "kilo"} {
		convStores[agent] = opencodeStore(agent)
		liveConvs[agent] = opencodeLive(agent)
	}
}

// askEvery is how often the commands are run for one session at most.
const askEvery = time.Minute

// askedNow is the clock that spaces them (a test's own).
var askedNow = time.Now

// asked is what was last found for each running agent (by agent and pid):
// the newest line sent then, the conversation it found and when it ran.
// exported is each session last exported, by agent and id, with when it
// was last written to then: unchanged, it is not exported again.
var (
	askedMu  sync.Mutex
	asked    = map[askedKey]askedConv{}
	exported = map[askedKey]exportedConv{}
)

type askedKey struct {
	agent string
	id    string // a pid's, or a session's
}

type askedConv struct {
	line typedLine
	conv string
	at   time.Time
	ran  time.Time
}

type exportedConv struct {
	updated int64
	conv    storedConv
}

// forgetAsked forgets everything asked (a test's start).
func forgetAsked() {
	askedMu.Lock()
	defer askedMu.Unlock()
	clear(asked)
	clear(exported)
}

// opencodeLive is agent's reader: its sessions holding the lines sent here
// (convByPrompts). Its commands are run only when a line was sent since
// what was last found, and at most once a minute for one process: the
// newest line sent having its conversation, nothing runs.
func opencodeLive(agent string) func(p liveProc) (string, time.Time) {
	store := opencodeStore(agent)
	return func(p liveProc) (string, time.Time) {
		var newest typedLine
		for j := len(p.sent) - 1; j >= 0; j-- {
			if !p.sent[j].cmd {
				newest = p.sent[j]
				break
			}
		}
		if newest.at.IsZero() {
			return "", time.Time{} // nothing sent: no line to find it by
		}
		key := askedKey{agent, itoa(p.pid)}
		now := askedNow()
		askedMu.Lock()
		last, seen := asked[key]
		askedMu.Unlock()
		if seen && (last.line == newest && last.conv != "" || now.Sub(last.ran) < askEvery) {
			return last.conv, last.at
		}
		conv, at := convByPrompts(store(p.cwd, p.since()), p.sent)
		askedMu.Lock()
		asked[key] = askedConv{line: newest, conv: conv, at: at, ran: now}
		for k, a := range asked {
			if now.Sub(a.ran) > time.Hour {
				delete(asked, k)
			}
		}
		askedMu.Unlock()
		return conv, at
	}
}

// opencodeStore is agent's sessions in folder cwd written to at or after
// since, through its own commands, run in cwd.
func opencodeStore(agent string) func(cwd string, since time.Time) []storedConv {
	return func(cwd string, since time.Time) []storedConv {
		if cwd == "" {
			return nil
		}
		out, err := agentAsk(agent, cwd, "session", "list", "--format", "json")
		if err != nil {
			return nil
		}
		var list []struct {
			ID        string `json:"id"`
			Directory string `json:"directory"`
			Updated   int64  `json:"updated"`
		}
		if json.Unmarshal(fromJSON(out, '['), &list) != nil {
			return nil
		}
		forms := folderForms(cwd)
		var convs []storedConv
		for _, s := range list {
			if !slices.Contains(forms, s.Directory) || time.UnixMilli(s.Updated).Before(since) || !liveConvRe.MatchString(s.ID) {
				continue
			}
			key := askedKey{agent, s.ID}
			askedMu.Lock()
			e, ok := exported[key]
			askedMu.Unlock()
			if !ok || e.updated != s.Updated {
				c, ok := opencodeExportSession(agent, cwd, s.ID)
				if !ok {
					continue
				}
				e = exportedConv{updated: s.Updated, conv: c}
				askedMu.Lock()
				exported[key] = e
				askedMu.Unlock()
			}
			convs = append(convs, e.conv)
		}
		return convs
	}
}

// opencodeExportSession is session id as `<agent> export <id>` prints it: its
// folder, start, and the person's words with their times.
func opencodeExportSession(agent, cwd, id string) (storedConv, bool) {
	out, err := agentAsk(agent, cwd, "export", id)
	if err != nil {
		return storedConv{}, false
	}
	var x struct {
		Info struct {
			ID        string `json:"id"`
			Directory string `json:"directory"`
			Time      struct {
				Created int64 `json:"created"`
			} `json:"time"`
		} `json:"info"`
		Messages []struct {
			Info struct {
				Role string `json:"role"`
				Time struct {
					Created int64 `json:"created"`
				} `json:"time"`
			} `json:"info"`
			Parts []struct {
				Type      string  `json:"type"`
				Text      *string `json:"text"`
				Synthetic bool    `json:"synthetic"`
				Ignored   bool    `json:"ignored"`
			} `json:"parts"`
		} `json:"messages"`
	}
	if json.Unmarshal(fromJSON(out, '{'), &x) != nil || x.Info.ID != id {
		return storedConv{}, false
	}
	c := storedConv{ID: id, Cwd: x.Info.Directory, Start: time.UnixMilli(x.Info.Time.Created)}
	for _, m := range x.Messages {
		if m.Info.Role != "user" {
			continue
		}
		var text []string
		for _, p := range m.Parts {
			if p.Type == "text" && p.Text != nil && !p.Synthetic && !p.Ignored {
				text = append(text, *p.Text)
			}
		}
		if len(text) > 0 {
			c.Said = append(c.Said, storedSaid{At: time.UnixMilli(m.Info.Time.Created), Text: strings.Join(text, "\n")})
		}
	}
	return c, true
}

// fromJSON is out from its first open (a '[' or '{'): what a command prints
// before its JSON (a banner, a notice) is passed over.
func fromJSON(out []byte, open byte) []byte {
	if i := bytes.IndexByte(out, open); i >= 0 {
		return out[i:]
	}
	return out
}
