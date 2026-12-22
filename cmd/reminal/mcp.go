// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

// `reminal mcp` — an MCP (Model Context Protocol) stdio server exposing the
// window-comment overlay as agent tools, so any MCP-capable agent can leave a
// note ON the window the note is about and learn when the user hands it back.
//
// Why it lives in the reminal binary rather than as a script: an MCP server is
// only useful if it is trivially registerable, and "point your agent at this
// python file in a repo" is not that. `reminal integrate` registers
// `<reminal> mcp`, which means one binary, no interpreter, and a path that
// survives upgrades.
//
// Transport is MCP stdio: newline-delimited JSON-RPC 2.0. stdout therefore
// carries protocol traffic ONLY — anything else corrupts the stream, so all
// diagnostics go to stderr.
//
// This process holds NO state of its own when the daemon is reachable, which is
// the normal case (install.sh starts the daemon regardless of ownership). A
// machine runs one `reminal mcp` per registered coding agent — four of them is
// ordinary — and when each kept its own copy of the notes they overwrote one
// another: a note dismissed on a phone came back from whichever publisher had
// not heard, and one publisher's update erased another's windows. The daemon is
// the machine's singleton, so it owns the store and the badge and every server
// here is a thin client. The in-process path is kept only as a fallback for a
// machine with no daemon running.
//
// The daemon keeps the notes on disk, so they outlive it; a note lives until
// its window really closes or someone clears it.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"reminal/internal/client"
)

const mcpProtocolFallback = "2024-11-05"

// maxOverlayWindows bounds how many windows can carry badges at once — each is a
// helper process. maxReplyEvents bounds the reply backlog for an agent that
// never calls read_replies.
const (
	maxOverlayWindows = 12
	maxReplyEvents    = 500
)

// mcpInstructions is handed to the client on initialize and is what the model
// actually reads before it has loaded any tool. Keep it an index: what each
// part is for and the few rules that must be known before a tool is picked.
// The detail lives in each tool's description, read when the tool is loaded.
// It must stay within 2048 characters — Claude Code keeps only that much of a
// server's instructions and of each tool description, and everything past it
// never reaches the model (mcpTextBudget, TestMCPTextFitsBudget). Some
// harnesses show less: Qwen only the first ~157 characters of a tool's
// description until the model searches for it, so each description opens
// with what the tool is for; pi and Antigravity do not show the instructions
// at all, so nothing a tool needs to be used safely may live only here.
const mcpInstructions = `reminal is a view of every terminal session ("reminal") this device owns, and notes you can pin onto a window.

Sessions: list_sessions finds the machines and their live sessions (a laptop reports its battery — look before starting long work there). search_sessions finds which session mentioned something. read_transcript reads one; send_keys types into one — then read_transcript to check the text was submitted, not left in the input box. If the user just arrived from another reminal, find and read that transcript before asking them to recap.

Notes: a small badge ON a window, for something about that window — not for conversation. list_windows, then add_note; status attention only when you are blocked on the user. read_replies tells you when they hand it back.

Voice: a message starting with "[voice]" was said out loud to you in reminal: answer it with speak (its description has the rules). "[voice, continues]" means they are still talking and more is coming: do not answer it yet.

Problems with reminal itself — a tool that errors or misleads, keys that did not land, a note that did not show — go to report_issue, not your harness's own feedback tool: that reaches the harness's maker, never the person who can fix reminal.`

// ---------------------------------------------------------------- overlay children

// overlayHelper is the single reminal-overlay process serving every badged
// window. It used to be one process per window at ~26MB each; multiplexing also
// collapses N identical window-list enumerations per tick down to one.
type overlayHelper struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

type mcpServer struct {
	mu       sync.Mutex
	seq      uint64 // disambiguates auto-generated note ids
	helper   *overlayHelper
	attached map[uint32]bool  // windows currently carrying a badge
	events   []map[string]any // replies from the user, oldest first
	pollOnce sync.Once
	// lastActSeq is the highest viewer-action sequence this process has applied.
	lastActSeq uint64
	// daemonOwned is set when the daemon's notes service answered at startup.
	// Then this process keeps NO state: it forwards every tool call and the
	// daemon owns the store and the badge. The in-process path below is only a
	// fallback for a machine with no daemon running.
	daemonOwned bool
	// lastReplySeq is our cursor into the daemon's badge-event log.
	lastReplySeq uint64
	// notes mirrors what each window is showing. Duplicated from the helper
	// because web viewers need the same list and they reach it through the
	// reminal agent, which is a different process tree entirely.
	notes map[uint32][]mcpNote
	// notesMu lets one window-notes tool call run at a time (callTool).
	notesMu sync.Mutex
}

func newMCPServer() *mcpServer {
	return &mcpServer{attached: map[uint32]bool{}, notes: map[uint32][]mcpNote{}}
}

// hasNotes reports whether this process itself is showing any note.
func (s *mcpServer) hasNotes() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ns := range s.notes {
		if len(ns) > 0 {
			return true
		}
	}
	return false
}

// mcpNote mirrors one badge entry. Kept here as well as in the helper because
// web viewers need the same list, and they reach it through the reminal agent,
// not through this process.
type mcpNote struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Title  string `json:"title"`
	Body   string `json:"body,omitempty"`
	Author string `json:"author,omitempty"`
	TS     int64  `json:"ts,omitempty"`
}

// publishNotes hands the whole current picture to every reminal agent running
// as this user, which mirrors it to their viewers.
//
// Broadcast rather than addressed: notes are machine-scoped (a note belongs to a
// window, and the window belongs to the machine), and this process has no idea
// which session — if any — the user happens to be watching. Sessions come and go
// while an agent works, so publishing to all of them is what makes a note show
// up on the phone regardless of which tab is open.
//
// Best-effort throughout: a dead socket from an exited session must never fail
// an MCP tool call. The badge on screen is the source of truth.
func (s *mcpServer) publishNotes() {
	s.mu.Lock()
	payload := map[string]any{"notes": map[string][]mcpNote{}}
	m := payload["notes"].(map[string][]mcpNote)
	for w, list := range s.notes {
		if len(list) > 0 {
			m[strconv.FormatUint(uint64(w), 10)] = list
		}
	}
	s.mu.Unlock()

	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	for _, s := range client.ControlSockets() {
		conn, err := net.DialTimeout("unix", s.Path, 300*time.Millisecond)
		if err != nil {
			continue // session exited; its socket file lingers briefly
		}
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		_, _ = fmt.Fprintf(conn, "notes %s\n", body)
		_ = conn.Close()
	}
}

// drainViewerActs collects what viewers did — dismiss / handback — from every
// local agent and applies it to our mirror.
//
// The viewer talks to an agent, not to this process, so without collecting them
// a dismissal made on the web is undone the moment we publish again. Polled
// rather than pushed because nothing can call into an MCP server: it is a stdio
// child of somebody else's client, with no address of its own.
func (s *mcpServer) drainViewerActs() {
	if s.daemonOwned {
		return // the daemon owns the store and applies viewer actions itself
	}
	var acts []struct {
		Window string `json:"window"`
		ID     string `json:"id"`
		Action string `json:"action"`
		Seq    uint64 `json:"seq"`
	}
	for _, sk := range client.ControlSockets() {
		conn, err := net.DialTimeout("unix", sk.Path, 300*time.Millisecond)
		if err != nil {
			continue
		}
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		_, _ = fmt.Fprintln(conn, "note-acts")
		line, err := bufio.NewReader(conn).ReadString('\n')
		_ = conn.Close()
		if err != nil {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "ok"))
		if payload == "" || payload == "[]" {
			continue
		}
		var batch []struct {
			Window string `json:"window"`
			ID     string `json:"id"`
			Action string `json:"action"`
			Seq    uint64 `json:"seq"`
		}
		if json.Unmarshal([]byte(payload), &batch) == nil {
			acts = append(acts, batch...)
		}
	}
	if len(acts) == 0 {
		return
	}

	// The agent serves a time-windowed log, not a drain-once queue, so every
	// publisher sees every action — including the ones this process already
	// applied. Skip those, or a single dismissal would re-fire on each 2s poll
	// for as long as it stays in the window.
	fresh, highest := acts[:0], s.lastActSeq
	for _, a := range acts {
		if a.Seq > s.lastActSeq {
			fresh = append(fresh, a)
			if a.Seq > highest {
				highest = a.Seq
			}
		}
	}
	acts, s.lastActSeq = fresh, highest
	if len(acts) == 0 {
		return
	}

	changed := false
	s.mu.Lock()
	for _, a := range acts {
		w64, err := strconv.ParseUint(a.Window, 10, 32)
		if err != nil {
			continue
		}
		win := uint32(w64)
		switch a.Action {
		case "dismiss_all":
			if _, ok := s.notes[win]; ok {
				delete(s.notes, win)
				changed = true
			}
		case "dismiss":
			if list, ok := s.notes[win]; ok {
				kept := list[:0]
				for _, n := range list {
					if n.ID != a.ID {
						kept = append(kept, n)
					}
				}
				if len(kept) == 0 {
					delete(s.notes, win)
				} else {
					s.notes[win] = kept
				}
				changed = true
			}
		case "handback":
			for i := range s.notes[win] {
				if s.notes[win][i].ID == a.ID && s.notes[win][i].Status != "handback" {
					s.notes[win][i].Status = "handback"
					changed = true
				}
			}
		}
	}
	s.mu.Unlock()

	// Mirror it onto the badge too, so dismissing on the phone clears the dot
	// on screen — the direction that never worked before.
	for _, a := range acts {
		if w64, err := strconv.ParseUint(a.Window, 10, 32); err == nil {
			switch a.Action {
			case "dismiss":
				_ = s.send(uint32(w64), map[string]any{"cmd": "remove", "id": a.ID})
			case "dismiss_all":
				_ = s.send(uint32(w64), map[string]any{"cmd": "clear"})
			}
		}
	}
	if changed {
		s.publishNotes()
	}
}

func (s *mcpServer) ensureHelper() (*overlayHelper, error) {
	s.mu.Lock()
	if s.helper != nil && s.helper.cmd.ProcessState == nil {
		h := s.helper
		s.mu.Unlock()
		return h, nil
	}
	s.mu.Unlock()

	bin, err := client.OverlayHelperPath()
	if err != nil {
		return nil, err
	}
	// No argv: the helper's default mode is a stdin-driven multiplexer. It shows
	// nothing until a window is attached and a note arrives.
	cmd := client.HelperCommand(bin)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h := &overlayHelper{cmd: cmd, stdin: stdin}
	s.mu.Lock()
	s.helper = h
	s.attached = map[uint32]bool{} // a fresh helper carries no badges
	s.mu.Unlock()
	go s.readReplies(stdout)
	s.pollOnce.Do(func() {
		go func() {
			for range time.Tick(2 * time.Second) {
				s.drainViewerActs()
			}
		}()
	})
	return h, nil
}

// readReplies collects what the user did — handback / dismiss / closed — from
// the one helper, for every window it serves.
func (s *mcpServer) readReplies(r io.ReadCloser) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var ev map[string]any
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			continue
		}
		ev["received_at"] = time.Now().Unix()
		s.mu.Lock()
		s.events = append(s.events, ev)
		if len(s.events) > maxReplyEvents {
			s.events = s.events[len(s.events)-maxReplyEvents:]
		}
		// Apply what the user did to our mirror, not just to the badge. Without
		// this the mirror still holds a note they dismissed on screen, and the
		// next publish re-asserts it — the note reappears in the viewer by
		// itself and cannot be got rid of from either side.
		changed := false
		w, hasWin := ev["window"].(float64)
		id, _ := ev["id"].(string)
		if hasWin {
			win := uint32(w)
			switch ev["event"] {
			case "closed":
				delete(s.attached, win)
				delete(s.notes, win)
				changed = true
			case "dismiss", "evicted":
				if list, ok := s.notes[win]; ok {
					kept := list[:0]
					for _, n := range list {
						if n.ID != id {
							kept = append(kept, n)
						}
					}
					if len(kept) == 0 {
						delete(s.notes, win)
					} else {
						s.notes[win] = kept
					}
					changed = true
				}
			case "handback":
				for i := range s.notes[win] {
					if s.notes[win][i].ID == id {
						s.notes[win][i].Status = "handback"
						s.notes[win][i].TS = time.Now().Unix()
						changed = true
					}
				}
			}
		}
		s.mu.Unlock()
		if changed {
			s.publishNotes()
		}
	}
	s.mu.Lock()
	s.helper = nil
	s.attached = map[uint32]bool{}
	s.mu.Unlock()
}

// send delivers one command for one window, attaching the badge first if needed.
func (s *mcpServer) send(window uint32, payload map[string]any) error {
	h, err := s.ensureHelper()
	if err != nil {
		return err
	}
	s.mu.Lock()
	needAttach := !s.attached[window]
	if needAttach && len(s.attached) >= maxOverlayWindows {
		s.mu.Unlock()
		return fmt.Errorf("already showing notes on %d windows (the limit); "+
			"clear one with clear_notes before annotating another", maxOverlayWindows)
	}
	if needAttach {
		s.attached[window] = true
	}
	s.mu.Unlock()

	write := func(m map[string]any) error {
		b, _ := json.Marshal(m)
		if _, err := h.stdin.Write(append(b, '\n')); err != nil {
			s.mu.Lock()
			s.helper = nil
			s.attached = map[uint32]bool{}
			s.mu.Unlock()
			return errors.New("the overlay helper went away")
		}
		return nil
	}
	if needAttach {
		if err := write(map[string]any{
			"cmd": "attach", "window": window, "corner": "tr", "placement": "float",
		}); err != nil {
			return err
		}
	}
	payload["window"] = window
	return write(payload)
}

// detach drops one window's badge and frees its slot, leaving the rest running.
func (s *mcpServer) detach(window uint32) {
	s.mu.Lock()
	delete(s.attached, window)
	s.mu.Unlock()
}

// shutdown stops every badge. MCP clients restart their servers freely, and an
// orphaned overlay would leave stale badges stuck on windows with nothing able
// to clear them.
func (s *mcpServer) shutdown() {
	s.mu.Lock()
	h := s.helper
	s.helper = nil
	s.attached = map[uint32]bool{}
	s.mu.Unlock()
	s.mu.Lock()
	s.notes = map[uint32][]mcpNote{}
	s.mu.Unlock()
	s.publishNotes()
	if h == nil {
		return
	}
	_, _ = h.stdin.Write([]byte("{\"cmd\":\"quit\"}\n"))
	done := make(chan struct{})
	go func() { _ = h.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		if h.cmd.Process != nil {
			_ = h.cmd.Process.Kill()
		}
	}
}

// ---------------------------------------------------------------- tools

func mcpToolList() []map[string]any {
	obj := func(props map[string]any, required ...string) map[string]any {
		m := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			m["required"] = required
		}
		return m
	}
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	tools := []map[string]any{
		{
			"name": "list_sessions",
			"description": "List every reminal this device owns: this machine and any enrolled box, " +
				"each with live sessions (id, name, path/cwd, title, viewers, idle). " +
				"Does not include PINs. Call this to find which session to search or talk about. " +
				"A laptop also reports `battery`: percent, state (charging/discharging/charged), " +
				"and minutes_to_empty OR minutes_to_full — check which one is present rather than " +
				"assuming, they mean opposite things. Machines with no battery omit the field, so " +
				"its presence means laptop and its absence means desktop or server. " +
				"`battery.stale` with `as_of` means the machine is not answering and this is the " +
				"last reading before it went dark, not its charge now. Worth reading before you " +
				"start long work somewhere: an unplugged box at 8% will not finish it.",
			"inputSchema": obj(map[string]any{}),
		},
		{
			"name": "search_sessions",
			"description": "Regex-search reminal sessions this device owns. Matches name, path, title, " +
				"and id on every machine; also searches live terminal scrollback on this machine " +
				"(and on remotes whose reminal is new enough). Returns snippets, not a full dump.",
			"inputSchema": obj(map[string]any{
				"pattern": str("Go/RE2 regular expression. Use (?i) for case-insensitive."),
			}, "pattern"),
		},
		{
			"name": "read_transcript",
			"description": "Read one reminal session's live terminal as plain text (ANSI stripped). " +
				"Owned sessions: pass session id from list_sessions. Any other reminal: pass session + pin " +
				"(or a join URL) — the read counterpart to send_keys, so with an id and PIN you can both " +
				"read and write a session this device does not own. Returns the newest tail: by default up to 32 KB; " +
				"pass lines for just the last N lines (lines:20 to check a command landed), max_bytes for more. " +
				"\"cut\" says when older output was left out.",
			"inputSchema": obj(map[string]any{
				"session":   str("Session id from list_sessions (a unique session name), or a join URL like https://live.reminal.app/?s=ID#p=PIN."),
				"pin":       str("Session PIN. Needed only for a reminal this device does not own (list_sessions), unless the URL already has #p=."),
				"machine":   str("Optional machine name or id when the session id exists on more than one owned box."),
				"lines":     map[string]any{"type": "integer", "description": "Only the last N lines of the terminal (the newest). Leave out for the newest 32 KB."},
				"max_bytes": map[string]any{"type": "integer", "description": "Most bytes of text to return (default 32768; the session keeps up to 196608)."},
			}, "session"),
		},
		{
			"name": "send_keys",
			"description": "Type keystrokes into a reminal session's live terminal (the PTY). " +
				"Owned sessions: pass session id from list_sessions. Any other reminal: pass session + pin " +
				"(or a join URL). Newlines become Enter. Set enter=true to press Return. " +
				"To stop a running command, key=\"ctrl-c\" (control keys go in key, not keys). " +
				"Does not return command output — follow with read_transcript if you own the session. " +
				"Always confirm with read_transcript that the text was accepted and is not still sitting in " +
				"the input box waiting for a Return — a busy agent or a slow redraw can swallow it; if it is, send " +
				"keys=\"\" with enter=true, and check again. Never report text as sent until you have seen it land. " +
				"To run a command in a session: send_keys, then read_transcript.",
			"inputSchema": obj(map[string]any{
				"session": str("Session id, or a join URL like https://live.reminal.app/?s=ID#p=PIN."),
				"keys":    str("Characters to type, taken literally (\\u0003 types those six characters). Use \\n for Enter."),
				"key":     str("Keys to press by name before keys, e.g. \"ctrl-c\", \"ctrl-d\", \"ctrl-u\", \"esc\", \"tab\", \"shift-tab\", \"up\", \"down\", \"enter\"; several: \"esc esc\". keys may then be empty. key \"enter\" with enter:true presses Return twice."),
				"pin":     str("Session PIN. Required unless this device owns the machine (list_sessions) or the URL already has #p=."),
				"enter": map[string]any{
					"type":        "boolean",
					"default":     false,
					"description": "If true, press Return after keys (run a line).",
				},
				"machine": str("Optional machine name or id when the session id exists on more than one owned box."),
			}, "session"),
		},
		mcpIssueTool(obj, str),
		speakTool(obj, str),
		requestSecretTool(obj, str),
		{
			"name": "list_windows",
			"description": "List the windows open on the user's screen with the window_id the other tools need. " +
				"Call this first — window ids are ephemeral and change when an app restarts.",
			"inputSchema": obj(map[string]any{}),
		},
		{
			"name": "add_note",
			"description": "Attach a note to a window, shown as a small floating badge on that window — for something " +
				"ABOUT that window, not ordinary conversation. Get window_id from list_windows first. " +
				"Status: attention = you are BLOCKED and need the user to act (red, the only one that pulses — it " +
				"interrupts, so use it sparingly, then call read_replies later); working = you are mid-task on it; " +
				"info = worth seeing, no action needed; done = finished, nothing owed. " +
				"Keep the title to a few words — the badge is a glance surface, the body carries detail. Only three " +
				"notes show before the list scrolls, so remove ones you no longer need. Notes live only as long as " +
				"the window; read_replies says 'closed' when it goes. " +
				"Reusing an existing note_id updates that note in place — use that to move a note from " +
				"'working' to 'done' rather than adding a second one. " +
				"When the note refers to something on the screen, be precise about where it is — the page " +
				"or slide number, the tab or file name, the section or heading — so the user can go straight " +
				"to it instead of hunting for what you mean.",
			"inputSchema": obj(map[string]any{
				"window_id": map[string]any{"type": "integer", "description": "From list_windows."},
				"title":     str("Short headline, a few words. Shown in bold."),
				"body":      str("Optional detail, one or two sentences."),
				"status": map[string]any{
					"type": "string", "enum": []string{"attention", "working", "info", "done"},
					"default": "info",
					"description": "attention = you are blocked and need the user (red, pulses, interrupts); " +
						"working = in progress; info = FYI; done = finished.",
				},
				"note_id": str("Stable id for this note; pass it again to update it in place."),
				"author":  str("Who is speaking, e.g. your agent name."),
			}, "window_id", "title"),
		},
		{
			"name":        "remove_note",
			"description": "Remove one note from a window's list.",
			"inputSchema": obj(map[string]any{
				"window_id": map[string]any{"type": "integer"},
				"note_id":   str("Id given to add_note."),
			}, "window_id", "note_id"),
		},
		{
			"name":        "clear_notes",
			"description": "Remove every note from a window and take the badge off it.",
			"inputSchema": obj(map[string]any{
				"window_id": map[string]any{"type": "integer"},
			}, "window_id"),
		},
		{
			"name": "read_replies",
			"description": "Read what the user did with your notes since the last call. 'handback' means they " +
				"pressed Done and it is your turn again — pick the work back up; 'dismiss' means they cleared it; 'closed' means the " +
				"window went away and its list is gone. Replies are returned once, then forgotten.",
			"inputSchema": obj(map[string]any{
				"window_id": map[string]any{"type": "integer", "description": "Optional: only this window's replies."},
			}),
		},
	}
	// The one part of the list that can change while the server runs. A
	// client that already has a list is told when it does (toolsWatch).
	if toolsHere() {
		tools = append(tools, browserTools(obj, str, personBrowserWords)...)
	}
	return tools
}

func argInt(args map[string]any, key string) (uint32, error) {
	switch v := args[key].(type) {
	case float64:
		return uint32(v), nil
	case string:
		n, err := strconv.ParseUint(v, 10, 32)
		return uint32(n), err
	}
	return 0, fmt.Errorf("%s is required", key)
}

func argStr(args map[string]any, key, def string) string {
	if s, ok := args[key].(string); ok && s != "" {
		return s
	}
	return def
}

func argBool(args map[string]any, key string, def bool) bool {
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1" || strings.EqualFold(v, "yes")
	}
	return def
}

// mcpMacOnlyTools are the window-notes tools that need macOS's overlay
// (read_replies reads what came back, and works anywhere).
var mcpMacOnlyTools = map[string]bool{"list_windows": true, "add_note": true, "remove_note": true, "clear_notes": true}

func (s *mcpServer) callTool(name string, args map[string]any) (string, error) {
	switch name {
	case "list_sessions":
		return mcpListSessions()
	case "search_sessions":
		return mcpSearchSessions(argStr(args, "pattern", argStr(args, "regex", "")))
	case "speak":
		return mcpSpeak(argStr(args, "text", ""))
	case "request_secret":
		return mcpRequestSecret(args)
	case "report_issue":
		return mcpReportIssue(argStr(args, "title", ""), argStr(args, "what_happened", argStr(args, "what", "")), argStr(args, "expected", ""))
	case "read_transcript":
		return mcpReadTranscript(
			argStr(args, "session", argStr(args, "id", "")),
			argStr(args, "machine", ""),
			argStr(args, "pin", argStr(args, "PIN", "")),
			transcriptViewArgs(args),
		)
	case "send_keys":
		return mcpSendKeys(
			argStr(args, "session", argStr(args, "id", "")),
			argStr(args, "machine", ""),
			argStr(args, "keys", argStr(args, "text", "")),
			argStr(args, "key", ""),
			argStr(args, "pin", argStr(args, "PIN", "")),
			argBool(args, "enter", false) || argBool(args, "newline", false),
		)
	}
	// Window notes draw over a window, which only macOS does for now: those
	// tools say so elsewhere. Any other name, on every OS, is not a tool.
	if runtime.GOOS != "darwin" && mcpMacOnlyTools[name] {
		return "", errors.New("window notes are macOS-only for now")
	}
	// Tool calls run side by side (serveMCP). The window-notes tools change
	// this process's notes, badge helper and reply cursor in steps that must
	// not interleave with another's, so they take turns; no other tool waits.
	if mcpMacOnlyTools[name] || name == "read_replies" {
		s.notesMu.Lock()
		defer s.notesMu.Unlock()
	}
	switch name {
	case "list_windows":
		bin, err := client.OverlayHelperPath()
		if err != nil {
			return "", err
		}
		out, err := client.HelperCommand(bin, "windows").Output()
		if err != nil {
			return "", fmt.Errorf("listing windows: %w", err)
		}
		if len(strings.TrimSpace(string(out))) == 0 {
			return "No windows found.", nil
		}
		return "window_id\tapp\ttitle\tbounds\n" + strings.TrimRight(string(out), "\n"), nil

	case "add_note":
		wid, err := argInt(args, "window_id")
		if err != nil {
			return "", err
		}
		title := argStr(args, "title", "")
		if title == "" {
			return "", errors.New("title is required")
		}
		// A millisecond stamp alone collides: two add_note calls in the same
		// millisecond produced the same id, and on one window the second would
		// silently overwrite the first instead of adding a note.
		s.mu.Lock()
		s.seq++
		seq := s.seq
		s.mu.Unlock()
		id := argStr(args, "note_id", fmt.Sprintf("n%d-%d", time.Now().UnixMilli(), seq))
		if s.daemonOwned {
			warn, err := client.NotesAdd(wid, client.NoteInput{
				ID: id, Status: argStr(args, "status", "info"), Title: title,
				Body: argStr(args, "body", ""), Author: argStr(args, "author", "agent"),
				TS: time.Now().Unix(),
			})
			if err != nil {
				return "", err
			}
			msg := fmt.Sprintf("Note %s posted to window %d.", id, wid)
			if warn != "" {
				msg += " (" + warn + ")"
			}
			return msg, nil
		}
		err = s.send(wid, map[string]any{
			"cmd": "upsert", "id": id,
			"status": argStr(args, "status", "info"),
			"title":  title, "body": argStr(args, "body", ""),
			"author": argStr(args, "author", "agent"),
		})
		if err != nil {
			return "", err
		}
		s.mu.Lock()
		list := s.notes[wid]
		updated := false
		for i := range list {
			if list[i].ID == id {
				list[i] = mcpNote{ID: id, Status: argStr(args, "status", "info"), Title: title,
					Body: argStr(args, "body", ""), Author: argStr(args, "author", "agent"),
					TS: time.Now().Unix()}
				updated = true
				break
			}
		}
		if !updated {
			list = append(list, mcpNote{ID: id, Status: argStr(args, "status", "info"), Title: title,
				Body: argStr(args, "body", ""), Author: argStr(args, "author", "agent"),
				TS: time.Now().Unix()})
		}
		s.notes[wid] = list
		s.mu.Unlock()
		s.publishNotes()
		return fmt.Sprintf("Note %s posted to window %d.", id, wid), nil

	case "remove_note":
		wid, err := argInt(args, "window_id")
		if err != nil {
			return "", err
		}
		id := argStr(args, "note_id", "")
		if id == "" {
			return "", errors.New("note_id is required")
		}
		if s.daemonOwned {
			if err := client.NotesRemove(wid, id); err != nil {
				return "", err
			}
			return "Removed " + id + ".", nil
		}
		if err := s.send(wid, map[string]any{"cmd": "remove", "id": id}); err != nil {
			return "", err
		}
		s.mu.Lock()
		kept := s.notes[wid][:0]
		for _, n := range s.notes[wid] {
			if n.ID != id {
				kept = append(kept, n)
			}
		}
		s.notes[wid] = kept
		s.mu.Unlock()
		s.publishNotes()
		return "Removed " + id + ".", nil

	case "clear_notes":
		wid, err := argInt(args, "window_id")
		if err != nil {
			return "", err
		}
		if s.daemonOwned {
			if err := client.NotesClear(wid); err != nil {
				return "", err
			}
			return "Cleared.", nil
		}
		if err := s.send(wid, map[string]any{"cmd": "clear"}); err != nil {
			return "", err
		}
		// Also drop the panel, so the window-count limit reflects reality.
		_ = s.send(wid, map[string]any{"cmd": "detach"})
		s.detach(wid)
		s.mu.Lock()
		delete(s.notes, wid)
		s.mu.Unlock()
		s.publishNotes()
		return "Cleared.", nil

	case "read_replies":
		want, hasWant := args["window_id"].(float64)
		if s.daemonOwned {
			// Pull anything new from the daemon's log into the local buffer, then
			// fall through to the same filter/drain below. The cursor is ours
			// alone, so another MCP client reading its replies cannot blind us.
			evs, seq, err := client.NotesReplies(s.lastReplySeq)
			if err == nil {
				s.mu.Lock()
				s.events = append(s.events, evs...)
				if len(s.events) > maxReplyEvents {
					s.events = s.events[len(s.events)-maxReplyEvents:]
				}
				s.lastReplySeq = seq
				s.mu.Unlock()
			}
		}
		s.mu.Lock()
		var out, keep []map[string]any
		for _, ev := range s.events {
			w, _ := ev["window"].(float64)
			if !hasWant || w == want {
				out = append(out, ev)
			} else {
				keep = append(keep, ev)
			}
		}
		s.events = keep
		s.mu.Unlock()
		if len(out) == 0 {
			return "No replies.", nil
		}
		var b strings.Builder
		for _, ev := range out {
			line, _ := json.Marshal(ev)
			b.Write(line)
			b.WriteByte('\n')
		}
		return strings.TrimRight(b.String(), "\n"), nil
	}
	return "", fmt.Errorf("unknown tool: %s", name)
}

// ---------------------------------------------------------------- JSON-RPC

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func runMCP(_ []string) error { return serveMCP(os.Stdin, os.Stdout) }

// serveMCP answers one client's requests from in until it closes its end,
// writing every message to w.
func serveMCP(in *os.File, w io.Writer) error {
	srv := newMCPServer()
	// Ask once, at startup, who owns the notes. Reachable daemon (the normal
	// case) => this process is stateless and every tool call is forwarded.
	srv.daemonOwned = client.NotesDaemonReachable()
	// Record the version we boot at so a later in-place re-exec (self-update) can
	// tell the client's cached tool list is stale (see schemaStaleWarning).
	rememberBootVersion()
	defer srv.shutdown()

	// Watch for reminal replacing our own binary (a self-update) so we can swap
	// onto it between requests instead of serving a stale tool list until the
	// client happens to restart us. Looked at with the tool list, on the one
	// watch below.
	selfWatch := mcpSelfWatch()

	out := newMCPOut(w)
	// Every message out goes through send: one path to stdout, safe to use
	// from the tool list watch as well as from this loop.
	send := out.send
	reply := func(id json.RawMessage, result any) {
		send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	// Tool calls run beside the reader (see tools/call below). calls says how
	// many are running; callsWG lets the server wait for them as it returns.
	var calls atomic.Int64
	var callsWG sync.WaitGroup
	// Answers still to come are sent before the server returns, unless the
	// client has gone and they take too long.
	defer func() {
		done := make(chan struct{})
		go func() { callsWG.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(mcpCallsStopWait):
		}
	}()
	// A swap onto a new binary never happens while this process holds notes
	// of its own: with no daemon to keep them, exec would drop them and the
	// badge helper with them.
	mcpIdle = func() {
		if !srv.daemonOwned && srv.hasNotes() {
			return
		}
		// Never swap with a call running: its answer would be lost with
		// this image. Only the reader starts calls, and it is the one here,
		// so none can start before this returns.
		if calls.Load() > 0 {
			return
		}
		// Held across the swap so the tool list watch is never part way
		// through a line when this image is replaced.
		out.mu.Lock()
		defer out.mu.Unlock()
		maybeReexec()
	}

	// Tell the client when the tools it would be listed now are not the ones
	// it has (mcp_toolschanged.go), and look at our own binary with it. Stops
	// with this function, which returns when the client closes stdin.
	watch := &toolsWatch{send: send, key: mcpWatchKey(), also: selfWatch}
	ticks, stopTicks := mcpToolsTicks()
	defer stopTicks()
	watchDone := mcpToolsWatchDone
	stopTools, toolsStopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(toolsStopped)
		watch.run(stopTools, ticks)
		if watchDone != nil {
			watchDone()
		}
	}()
	// This function does not return with the watch still running: a look in
	// flight would otherwise read the tool list after the caller has gone on
	// (a test putting toolsHere back raced exactly that). Nothing here holds
	// the output lock or the watch's own lock by now, so a look in flight
	// finishes in a few file stats and one short line out. The one thing
	// that could hold it is a client that closed stdin and then stopped
	// reading a full stdout, and exit is not worth waiting on that client
	// for, so the wait is bounded.
	defer func() {
		close(stopTools)
		select {
		case <-toolsStopped:
		case <-time.After(mcpToolsStopWait):
		}
	}()

	// We just re-exec'd onto a new binary, keeping the client's pipes: the tools
	// it listed came from the previous image and may be out of date. Tell it, the
	// way the protocol provides for, so a client that honours listChanged
	// refreshes on its own and nobody has to restart anything.
	if os.Getenv(reloadedEnv) != "" {
		_ = os.Unsetenv(reloadedEnv)
		send(map[string]any{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"})
		// The client did its initialize with the previous image and will not
		// do it again. It has now been told to fetch the list as it stands,
		// so later changes count from here.
		watch.clientReady()
	}

	// One request per line. Between lines, and only then, the process may
	// swap itself onto a newly installed binary (mcpReadLines).
	mcpReadLines(in, func(line string) {
		// A request is a client at work: it hears of a change within
		// seconds, and a swap found here happens as this one is answered.
		watch.lookIfStale()
		msg, ok := mcpParseLine(line, send)
		if !ok {
			return
		}
		switch msg.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			// Named `proto`, not `version`: the latter shadows reminal's own
			// build version and silently reports the protocol string as the
			// server version.
			proto := p.ProtocolVersion
			if proto == "" {
				proto = mcpProtocolFallback
			}
			reply(msg.ID, map[string]any{
				"protocolVersion": proto,
				"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
				"serverInfo":      map[string]any{"name": "reminal", "version": version},
				"instructions":    mcpInstructions,
			})
		case "notifications/initialized":
			// The handshake is done: from here the client may be told that
			// the tool list changed.
			watch.clientReady()
		case "ping":
			reply(msg.ID, map[string]any{})
		case "tools/list":
			// The client's list is now one we produced, so a later tool call is
			// not cache reuse (see cacheReuseWarning).
			noteToolsListServed()
			tools := mcpToolList()
			// Remembered before it is sent, so a change after this point is
			// one the client is told about.
			watch.listed(toolsKey(tools))
			reply(msg.ID, map[string]any{"tools": tools})
		case "tools/call":
			// Each call runs on its own, and the loop goes on reading: one
			// that takes minutes must not hold up a ping or another call
			// sent after it. Counted before it starts, here on the reading
			// side, so the idle hook above never sees none running while
			// one is about to.
			calls.Add(1)
			callsWG.Add(1)
			go func() {
				defer callsWG.Done()
				defer calls.Add(-1)
				answerToolCall(srv, msg, send, reply)
			}()
		default:
			if len(msg.ID) == 0 {
				return // a notification; nothing to answer
			}
			send(map[string]any{
				"jsonrpc": "2.0", "id": msg.ID,
				"error": map[string]any{"code": -32601, "message": "method not found: " + msg.Method},
			})
		}
	})
	return nil
}

// mcpCallsStopWait bounds how long the server, once the client has closed
// stdin, waits for calls still running to send their answers.
var mcpCallsStopWait = 10 * time.Second

// mcpProgressEvery is how often a running call whose request carried a
// progress token tells the client it is still going. A client that gives up
// on a call it has heard nothing about for a while keeps waiting on one that
// says so. A variable so a test need not wait that long.
var mcpProgressEvery = 30 * time.Second

// mcpRunTool runs one tool and returns its answer: content blocks of its own
// (the browser tools: a screenshot is an image) or text. A variable so a test
// can add a tool the real list does not have.
var mcpRunTool = func(srv *mcpServer, name string, args map[string]any) ([]any, string, error) {
	if strings.HasPrefix(name, "browser_") {
		blocks, err := mcpBrowser(name, args)
		return blocks, "", err
	}
	text, err := srv.callTool(name, args)
	return nil, text, err
}

// answerToolCall runs one tools/call and sends its answer. It runs beside the
// request reader, so everything it sends goes through send and reply, the
// one locked way out.
func answerToolCall(srv *mcpServer, msg rpcMessage, send func(map[string]any), reply func(json.RawMessage, any)) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
		Meta      struct {
			ProgressToken json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(msg.Params, &p)
	stopProgress := mcpSendProgress(p.Meta.ProgressToken, send)
	blocks, text, err := mcpRunTool(srv, p.Name, p.Arguments)
	// No progress may follow the answer.
	stopProgress()
	// A version-skew warning, when present, rides as its OWN content
	// block — never inlined into the result text, which for some tools is
	// JSON the agent parses.
	warn := schemaStaleWarning()
	if warn == "" {
		// No provable version skew — but the client may still be working
		// from a list an earlier process gave it.
		warn = cacheReuseWarning()
	}
	content := make([]any, 0, 2)
	if warn != "" {
		content = append(content, map[string]any{"type": "text", "text": warn})
	}
	if err != nil {
		// Tool failures are results, not protocol errors — the model
		// should see them and be able to correct course.
		content = append(content, map[string]any{"type": "text", "text": "Error: " + err.Error()})
		reply(msg.ID, map[string]any{"content": content, "isError": true})
	} else if blocks != nil {
		content = append(content, blocks...)
		reply(msg.ID, map[string]any{"content": content})
	} else {
		content = append(content, map[string]any{"type": "text", "text": text})
		reply(msg.ID, map[string]any{"content": content})
	}
}

// mcpSendProgress tells the client, every mcpProgressEvery, that the call
// whose request carried token is still running, counting up each time. It
// returns a stop that ends the ticks and returns only once no more can be
// sent. A request with no token asked for none, and gets none.
func mcpSendProgress(token json.RawMessage, send func(map[string]any)) (stop func()) {
	if len(token) == 0 || string(token) == "null" {
		return func() {}
	}
	quit, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(mcpProgressEvery)
		defer t.Stop()
		for n := 1; ; n++ {
			select {
			case <-quit:
				return
			case <-t.C:
				send(map[string]any{"jsonrpc": "2.0", "method": "notifications/progress", "params": map[string]any{
					"progressToken": token, "progress": n, "message": "still running",
				}})
			}
		}
	}()
	return func() { close(quit); <-stopped }
}

// mcpParseLine reads one request line. One that is not a request is answered
// as JSON-RPC asks, through send (the loop's one way out), never dropped in
// silence — a caller could not tell its line was never read: -32700 for a
// line that is not JSON, -32600 for JSON that is not a request object. Its id
// cannot be read from either, so the answer's is null.
func mcpParseLine(line string, send func(map[string]any)) (rpcMessage, bool) {
	var msg rpcMessage
	err := json.Unmarshal([]byte(line), &msg)
	if err == nil {
		return msg, true
	}
	code, what := -32700, "Parse error: "+err.Error()
	if json.Valid([]byte(line)) {
		code, what = -32600, "Invalid Request: not a request object"
	}
	send(map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": code, "message": what}})
	return msg, false
}
