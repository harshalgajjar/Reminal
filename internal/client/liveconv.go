// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"reminal/internal/session"
)

// agentConv is the conversation the agent running as pid in this session is
// in: what the agent itself says about that process when it says, or what
// its hook last reported — whichever is newer.
//
// The hook alone was not enough. It reports only when a hook fires, so an
// agent that had not been sent anything since it started had no id at all,
// and a restart reopened the agent's list instead of its conversation.
func agentConv(prog string, pid int, sessionID string, sent []typedLine) string {
	conv, at := session.ReadConvAt(sessionID)
	// A report from before this agent started is an earlier agent's in that
	// terminal (opencode's, then codex in its place), never this one's.
	if start, ok := session.ProcStartTime(pid); ok && !at.IsZero() && at.Before(start.Add(-time.Second)) {
		conv = ""
	}
	if f, ok := liveConvs[prog]; ok && pid > 0 {
		p := liveProc{pid: pid, cwd: processCwd(pid), sent: sent}
		p.started, _ = session.ProcStartTime(pid)
		if live, liveAt := f(p); live != "" && liveConvRe.MatchString(live) && (conv == "" || !liveAt.Before(at)) {
			return live
		}
	}
	return conv
}

// processStarted is when this process began: a hot restart is a new one,
// the agents in its sessions older (ownConvNow).
var processStarted = time.Now()

// liveProc is an agent's running process as a reader of its conversation
// sees it: its pid, its working folder and when it started (each "" or zero
// when it cannot be read), and the lines sent in its session since it
// started (inputLine.sent).
type liveProc struct {
	pid     int
	cwd     string
	started time.Time
	sent    []typedLine
}

// since is when what this process said may have been written from: its
// first line sent (a clock's slack before), else its start.
func (p liveProc) since() time.Time {
	if len(p.sent) > 0 {
		return p.sent[0].at.Add(-saidBefore)
	}
	return p.started
}

// liveConvs: for each agent whose own files say which conversation one of
// its running processes is in, how to read it: the conversation's id and
// when that was last said, or "" when they do not say. Each agent's reader
// is in its own file (liveconv_<agent>.go), added here by its init. A
// reader names only that process's conversation, never "the latest" in its
// folder: several sessions of one agent in one folder each resume their own.
var liveConvs = map[string]func(p liveProc) (string, time.Time){}

// liveConvRe is what a conversation id read from an agent's own files may
// look like: it is typed into a shell on restore.
var liveConvRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{7,127}$`)

// claudeConfigDir is where Claude Code keeps its files: CLAUDE_CONFIG_DIR
// when set (here, or in the person's login shell: agentEnv), else ~/.claude
// ("" when there is no home to find).
func claudeConfigDir() string { return dirEnv("CLAUDE_CONFIG_DIR", ".claude") }

// sentSince is the lines sent in this session to its agent prog, process
// pid, started with args (agentLinesOf).
func (a *Agent) sentSince(pid int, prog string, args []string) []typedLine {
	start, _ := session.ProcStartTime(pid)
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	return agentLinesOf(&a.typing, start, prog, args)
}

// launchWithin is how long after an agent's start, as read, the line that
// started it may be seen sent: a process's start as read can be seconds
// before the Return that started it (gemini's, 2s, in a container).
const launchWithin = 10 * time.Second

// agentLinesOf is agentLines less the line that started the agent: the
// first, within launchWithin of its start, whose words are its command line
// (prog and what follows its program in args, or args from its program on).
func agentLinesOf(l *inputLine, start time.Time, prog string, args []string) []typedLine {
	lines := agentLines(l, start)
	launch := launchSums(prog, args)
	for i, s := range lines {
		if s.at.After(start.Add(launchWithin)) {
			break
		}
		if slices.Contains(launch, s.sum) {
			return slices.Delete(slices.Clone(lines), i, i+1)
		}
	}
	return lines
}

// launchSums are the hashes of the words an agent's command line is typed
// as: its name and its own flags, or its program's path and its flags.
func launchSums(prog string, args []string) [][32]byte {
	sums := [][32]byte{wordsSum(prog)}
	for i, a := range args {
		base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(filepath.Base(a), ".js"), ".mjs"), ".cjs")
		if base == prog {
			sums = append(sums, wordsSum(strings.Join(append([]string{prog}, args[i+1:]...), " ")), wordsSum(strings.Join(args[i:], " ")))
			break
		}
	}
	return sums
}

// agentLines is the lines of l sent to an agent that started at start: those
// a second or more after it. Its start is read in whole seconds, never later
// than it was, so the line that started it (typed at the shell a moment
// before) falls before that, and no line is sent to an agent in its first
// second, before it has drawn.
func agentLines(l *inputLine, start time.Time) []typedLine {
	return l.sentSince(start.Add(time.Second))
}

// ownConv is, for an agent read from its store, its conversation and
// whether there is nothing of it to resume, from what reminal itself knows:
// matched (its store holding the lines typed here); with nothing typed
// since it started (sent), the conversation it was started into by its id
// (convInArgs); once something was typed, a hook's report made since this
// agent started (hookAt,
// started: an earlier agent's in that terminal is not this one's) whose
// conversation is stored (hookThere: a start-up hook names one never
// written). Otherwise, started into none, nothing of what was typed here is
// stored (a start-up dialog answered, or nothing sent at all): noTurn, it
// starts afresh. "" and not noTurn: started into one by other words
// (--continue), its caller keeps what it had. sentKnown: sent counts every
// line since the agent started; not so for an agent older than the process
// serving its session (one that ran through a hot restart), whose earlier
// lines that process never saw.
func ownConv(prog string, args []string, matched, hook string, hookAt, started time.Time, sent int, hookThere, sentKnown bool) (conv string, noTurn bool) {
	resumed := convInArgs(prog, args)
	switch {
	case matched != "":
		return matched, false
	case !sentKnown && sent == 0:
		// What was typed before this process is not known: its hook's
		// stored conversation, or what the record had; never the id it was
		// launched with (it may have moved on) nor "never sent anything".
		if hook != "" && !hookAt.Before(started) && hookThere {
			return hook, false
		}
		return "", false
	case sent == 0 && resumed != "":
		return resumed, false
	case sent > 0 && hook != "" && !hookAt.Before(started) && hookThere:
		return hook, false
	case resumed == "" && !startedIntoConversation(prog, args):
		return "", true
	}
	return "", false
}

// convInArgs is the conversation an agent's command line starts it into by
// its id (codex resume <id>, --resume <id>, --session=<id>), or "".
func convInArgs(prog string, args []string) string {
	words := conversationWords[prog]
	for i, a := range args {
		for _, w := range words {
			switch {
			case a == w && i+1 < len(args) && session.ValidConv(args[i+1]) && liveConvRe.MatchString(args[i+1]):
				return args[i+1]
			case strings.HasPrefix(a, w+"="):
				if v := strings.TrimPrefix(a, w+"="); session.ValidConv(v) && liveConvRe.MatchString(v) {
					return v
				}
			}
		}
	}
	return ""
}

// ownConvNow is ownConv for the agent prog in front of this session (pid,
// started with args, sent the lines sent): whether it is one read from its
// store (convStores), and if so its conversation and whether it was never
// sent anything; typed and not stored yet, the conversation this session's
// record named for that same agent.
func (a *Agent) ownConvNow(prog string, args []string, pid int, sent []typedLine) (conv string, noTurn, ok bool) {
	f := liveConvs[prog]
	if convStores[prog] == nil || f == nil {
		return "", false, false
	}
	p := liveProc{pid: pid, cwd: processCwd(pid), sent: sent}
	p.started, _ = session.ProcStartTime(pid)
	matched, _ := f(p)
	hook, hookAt := session.ReadConvAt(a.sessionID)
	// Started before this process served the session (whole seconds, read
	// no later than it was): typed into before it could see.
	sentKnown := p.started.IsZero() || !p.started.Add(time.Second).Before(processStarted)
	conv, noTurn = ownConv(prog, args, matched, hook, hookAt, p.started, len(sent), hook != "" && hookStored(prog, hook, p.cwd, p.started), sentKnown)
	if conv == "" && !noTurn {
		if prev, err := session.PeekRestore(a.sessionID); err == nil && prev.Fg == prog && session.ValidConv(prev.Conv) {
			conv = prev.Conv
		}
	}
	return conv, noTurn, true
}

// hookStored says agent prog's store holds conversation conv, in folder
// cwd, with something the person said in it: a conversation its agent wrote
// with nothing of theirs (Gemini CLI writes a session file's header at its
// start) is none to resume. Read back a month before started, so a
// conversation the agent went back into (/resume) is found.
//
// It is asked every few seconds for as long as the agent runs
// (saveRestore), so it costs next to nothing: a conversation with the
// person's words in it always will have, so that is remembered and not read
// again; and an agent whose store finds a conversation by its id
// (convSaid) has that one read, only to the person's first words, not every
// conversation of the folder (8 GB of them kept every idle session busy).
func hookStored(prog, conv, cwd string, started time.Time) bool {
	key := prog + "\x00" + cwd + "\x00" + conv
	if _, ok := convHasSaid.Load(key); ok {
		return true
	}
	if f := convSaid[prog]; f != nil {
		said, _ := f(cwd, conv)
		if said {
			convHasSaid.Store(key, true)
		}
		return said
	}
	read := convStores[prog]
	if read == nil {
		there, known := convThere(prog, conv, cwd)
		return there || !known
	}
	// A store read whole (through the agent's own commands: opencode, kilo)
	// is read for one conversation not yet spoken in at most once in
	// askEvery, as it is to find one by what was typed.
	now := askedNow()
	if at, ok := convNotSaidAt.Load(key); ok && now.Sub(at.(time.Time)) < askEvery {
		return false
	}
	for _, c := range read(cwd, started.Add(-30*24*time.Hour)) {
		if c.ID == conv && len(c.Said) > 0 {
			convHasSaid.Store(key, true)
			convNotSaidAt.Delete(key)
			return true
		}
	}
	convNotSaidAt.Store(key, now)
	return false
}

// convHasSaid is the conversations (agent, folder and id, as hookStored
// keys them) read with something the person said in them; convNotSaidAt,
// when a store read whole last found one with nothing said.
var convHasSaid, convNotSaidAt sync.Map
