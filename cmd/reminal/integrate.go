// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

// `reminal integrate` — register reminal's MCP server with every coding agent
// installed on this machine, in each one's own native format.
//
// Why this exists: an MCP server nobody registers is an MCP server that does not
// exist. The registration itself is a one-time chore that differs per agent —
// some have an `mcp add` subcommand, some want JSON edited in a config file —
// and asking a user to look up the right incantation for each of their agents is
// how a feature goes undiscovered. This collapses it to one command.
//
// It is deliberately cautious about other people's config: it prints the plan
// and asks before touching anything, backs up each JSON file it edits, and
// preserves unknown keys rather than rewriting the file wholesale.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"reminal/internal/atomicfile"
	"reminal/internal/client"
	"reminal/internal/piext"
	"reminal/internal/protocol"
	"reminal/internal/session"
)

// mcpServerName is the key reminal registers itself under, in every agent.
const mcpServerName = "reminal"

// agentTarget is one coding agent we know how to register with. Exactly one of
// cliAdd or file is set: prefer the agent's own CLI where it has one, since that
// keeps us out of the business of guessing its config schema.
type agentTarget struct {
	Name string // human label, e.g. "Claude Code"
	Bin  string // binary to look for on PATH

	// CLI route: args appended to Bin. %CMD% expands to the reminal path.
	cliAdd    []string
	cliRemove []string

	// File route: JSON config we merge into.
	file    string   // path relative to $HOME
	keyPath []string // where the server map lives, e.g. ["mcpServers"]
	entry   func(exe string) map[string]any

	// hooks, when set, installs reminal's attention lifecycle hooks into this
	// agent's config (separate from MCP registration). nil for agents whose hook
	// support we haven't wired yet — those still get MCP + the screen fallback.
	hooks *hookSpec

	// plugin, for an agent whose hooks are a plugin file it loads (OpenCode),
	// rather than entries in its config.
	plugin *pluginFile

	// Extension route: an agent with its own extension system takes a package
	// rather than a config entry, and one package does both jobs — it hands the
	// agent reminal's tools AND reports the session's attention state — so these
	// targets carry no cliAdd, file, or hooks of their own.
	install    func(home, exe string, remove bool) error
	installHow string // what the plan line says, relative to $HOME
	// refresh brings an installed copy up to this binary's at reminal's
	// start, when it is one a reminal wrote and nobody changed
	// (integrate_refresh.go).
	refresh func(home, exe string) (piext.RefreshResult, string, error)

	// Read-back (see integrate_check.go). A CLI-route agent keeps its
	// registration somewhere its `mcp add` decides; checkFile/checkKey (JSON)
	// or checkTOML name that place. File-route agents are read from file/keyPath.
	checkFile string
	checkKey  []string
	checkTOML string
	// aroundAdd, when set, runs the `mcp add` (add) and finishes what it
	// cannot fully make: a setting it has no flag for, which it also drops
	// when it writes the entry over. Run on every add, so an entry an older
	// reminal registered is brought up to date too.
	aroundAdd func(home string, add func() error) error

	// speak, for an agent that asks before every call of a tool: speak
	// allowed in its own permissions, so a spoken answer does not wait on
	// the screen (integrate_speak.go).
	speak *speakAllow
}

func stdioEntry(exe string) map[string]any {
	return map[string]any{"command": exe, "args": []string{"mcp"}}
}

// opencodeEntry is the server entry OpenCode, and Kilo Code CLI after it,
// read: a local command and its arguments as one list.
func opencodeEntry(exe string) map[string]any {
	return map[string]any{"type": "local", "command": []string{exe, "mcp"}, "enabled": true}
}

// ---- Attention hooks -------------------------------------------------------
//
// Alongside the MCP server, `reminal integrate` installs lifecycle hooks so an
// agent reports its attention state (working / input / done) precisely, via
// `reminal hook <state>`, instead of us inferring it from the screen. Each agent
// exposes different events and a different config shape; hookSpec captures both.

const hookMarker = "reminalHook" // tags OUR hook entries so we can find/remove them

type hookShape int

const (
	// shapeMatcher: Claude Code / Gemini / Qwen — an event maps to a list of
	// {matcher?, hooks:[{type:"command", command}]} groups.
	shapeMatcher hookShape = iota
	// shapeFlat: Cursor / Crush — an event maps to a list of {command,...} entries.
	shapeFlat
	// shapeCopilot: Copilot CLI — an event maps to a list of {type:"command",
	// bash, timeoutSec} entries.
	shapeCopilot
)

// copilotHookTimeout is how long Copilot CLI lets one of our hooks run, in
// seconds: ours returns at once (stdinWait bounds its read).
const copilotHookTimeout = 10

type hookEvent struct {
	Event string // the agent's own event name, e.g. "Notification"
	State string // our state it maps to: "working" | "input" | "done"
	// Matcher narrows a tool event to the tools named (shapeMatcher only);
	// empty, the entry carries no matcher at all.
	Matcher string
	// MinVersion is the agent's own version the event first exists in. An
	// older agent may reject its whole hooks block for an event it does not
	// know — Claude Code 2.1.77 ran none of its hooks with "StopFailure" in
	// them (tried in Docker) — so below it, or with no version read, the
	// event is not written, and one written before is taken out.
	MinVersion string
	// OldRunsNone: an agent older than MinVersion runs none of its hooks
	// while any entry for the event is in its file (Claude Code 2.1.77).
	OldRunsNone bool
}

// hookSpec is how to install reminal's attention hooks into one agent's config.
type hookSpec struct {
	file   string         // config file, relative to $HOME
	key    []string       // path to the hooks object within it, e.g. ["hooks"]
	extra  map[string]any // top-level keys to ensure (e.g. Cursor's {"version":1})
	events []hookEvent    // event → state mappings (an agent may lack some states)
	shape  hookShape
	// cleanTop: also take our entries out of event lists at the top of the
	// file, where an earlier reminal put them (Antigravity's hooks live under
	// a name; left at the top, they make agy reject the whole file).
	cleanTop bool
	// dropEmpty: on --remove, delete the file once only extra is left in it,
	// if reminal made it (no .bak: backupOnce keeps one of a file that was
	// there before reminal first wrote it).
	dropEmpty bool
	// planNote: said after "attention hooks" in the plan line.
	planNote string
	// version is the agent's own, as it says (agentVersion), for the events
	// that need one (hookEvent.MinVersion); "" when not read.
	version string
	// calls: reminal as the entries already in the file name it, quoted as
	// they quote it (healAddedHooks): an entry added beside them calls the
	// same one. "" for the reminal given to applyHooks.
	calls string
}

// hookEventFits says whether ev can be written for an agent of version
// have: it needs none, or have is at least what it needs.
func hookEventFits(ev hookEvent, have string) bool {
	return ev.MinVersion == "" || versionAtLeast(have, ev.MinVersion)
}

var versionRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// versionAtLeast compares the first x.y.z in have with min's; false when
// have holds none.
func versionAtLeast(have, min string) bool {
	h, m := versionRe.FindStringSubmatch(have), versionRe.FindStringSubmatch(min)
	if h == nil || m == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		a, _ := strconv.Atoi(h[i])
		b, _ := strconv.Atoi(m[i])
		if a != b {
			return a > b
		}
	}
	return true
}

// agentVersionWait caps asking an agent its version: an abort cap, for a
// CLI that hangs; it answers at once.
const agentVersionWait = 15 * time.Second

// agentVersion is what `<bin> --version` says; "" when it cannot be run.
func agentVersion(bin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), agentVersionWait)
	defer cancel()
	// Apart from any session it is run in (session.ProbeCommand).
	out, err := session.RunProbe(session.ProbeCommand(ctx, bin, "--version"), false)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// hookCommand is the shell command an agent runs on an event. The reminal path
// is quoted so a path with spaces (an app bundle, a username with a space,
// Program Files) still works when the harness runs it through a shell. Quoting
// is OS-specific: cmd.exe treats only double quotes as quoting — a single-quoted
// path is passed through literally and the command fails — so on Windows we
// double-quote, and on POSIX shells we single-quote (with escaping).
func hookCommand(exe, state string) string {
	return quoteExe(exe) + " hook " + state
}

func quoteExe(exe string) string { return quoteExeFor(exe, runtime.GOOS) }

func quoteExeFor(exe, goos string) string {
	if goos == "windows" {
		// Claude Code runs Windows hooks through bash (the hook error shows
		// /usr/bin/bash), where an unquoted native path's backslashes are eaten as
		// escape sequences — C:\Users\harsh -> C:Usersharsh, "command not found".
		// Forward slashes are accepted by the Windows loader and mean nothing
		// special to bash, so the path survives with no escaping. Spaces still need
		// a quote, and the shell is bash, so single-quote (not cmd's double).
		exe = strings.ReplaceAll(exe, `\`, `/`)
	}
	if strings.ContainsAny(exe, " \t") {
		return "'" + strings.ReplaceAll(exe, "'", `'\''`) + "'"
	}
	return exe
}

// applyHooks merges reminal's attention hooks into an agent's JSON config —
// preserving every other hook and key, backing up first, and (on remove, or
// re-run) dropping only the entries tagged with hookMarker so it's idempotent.
func applyHooks(spec *hookSpec, home, exe string, remove bool) error {
	path := filepath.Join(home, spec.file)
	root := map[string]any{}
	if raw, err := os.ReadFile(path); err == nil {
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &root); err != nil {
				return fmt.Errorf("%s is not valid JSON; leaving it alone", path)
			}
		}
		if err := backupOnce(path, raw); err != nil {
			return fmt.Errorf("writing backup: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	} else if remove {
		return nil // nothing installed
	}

	if spec.cleanTop {
		for ev, v := range root {
			list, ok := v.([]any)
			if !ok {
				continue
			}
			kept := list[:0:0]
			for _, item := range list {
				if m, ok := item.(map[string]any); ok && ourHookEntry(m) {
					continue
				}
				kept = append(kept, item)
			}
			if len(kept) == 0 {
				delete(root, ev)
			} else {
				root[ev] = kept
			}
		}
	}

	// Walk to the hooks object, creating levels only when installing.
	node := root
	for _, k := range spec.key {
		next, ok := node[k].(map[string]any)
		if !ok {
			if remove {
				return nil
			}
			next = map[string]any{}
			node[k] = next
		}
		node = next
	}

	for _, ev := range spec.events {
		list, _ := node[ev.Event].([]any)
		// Drop any prior reminal entry for this event (idempotent + removal).
		kept := list[:0:0]
		for _, item := range list {
			if m, ok := item.(map[string]any); ok && ourHookEntry(m) {
				continue
			}
			kept = append(kept, item)
		}
		if !remove && hookEventFits(ev, spec.version) {
			if spec.calls != "" {
				kept = append(kept, hookEntryCalling(spec.shape, spec.calls+" hook "+ev.State, ev))
			} else {
				kept = append(kept, hookEntry(spec.shape, exe, ev))
			}
		}
		if len(kept) == 0 {
			delete(node, ev.Event)
		} else {
			node[ev.Event] = kept
		}
	}

	if !remove {
		for k, v := range spec.extra {
			if _, ok := root[k]; !ok {
				root[k] = v
			}
		}
	}

	// Nothing of the person's left, in a file reminal made: gone with ours.
	if remove && spec.dropEmpty && nothingButOurs(spec, root) && madeByReminal(spec, path) {
		_ = os.Remove(path + ".bak")
		return os.Remove(path)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	buf, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return writeAgentConfig(path, append(buf, '\n'))
}

// writeAgentConfig writes an agent's config file, private to its owner. A
// link to it (settings kept in a dotfiles repo) stays a link: what it names
// is written — written to the link's own path, the link was replaced by a
// file, and the repo's copy went stale.
func writeAgentConfig(path string, b []byte) error {
	mode := os.FileMode(0o600)
	if real, err := filepath.EvalSymlinks(path); err == nil && real != path {
		// A link's target keeps its own mode: it is the person's file, in
		// their repo (review).
		path = real
		if st, err := os.Stat(real); err == nil {
			mode = st.Mode().Perm()
		}
	}
	return atomicfile.Write(path, b, mode)
}

// backupOnce keeps the file as it was BEFORE reminal first touched it. A
// backup rewritten on every run would, by the second run, hold a file
// reminal had already changed — no backup at all.
func backupOnce(path string, raw []byte) error {
	if _, err := os.Stat(path + ".bak"); err == nil {
		return nil
	}
	return atomicfile.Write(path+".bak", raw, 0o600)
}

// reminalHookCmdRe is the whole command of one of our hook entries and nothing
// else: reminal's path (bare, or quoted when it has spaces; .exe on Windows),
// then `hook <state>`. A person's hook that merely mentions reminal, or runs
// our command and then something more, is not ours.
var reminalHookCmdRe = regexp.MustCompile("^\\s*(?:'(?:[^']*/)?reminal(?:\\.exe)?'|\"(?:[^\"$`]*[/\\\\])?reminal(?:\\.exe)?\"|(?:[^\\s'\"$`;&|<>()]*[/\\\\])?reminal(?:\\.exe)?) hook (?:working|input|done|failed|notify|subagent|ready)\\s*$")

// ourHookEntry says whether a config entry is one of ours: tagged with
// hookMarker, or, since an agent may rewrite its settings and drop keys it
// does not know (Claude Code does, on sign-in), running only reminal's hook
// commands. Untagged ones were added again on every integrate, and every hook
// then fired twice.
func ourHookEntry(m map[string]any) bool {
	if _, mine := m[hookMarker]; mine {
		return true
	}
	// An untagged entry is ours only if it is exactly what we write: a flat
	// {command}, or a group of {type, command} hooks with at most an empty
	// matcher. Anything a person added to it (a timeout, a matcher) makes it
	// theirs.
	if c, ok := m["command"].(string); ok {
		return len(m) == 1 && reminalHookCmdRe.MatchString(c)
	}
	// Copilot CLI's {type:"command", bash, timeoutSec?}.
	if c, ok := m["bash"].(string); ok {
		for k := range m {
			if k != "bash" && k != "type" && k != "timeoutSec" {
				return false
			}
		}
		t, _ := m["type"].(string)
		return t == "command" && reminalHookCmdRe.MatchString(c)
	}
	hs, ok := m["hooks"].([]any)
	if !ok || len(hs) == 0 {
		return false
	}
	for k, v := range m {
		if k == "hooks" {
			continue
		}
		if k == "matcher" {
			if s, _ := v.(string); s == "" {
				continue
			}
		}
		return false
	}
	for _, h := range hs {
		hm, ok := h.(map[string]any)
		if !ok || len(hm) > 2 {
			return false
		}
		if t, has := hm["type"]; has && t != "command" {
			return false
		}
		c, _ := hm["command"].(string)
		if !reminalHookCmdRe.MatchString(c) {
			return false
		}
	}
	return true
}

// hookEntry builds one config entry in the agent's expected shape, tagged with
// hookMarker so we can find and remove exactly our own on a re-run or --remove.
func hookEntry(shape hookShape, exe string, ev hookEvent) map[string]any {
	return hookEntryCalling(shape, hookCommand(exe, ev.State), ev)
}

// hookEntryCalling is hookEntry with its command given whole.
func hookEntryCalling(shape hookShape, cmd string, ev hookEvent) map[string]any {
	switch shape {
	case shapeFlat:
		return map[string]any{"command": cmd, hookMarker: ev.State}
	case shapeCopilot:
		return map[string]any{"type": "command", "bash": cmd, "timeoutSec": copilotHookTimeout, hookMarker: ev.State}
	default: // shapeMatcher
		e := map[string]any{
			"hooks":    []any{map[string]any{"type": "command", "command": cmd}},
			hookMarker: ev.State,
		}
		if ev.Matcher != "" {
			e["matcher"] = ev.Matcher
		}
		return e
	}
}

// agentTargets is the registration matrix. Kept explicit rather than clever:
// every one of these was verified against the tool's actual CLI or docs, and a
// wrong guess here silently corrupts somebody's config.
func agentTargets() []agentTarget {
	return []agentTarget{
		{
			// --scope user is load-bearing: `claude mcp add` defaults to "local",
			// which registers only for the directory it was run in. Without it
			// this command would appear to work and then do nothing everywhere
			// else. Same for the removal, or it looks for a local entry that was
			// never written.
			Name: "Claude Code", Bin: "claude",
			cliAdd:    []string{"mcp", "add", "--scope", "user", mcpServerName, "--", "%CMD%", "mcp"},
			cliRemove: []string{"mcp", "remove", "--scope", "user", mcpServerName},
			checkFile: ".claude.json", checkKey: []string{"mcpServers"},
			speak: allowListSpeak(".claude/settings.json"),
			hooks: &hookSpec{
				file: ".claude/settings.json", key: []string{"hooks"}, shape: shapeMatcher,
				events: []hookEvent{
					{Event: "UserPromptSubmit", State: "working"}, // a turn begins
					{Event: "PermissionRequest", State: "input"},  // blocked on your approval — the precise event
					{Event: "Notification", State: "notify"},      // idle (or, on older builds, permission) — split by payload
					{Event: "Stop", State: "done"},                // turn finished, with what it left running
					// Its turn ended on an API error instead — a usage limit's
					// refusal, a login gone: fires in Stop's place.
					{Event: "StopFailure", State: "failed", MinVersion: "2.1.78", OldRunsNone: true},
					// One of its own subagents finished: what is still running.
					{Event: "SubagentStop", State: "subagent"},
					// Up and reading its input: started, or resumed (a long
					// conversation loads for a while first).
					{Event: "SessionStart", State: "ready"},
				},
			},
		},
		{
			Name: "Codex CLI", Bin: "codex",
			cliAdd:    []string{"mcp", "add", mcpServerName, "--", "%CMD%", "mcp"},
			cliRemove: []string{"mcp", "remove", mcpServerName},
			checkTOML: ".codex/config.toml",
			aroundAdd: codexAddWithToolTimeout,
			// No hooks: Codex runs them from its app-server, shared by every
			// Codex on the machine and started inside the first one's
			// session, so each would report as that session.
		},
		{
			Name: "Antigravity CLI", Bin: "agy",
			cliAdd:    []string{"mcp", "add", mcpServerName, "--", "%CMD%", "mcp"},
			cliRemove: []string{"mcp", "remove", mcpServerName},
			checkFile: ".gemini/config/mcp_config.json", checkKey: []string{"mcpServers"},
			// Its hooks (~/.gemini/config/hooks.json): each set under a name of
			// its own, as flat {command} entries — agy rejects the whole file if
			// events sit at its top. It has no event for waiting on the person.
			hooks: &hookSpec{
				file: ".gemini/config/hooks.json", key: []string{mcpServerName}, shape: shapeFlat, cleanTop: true,
				events: []hookEvent{
					{Event: "PreInvocation", State: "working"}, // a turn begins
					{Event: "Stop", State: "done"},             // turn finished
					// No event for being up at its prompt: its SessionStart
					// (1.5.12) fires with the first message, a moment before
					// PreInvocation, so "ready" would say nothing "working"
					// does not.
				},
			},
		},
		{
			// opencode's `mcp add` is interactive, so drive its config instead.
			Name: "OpenCode", Bin: "opencode",
			file: ".config/opencode/opencode.json", keyPath: []string{"mcp"}, entry: opencodeEntry,
			plugin: &pluginFile{path: ".config/opencode/plugin/reminal.js", body: opencodePlugin},
		},
		{
			// Kilo Code CLI is OpenCode's fork: the same server entry and the
			// same plugin, in its own config dir (it reads nothing of
			// OpenCode's). Its own config is kilo.jsonc, comments and all,
			// which a JSON merge would lose; it also reads a kilo.json beside
			// it and merges the two, so ours goes there. Its `mcp add` has no
			// remove to go with it.
			Name: "Kilo Code CLI", Bin: "kilo",
			file: ".config/kilo/kilo.json", keyPath: []string{"mcp"}, entry: opencodeEntry,
			plugin: &pluginFile{path: ".config/kilo/plugin/reminal.js", body: opencodePlugin},
		},
		{
			Name: "Cursor CLI", Bin: "cursor-agent",
			file: ".cursor/mcp.json", keyPath: []string{"mcpServers"}, entry: stdioEntry,
			// Its hooks (~/.cursor/hooks.json, {version: 1, hooks: {event:
			// [{command}]}}), merged into the person's own file: a turn's
			// start and end, and its start, so voice knows it is up before
			// its first message. It has no event for waiting on the person
			// (a command approval is inside the turn: "working"). The file is
			// deleted on --remove only if reminal made it and nothing else is
			// left in it.
			hooks: &hookSpec{
				file: ".cursor/hooks.json", key: []string{"hooks"}, shape: shapeFlat,
				extra:     map[string]any{"version": 1},
				dropEmpty: true,
				planNote:  "in ~/.cursor/hooks.json, merged with yours",
				events: []hookEvent{
					{Event: "beforeSubmitPrompt", State: "working"}, // a turn begins
					{Event: "stop", State: "done"},                  // turn finished (completed, aborted or failed)
					{Event: "sessionStart", State: "ready"},         // a new chat, at its start
				},
			},
		},
		{
			// Its `mcp add` writes ~/.copilot/mcp-config.json, for the user:
			// it has no scope to choose. Its hooks go in a file of our own in
			// ~/.copilot/hooks, which it reads every one of.
			Name: "Copilot CLI", Bin: "copilot",
			cliAdd:    []string{"mcp", "add", mcpServerName, "--", "%CMD%", "mcp"},
			cliRemove: []string{"mcp", "remove", mcpServerName},
			checkFile: ".copilot/mcp-config.json", checkKey: []string{"mcpServers"},
			hooks: &hookSpec{
				file: ".copilot/hooks/reminal.json", key: []string{"hooks"}, shape: shapeCopilot,
				extra: map[string]any{"version": 1},
				events: []hookEvent{
					{Event: "userPromptSubmitted", State: "working"}, // a turn begins, its own automatic ones too
					{Event: "permissionRequest", State: "input"},     // blocked on your approval
					{Event: "agentStop", State: "done"},              // turn finished
					// Its first prompt: it has none before one (its sessionStart
					// fires with the first message, never while signed out).
					{Event: "sessionStart", State: "ready"},
				},
			},
		},
		{
			Name: "Gemini CLI", Bin: "gemini",
			file: ".gemini/settings.json", keyPath: []string{"mcpServers"}, entry: stdioEntry,
			speak: geminiSpeak(),
			hooks: &hookSpec{
				file: ".gemini/settings.json", key: []string{"hooks"}, shape: shapeMatcher,
				events: []hookEvent{
					{Event: "BeforeAgent", State: "working"},
					{Event: "Notification", State: "input"}, // observability-only; fires on tool-permission
					{Event: "AfterAgent", State: "done"},
					// Up and reading its input: started, resumed or cleared
					// (its payload's "source", as Claude Code's).
					{Event: "SessionStart", State: "ready"},
				},
			},
		},
		{
			Name: "Qwen Code", Bin: "qwen",
			file: ".qwen/settings.json", keyPath: []string{"mcpServers"}, entry: qwenEntry,
			speak: qwenSpeak(),
			hooks: &hookSpec{
				file: ".qwen/settings.json", key: []string{"hooks"}, shape: shapeMatcher,
				events: []hookEvent{
					{Event: "UserPromptSubmit", State: "working"},
					{Event: "Notification", State: "notify"}, // idle_prompt + permission_prompt — split by payload
					{Event: "Stop", State: "done"},
					// Its turn ended on an error instead (the service refusing:
					// a rate limit, billing, a login gone; or its own loop
					// detection): fires in Stop's place, from 0.14.4 on, with
					// the same "error" word Claude Code's carries. Without it
					// such a turn read as still at work until the screen had
					// been still for a while. (0.14.3 runs its other hooks
					// with the event in its settings, tried in Docker; an
					// older one is not handed it all the same.)
					{Event: "StopFailure", State: "failed", MinVersion: "0.14.4"},
					{Event: "SessionStart", State: "ready"},
				},
			},
		},
		{
			Name: "Amp", Bin: "amp",
			file: ".config/amp/settings.json", keyPath: []string{"amp.mcpServers"}, entry: stdioEntry,
		},
		{
			// pi has no MCP client to register with — it takes an extension, which
			// covers both jobs at once: it discovers reminal's tools at runtime and
			// reports pi's lifecycle as attention state. See internal/piext.
			Name: "pi", Bin: "pi",
			install: func(home, exe string, remove bool) error {
				if remove {
					return piext.Remove(home)
				}
				return piext.Install(home, exe)
			},
			installHow: "extension in ~/.pi/agent/extensions + attention",
			refresh:    piext.Refresh,
		},
	}
}

type planStep struct {
	target  agentTarget
	binPath string
	how     string // human description of what will change
}

// integrateExe is the reminal that integrate registers: this one. A var so a
// test's output does not carry the path of the test's own binary.
var integrateExe = os.Executable

func runIntegrate(args []string) error {
	remove, assumeYes, dryRun, check, asJSON, heal, healPlugin := false, false, false, false, false, false, false
	verbose := false
	agentVersions := map[string]string{}
	var only []string
	for _, a := range args {
		switch a {
		case "--remove", "--uninstall":
			remove = true
		case "--check", "--status":
			check = true
		case "--json":
			asJSON = true
		case "-v", "--verbose":
			// With --check: where each browser's host manifest is.
			verbose = true
		case "--heal-hooks":
			// Run by a session as its claude leaves for its shell
			// (hooks_heal.go): an entry the agent is too old for taken
			// out, and said.
			heal = true
		case "--heal-plugins":
			// Run by a session or the daemon as it starts (hookheal.go):
			// reminal's own agent plugins brought up to date.
			healPlugin = true
		case "-y", "--yes":
			assumeYes = true
		case "--dry-run", "-n":
			dryRun = true
		case "-h", "--help":
			printIntegrateHelp()
			return nil
		default:
			if v, ok := strings.CutPrefix(a, "--agent-version="); ok {
				// What the session's own agent binary said it is
				// (--heal-hooks): bin=version.
				if bin, ver, ok := strings.Cut(v, "="); ok && bin != "" {
					agentVersions[bin] = ver
				}
				continue
			}
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("unknown flag %q (try --help)", a)
			}
			only = append(only, strings.ToLower(a))
		}
	}

	exe, err := integrateExe()
	if err != nil {
		return fmt.Errorf("locating reminal: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return fmt.Errorf("no home directory: the agents' configs live there")
	}
	// The start's heals (--heal-plugins, --heal-hooks) read and write the
	// agents' files under home and use nothing looked up on PATH (a heal's
	// agent versions are the session's word, never PATH's; the extension
	// heal's checkIntegration sets Installed, which it never reads), so they
	// ask no login shell for one: every session runs one as it starts, and a
	// restart of them all had each ask its login shell at once. Setup,
	// --check and --remove resolve the agents, and widen it.
	if check || (!heal && !healPlugin) {
		widenPATH(home)
	}

	// The browser (integrate_chrome.go) is set up with everything else, or
	// alone as `reminal integrate chrome`; the person's consent, asked in
	// the browser for each session, is its gate.
	wantBrowser := len(only) == 0 || slices.Contains(only, "chrome")

	if verbose && !check {
		return fmt.Errorf("-v goes with --check (reminal integrate --check -v)")
	}
	if check {
		report := integrationReport(home, exe, only)
		var names []string
		for _, st := range report {
			names = append(names, st.Name)
		}
		if wantBrowser && !asJSON {
			names = append(names, chromeNames(chromeBrowsers(home))...)
		}
		o := newIntegrateOut(names...)
		if err := printIntegrationReport(o, report, asJSON); err != nil {
			return err
		}
		if wantBrowser && !asJSON {
			printChromeCheck(o, home, exe, verbose)
			// Browser connect (integrate_chrome_connect.go): whether the
			// extension is connected.
			printBrowserConnectCheck(home)
		}
		return nil
	}
	if heal {
		for _, line := range healHooks(home, sessionVersions(agentVersions)) {
			fmt.Println(line)
		}
		// And an entry this agent, at the version its session says, is
		// new enough for and does not have yet (hooks_heal_added.go).
		for _, line := range healAddedHooks(home, exe, sessionVersions(agentVersions)) {
			fmt.Println(line)
		}
		return nil
	}
	if healPlugin {
		healPlugins(home)
		// And its own extensions (pi's), copied into the agent's folder
		// (integrate_refresh.go).
		for _, line := range healExtensions(home, exe) {
			fmt.Println(line)
		}
		// And its own hooks an upgrade added, for the agents already set up.
		for _, line := range healAddedHooks(home, exe, nil) {
			fmt.Println(line)
		}
		return nil
	}

	var plan []planStep
	var skipped []string
	for _, t := range agentTargets() {
		if len(only) > 0 && !matchesAny(t, only) {
			continue
		}
		path, err := exec.LookPath(t.Bin)
		if err != nil {
			skipped = append(skipped, t.Name)
			continue
		}
		how := ""
		switch {
		case t.install != nil:
			how = t.installHow
		case t.cliAdd != nil:
			how = "via " + t.Bin + " mcp add"
			if remove {
				how = "via " + t.Bin + " mcp remove"
			}
		default:
			how = filepath.Join("~", t.file)
		}
		if t.hooks != nil {
			how += " + attention hooks"
			if t.hooks.planNote != "" {
				how += " " + t.hooks.planNote
			}
		} else if t.plugin != nil {
			how += " + attention plugin"
		}
		if t.speak != nil {
			how += " + " + t.speak.how
		}
		plan = append(plan, planStep{target: t, binPath: path, how: how})
	}

	var browsers []chromeBrowser
	if wantBrowser {
		if remove {
			browsers = chromeOurs(home)
		} else {
			browsers = chromeBrowsers(home)
		}
	}

	if len(plan) == 0 && len(browsers) == 0 {
		fmt.Println("No supported agents found on PATH.")
		if len(skipped) > 0 {
			newIntegrateOut().para("", "  ", "Looked for: "+strings.Join(agentNames(), ", "), plain)
		}
		return nil
	}

	// The browsers as they are shown (integrate_chrome_app.go): a row for
	// each whose application is here. Every one in browsers is set up, shown
	// as a row or not. On --remove every browser taken away is a row.
	rows := browsers
	var absent []string
	if !remove && len(browsers) > 0 {
		// Those set up from a data folder alone are named with the result.
		rows, _, absent = chromeFound(home, browsers)
	}

	var names []string
	for _, p := range plan {
		names = append(names, p.target.Name)
	}
	names = append(names, chromeNames(rows)...)
	if len(browsers) > 0 && !remove {
		names = append(names, "the extension")
	}
	o := newIntegrateOut(names...)

	action := "Register"
	if remove {
		action = "Remove"
	}
	sort.Strings(skipped)
	if len(plan) > 0 {
		o.para("", "", fmt.Sprintf("%s reminal's MCP server (%s mcp) with:", action, noBreak(exe)), plain)
		fmt.Println()
		for _, p := range plan {
			o.row("", p.target.Name, p.how, cDim)
		}
		if len(skipped) > 0 {
			fmt.Println()
			o.para("  ", "    ", "not installed: "+joinNames(skipped), cDim)
		}
	}
	if len(browsers) > 0 {
		what := "Let agents in your reminal sessions use your browser (switch it off in the extension's button):"
		if remove {
			what = "Stop letting agents use your browser:"
		}
		if len(plan) > 0 {
			fmt.Println()
		}
		o.para("", "", what, plain)
		fmt.Println()
		state := "ready"
		if remove {
			state = "remove"
		}
		for _, b := range rows {
			// One that cannot work is said so here, before anything is done.
			if why := chromeCannotStart(home, b); why != "" && !remove {
				o.row("", b.Name, why, plain)
				continue
			}
			o.row("", b.Name, state, cDim)
		}
		if !remove {
			o.row("", "the extension", noBreak(tildePath(home, chromeExtensionDir(home))), cDim)
		}
		// Browsers set up from their data folder alone are named once, with
		// the result below, not here as well.
		if len(absent) > 0 {
			fmt.Println()
		}
		if len(absent) > 0 {
			o.para("  ", "    ", "not installed: "+joinNames(absent), cDim)
		}
	}
	if len(plan) == 0 && len(skipped) > 0 {
		// No agent rows above for the line to sit under: it says what it
		// is about.
		fmt.Println()
		o.para("  ", "    ", "agents not installed: "+joinNames(skipped), cDim)
	}

	if dryRun {
		fmt.Println("\nDry run — nothing changed.")
		return nil
	}
	if !assumeYes {
		fmt.Print("\nProceed? [y/N] ")
		reader := bufio.NewReader(os.Stdin)
		line, _ := reader.ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Println("Cancelled.")
			return nil
		}
	}
	fmt.Println()

	var failures int
	var done []agentTarget // set up in this run
	// Which agents an earlier run had already set up: a running one of
	// those has reminal's server, and may find new tools by itself.
	before := setUpAt(home)
	for _, p := range plan {
		var mcpErr error
		switch {
		case p.target.install != nil:
			mcpErr = p.target.install(home, exe, remove)
		case p.target.cliAdd != nil:
			add := func() error { return applyViaCLI(p, exe, remove) }
			if !remove && p.target.aroundAdd != nil {
				mcpErr = p.target.aroundAdd(home, add)
			} else {
				mcpErr = add()
			}
		default:
			mcpErr = applyViaFile(p.target, home, exe, remove)
		}
		// The MCP server and the attention hooks are separate installs; do both
		// INDEPENDENTLY. A failure of one must not skip the other: a re-run hits
		// "MCP already exists" (see applyViaCLI), and gating hooks on MCP success
		// used to mean the hooks silently never installed on any machine whose
		// MCP server was registered by an earlier version.
		var hookErr error
		if p.target.hooks != nil {
			spec := *p.target.hooks
			if !remove {
				spec.version = agentVersion(p.target.Bin)
			}
			hookErr = applyHooks(&spec, home, exe, remove)
			if hookErr == nil {
				// What was written is kept, for the heal (hooks_heal.go).
				var wrote []string
				if !remove {
					for _, ev := range spec.events {
						if hookEventFits(ev, spec.version) {
							wrote = append(wrote, ev.Event)
						}
					}
				}
				// Under the heal's lock: a reminal starting meanwhile reads
				// and writes the same note.
				withHooksHealLock(func() { setHooksWritten(home, p.target.Bin, wrote) })
			}
		}
		if p.target.plugin != nil {
			hookErr = applyPlugin(p.target.plugin, home, exe, remove)
		}
		var speakErr error
		speakNote := ""
		if p.target.speak != nil {
			speakErr = p.target.speak.apply(home, remove)
			// Left as the person set it: said, not a failure.
			var skipped *speakSkipped
			if errors.As(speakErr, &skipped) {
				speakNote, speakErr = skipped.why, nil
			}
		}
		if err := errors.Join(mcpErr, hookErr, speakErr); err != nil {
			failures++
			o.row("✗", p.target.Name, err.Error(), plain)
			continue
		}
		noteSetUp(home, p.target.Bin, !remove)
		done = append(done, p.target)
		o.row("✓", p.target.Name, p.how, cDim)
		if speakNote != "" {
			o.row(" ", "", speakNote, plain)
		}
	}

	if len(browsers) > 0 {
		failures += applyChromeTo(o, home, exe, browsers, remove)
	}

	if failures > 0 {
		return fmt.Errorf("%d of %d failed", failures, len(plan)+len(browsers))
	}
	// Browser connect (integrate_chrome_connect.go): with the extension
	// already connected there are no steps to give, only a line saying so.
	connect := newBrowserConnect(home, browsers, remove, assumeYes)
	if connect.already() {
		browsers = nil
		if len(plan) == 0 {
			connect.finish()
			return nil
		}
	}
	if remove {
		fmt.Printf("\nRemoved.\n")
		return nil
	}
	printRestartLines(o, done, before)
	// Last, so the one thing left for the person to do is what they read
	// when it stops.
	if len(browsers) > 0 {
		printChromeSteps(home, browsers)
	}
	// Browser connect (integrate_chrome_connect.go): at a terminal, offer to
	// open the extensions page, then wait for the extension to connect.
	connect.finish()
	return nil
}

// agentNeedsRestart says whether a running agent of this name has to be
// started again to find what this run set up. One that reminal was not set
// up with before has no reminal server to hear from, so it does. One that
// was, and that asks for the tool list again when told it changed
// (agentReloadsTools), finds new tools by itself.
func agentNeedsRestart(name string, setUpBefore bool) bool {
	return !(setUpBefore && agentReloadsTools(name))
}

// restartLine is what a setup says of one agent it set up: a running one
// loads its tools only when it starts, and its resume command is how it is
// started again on the same conversation.
func restartLine(t agentTarget) string {
	line := "Restart a running " + noBreak(t.Name) + " to pick up new tools"
	if resume := t.resumeHint(); resume != "" {
		return line + ": " + noBreak(resume)
	}
	return line + "."
}

// printRestartLines says, for each agent set up in this run that needs it,
// how to start it again: a line each.
func printRestartLines(o integrateOut, done []agentTarget, before map[string]int64) {
	said := false
	for _, t := range done {
		if !agentNeedsRestart(t.Name, before[t.Bin] != 0) {
			continue
		}
		if !said {
			fmt.Println()
			said = true
		}
		o.para("", "  ", restartLine(t), plain)
	}
}

// cliAddWait is how long an agent's own CLI is given to add or remove
// reminal's server: seconds at most when it works, so past this it is not
// going to answer. A var for the tests.
var cliAddWait = 45 * time.Second

func applyViaCLI(p planStep, exe string, remove bool) error {
	tmpl := p.target.cliAdd
	if remove {
		tmpl = p.target.cliRemove
	}
	args := make([]string, 0, len(tmpl))
	for _, a := range tmpl {
		args = append(args, strings.ReplaceAll(a, "%CMD%", exe))
	}
	// The agent's own CLI, asked apart from any session integrate is run in
	// (session.ProbeCommand): one that does not know the subcommand starts
	// up instead, and its hooks are no session's.
	// With a limit: a CLI that waits on something (a sign-in, a question, an
	// install that is broken) used to hold integrate there for good, with
	// nothing said and every agent after it never set up.
	ctx, cancel := context.WithTimeout(context.Background(), cliAddWait)
	defer cancel()
	out, err := session.RunProbe(session.ProbeCommand(ctx, p.binPath, args...), true)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		name := p.target.Bin
		if name == "" {
			name = filepath.Base(p.binPath)
		}
		return fmt.Errorf("%s did not answer", name)
	}
	if err != nil {
		msg := strings.TrimSpace(string(out))
		low := strings.ToLower(msg)
		// integrate must be idempotent: re-running it (e.g. to pick up newly
		// added attention hooks) must not error on state that's already how we
		// want it. Removing something never registered, or adding something
		// already registered, is a success, not a failure.
		if remove && (strings.Contains(low, "not found") || strings.Contains(low, "no such")) {
			return nil
		}
		if !remove && strings.Contains(low, "already exists") {
			return nil
		}
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", firstLine(msg))
	}
	return nil
}

// applyViaFile merges into an agent's JSON config, preserving every key it does
// not own and leaving a .bak of whatever was there before.
func applyViaFile(t agentTarget, home, exe string, remove bool) error {
	path := filepath.Join(home, t.file)
	root := map[string]any{}
	if raw, err := os.ReadFile(path); err == nil {
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &root); err != nil {
				return fmt.Errorf("%s is not valid JSON; leaving it alone", path)
			}
		}
		if err := backupOnce(path, raw); err != nil {
			return fmt.Errorf("writing backup: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	} else if remove {
		return nil // nothing registered
	}

	// Walk to the map that holds server entries, creating levels as needed.
	node := root
	for _, key := range t.keyPath {
		next, ok := node[key].(map[string]any)
		if !ok {
			if remove {
				return nil
			}
			next = map[string]any{}
			node[key] = next
		}
		node = next
	}
	if remove {
		delete(node, mcpServerName)
	} else {
		node[mcpServerName] = t.entry(exe)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	buf, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return writeAgentConfig(path, append(buf, '\n'))
}

func matchesAny(t agentTarget, names []string) bool {
	for _, n := range names {
		if n == strings.ToLower(t.Bin) || n == strings.ToLower(t.Name) {
			return true
		}
	}
	return false
}

func agentNames() []string {
	var out []string
	for _, t := range agentTargets() {
		out = append(out, t.Bin)
	}
	return out
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func printIntegrateHelp() {
	// Wrapped to the terminal like the rest: written for 80 columns, it was
	// cut mid-word on a narrower one.
	usage := [][2]string{
		{"reminal integrate", "set up every agent found on PATH, and your browser"},
		{"reminal integrate claude codex", "only these"},
		{"reminal integrate --dry-run", "show the plan, change nothing"},
		{"reminal integrate --remove", "undo"},
		{"reminal integrate -y", "skip the confirmation"},
		{"reminal integrate --check", "what is set up, without changing anything (--json for machines, -v for where each browser's file is)"},
	}
	var names []string
	for _, u := range usage {
		names = append(names, u[0])
	}
	o := newIntegrateOut(names...)
	o.para("", "", "reminal integrate — wire reminal into your coding agents", plain)
	fmt.Println()
	for _, u := range usage {
		o.row("", u[0], u[1], plain)
	}
	fmt.Println()
	o.para("", "", "Two things get installed, in each agent's own native format (an `mcp add` subcommand where one exists, a native extension for an agent that prefers one, otherwise a merge into its JSON config, backed up first):", plain)
	fmt.Println()
	o.para("  • ", "    ", "the reminal MCP server — so the agent can leave notes on your windows;", plain)
	o.para("  • ", "    ", "attention hooks — so the agent reports its live state (working / needs you / done) to `reminal list` and the Machines view. Agents without hook support fall back to reminal's screen-based detection automatically.", plain)
	fmt.Println()
	o.para("", "", "And your browser (Chrome, Chromium, Edge, Brave, Arc; macOS, Linux, Windows): agents in your reminal sessions may use it through reminal's extension, each session only once you allow it there. The browsers found on this computer are listed, and the last thing printed is how to load the extension, once, from ~/reminal-extension.", plain)
	fmt.Println()
	o.para("", "", "After a setup, each agent it set up is named with the command that starts it again on the same conversation: a running agent loads its tools only when it starts.", plain)
	fmt.Println()
	o.para("", "", "Where an agent asks before each tool call (Claude Code, Gemini CLI, Qwen Code), its settings also allow reminal's speak tool, and only that one, so an answer to you talking by voice is said without waiting on the screen.", plain)
}

// printIntegrationReport renders `--check`: one line per agent for a person,
// or the JSON the Machines view consumes.
func printIntegrationReport(o integrateOut, report []protocol.IntegrationStatus, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	const notOnPath = "— not on PATH"
	for _, st := range report {
		mark, what := "·", "not set up"
		switch {
		case !st.Known:
			what = "cannot tell (unknown config)"
		case st.Error != "":
			mark, what = "✗", st.Error
		case st.Integrated && st.Current:
			mark, what = "✓", "set up"
			if st.HooksWanted && !st.Hooks {
				what += ", attention hooks missing"
			}
			if st.SpeakWanted && !st.Speak {
				what += ", speak not allowed (re-run integrate)"
			}
		case st.Integrated:
			mark, what = "!", "set up for a different reminal (re-run integrate)"
		}
		if !st.Installed {
			what += " " + noBreak(notOnPath)
		}
		// The note is kept whole where the row is wrapped, and dimmed.
		o.row(mark, st.Name, what, func(ln string) string {
			if before, ok := strings.CutSuffix(ln, notOnPath); ok {
				return before + cDim(notOnPath)
			}
			return ln
		})
	}
	return nil
}

// resumeHint is the command that starts this agent again on its latest
// conversation, as a restore would (client.ResumeLatest): the restart hint
// shown after a setup.
func (t agentTarget) resumeHint() string { return client.ResumeLatest(t.Bin) }

// nothingButOurs says a hooks file holds nothing of the person's: its top
// keys only spec's extra ones and the hooks object, and every entry in that
// object reminal's (ourHookEntry).
func nothingButOurs(spec *hookSpec, root map[string]any) bool {
	if len(spec.key) != 1 { // a hooks object at the top, as dropEmpty's files have
		return false
	}
	for k := range root {
		if _, extra := spec.extra[k]; !extra && k != spec.key[0] {
			return false
		}
	}
	node, ok := root[spec.key[0]].(map[string]any)
	if _, there := root[spec.key[0]]; there && !ok {
		return false
	}
	for _, v := range node {
		list, ok := v.([]any)
		if !ok {
			return false
		}
		for _, item := range list {
			if m, ok := item.(map[string]any); !ok || !ourHookEntry(m) {
				return false
			}
		}
	}
	return true
}

// madeByReminal says reminal made the hooks file at path: no backup of it
// (backupOnce keeps one of a file that was there before reminal first wrote
// it), or one that is reminal's own (taken on a later run).
func madeByReminal(spec *hookSpec, path string) bool {
	raw, err := os.ReadFile(path + ".bak")
	if os.IsNotExist(err) {
		return true
	}
	bak := map[string]any{}
	if err != nil || json.Unmarshal(raw, &bak) != nil {
		return false
	}
	return nothingButOurs(spec, bak) && strings.Contains(string(raw), hookMarker)
}
