// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"slices"

	"reminal/internal/session"
)

// How each agent's conversation is known. Most agents' own store says it,
// matched with the lines sent in the session (liveConvs). These are known
// another way, or not exactly at all, each with how or why.

// convByHook: agents whose own hook or extension names the conversation at
// their start and at every switch: the session's last report is its
// conversation. None now: Gemini CLI and pi, once here, are read from their
// stores (liveConvs); their hooks' reports still count when newer (agentConv).
var convByHook = map[string]string{}

// agentsNotExact: agents nothing says the conversation of exactly yet, and
// why. Restored with several in one folder, they open their own list; a wake
// nobody is there to pick for is refused them (exactConv).
var agentsNotExact = map[string]string{
	"agy": "its hooks report the conversation on each turn, and its folder record (last_conversations.json) holds one id per folder, the latest; it keeps each conversation's transcript at ~/.gemini/antigravity-cli/brain/<id>/.system_generated/transcript_full.jsonl, but no document says which of its records are the person's words, or when",
	"amp": "its threads are kept by its service: `amp threads list --json` and `amp threads export <id>` read them only signed in and online, and nothing on this computer names the thread a process is in; it has no hooks",
}

// The reasons exactConv gives, each a clause that completes "reminal can’t
// be sure which conversation is its own (…)", in the UX Designer's words
// (ux-sleep-words); %s is the program's name as people know it (agentName).
const (
	whyNoResumeByID = "%s can’t reopen a past conversation"
	whyNotSaid      = "%s doesn’t say which conversation it’s using"
	whyNoMatch      = "none of its saved conversations has what was typed here"
	whyNotHere      = "its conversation is no longer on this computer"
	whyShared       = "another session uses the same conversation"
	// whyPicked: reopened from its own list (a bare codex resume), nothing
	// typed since: which conversation is its own is said by the next line
	// typed in it. In the UX Designer's words (ux-sleep-words).
	whyPicked = "%s was reopened from its conversation list, and nothing has been typed in it since"
)

// agentNames are the programs' names as people know them, for what is said
// to a person; another program is said by its command.
var agentNames = map[string]string{
	"claude": "Claude Code", "codex": "Codex", "gemini": "Gemini CLI", "qwen": "Qwen Code", "opencode": "opencode",
	"kilo": "Kilo Code", "pi": "pi", "agy": "Antigravity", "amp": "Amp", "copilot": "Copilot",
	"cursor-agent": "Cursor", "grok": "Cursor", "agent-host": "Cursor", "crush": "Crush", "goose": "goose",
}

// agentName is prog as people know it.
func agentName(prog string) string {
	if n := agentNames[prog]; n != "" {
		return n
	}
	return prog
}

// exactConv is the conversation the agent prog, running as pid in session
// sessionID (in folder cwd, started with args), is in, known exactly: what a
// wake with nobody there to pick a conversation needs. Exact is the agent's
// own word for it: its store holding the lines sent here (sent, liveConvs)
// or its hook at every start and switch (convByHook); with nothing sent
// since it started, the conversation it was started into (recConv, named by
// its args). It is on this computer, and named by no other session's record
// (peers). Nothing sent and no conversation is no failure: "" and "" (there
// is nothing to resume; it starts afresh). Otherwise "" and why not.
func exactConv(prog string, pid int, sessionID, cwd string, args []string, recConv string, sent []typedLine, peers []session.Restore) (conv, why string) {
	rs, ok := resumers[prog]
	if !ok || rs.byID == nil {
		return "", fmt.Sprintf(whyNoResumeByID, agentName(prog))
	}
	if _, no := agentsNotExact[prog]; no {
		return "", fmt.Sprintf(whyNotSaid, agentName(prog))
	}
	switch {
	case liveConvs[prog] != nil:
		p := liveProc{pid: pid, cwd: cwd, sent: sent}
		p.started, _ = session.ProcStartTime(pid)
		if p.cwd == "" {
			p.cwd = processCwd(pid)
		}
		conv, _ = liveConvs[prog](p)
	case convByHook[prog] != "":
		conv, _ = session.ReadConvAt(sessionID)
	}
	if conv == "" && len(sent) == 0 && session.ValidConv(recConv) && slices.Contains(args, recConv) {
		conv = recConv // resumed by its id, nothing said since
	}
	switch {
	case conv == "" && !startedIntoConversation(prog, args):
		return "", "" // never sent anything, or nothing typed here stored (a start-up dialog answered): nothing to resume
	case conv == "" && len(sent) == 0:
		return "", fmt.Sprintf(whyPicked, agentName(prog))
	case !session.ValidConv(conv) || !liveConvRe.MatchString(conv):
		return "", whyNoMatch
	}
	if there, known := convThere(prog, conv, cwd); known && !there {
		return "", whyNotHere
	}
	for _, p := range peers {
		if p.ID != sessionID && p.Conv == conv {
			return "", whyShared
		}
	}
	return conv, ""
}

// ExactConv is the conversation this session's agent is in, known exactly
// (exactConv), for a sleep it is to be woken from with nobody there to pick
// one: "" and why not, or "" and "" for no agent or nothing to resume.
func (a *Agent) ExactConv() (conv, why string) {
	prog, args, pid, _ := restoreForeground(a.term)
	if _, ok := resumers[prog]; !ok {
		return "", ""
	}
	a.metaMu.Lock()
	cwd := a.cwd
	a.metaMu.Unlock()
	if c := processCwd(pid); c != "" {
		cwd = c
	}
	var recConv string
	if r, err := session.PeekRestore(a.sessionID); err == nil {
		recConv = r.Conv
	}
	peers, _ := session.ReadRestores()
	return exactConv(prog, pid, a.sessionID, cwd, args, recConv, a.sentSince(pid, prog, args), peers)
}

// ExactConvOf is whether r, a sleeping session's record, names its
// agent's conversation exactly enough to wake it with nobody there: the
// one its session said (r.Conv, saved by exactConv's readers while it ran),
// resumed by its id, still on this computer, named by no other record. ""
// and why not; "" and "" for nothing to resume.
func ExactConvOf(r session.Restore) (conv, why string) {
	if r.Fg == "" {
		return "", ""
	}
	rs, ok := resumers[r.Fg]
	switch {
	case !ok || rs.byID == nil:
		return "", fmt.Sprintf(whyNoResumeByID, agentName(r.Fg))
	case agentsNotExact[r.Fg] != "":
		return "", fmt.Sprintf(whyNotSaid, agentName(r.Fg))
	case r.NoTurn && r.Conv == "":
		return "", ""
	case !session.ValidConv(r.Conv) && startedIntoConversation(r.Fg, r.FgArgs) && convInArgs(r.Fg, r.FgArgs) == "":
		return "", fmt.Sprintf(whyPicked, agentName(r.Fg))
	case !session.ValidConv(r.Conv):
		return "", whyNoMatch
	}
	if there, known := convThere(r.Fg, r.Conv, r.Cwd); known && !there {
		return "", whyNotHere
	}
	peers, _ := session.ReadRestores()
	for _, p := range peers {
		if p.ID != r.ID && p.Conv == r.Conv {
			return "", whyShared
		}
	}
	return r.Conv, ""
}
