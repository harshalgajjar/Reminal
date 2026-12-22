// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"reminal/internal/atrest"
	"reminal/internal/config"
	"reminal/internal/session"
)

// Logical restore: a session that was running when its machine went down
// comes back as itself — the same id and PIN, so every link and every
// viewer's recents still work — with its scrollback, a new shell where the
// old one was, and the coding agent it was running started again on the
// same conversation. The processes are new; what a person was doing is not
// lost. Works on every OS: it needs nothing from the kernel.
//
// While a session runs, its agent keeps a session.Restore record and a copy
// of its scrollback up to date (restoreSaveEvery). The record survives the
// process — a shutdown, a crash, a reboot — and goes only when the session
// is ended on purpose. `reminal restore` (or the daemon, at login) starts a
// headless agent with REMINAL_RESTORE=<id>, which takes the record over.

const (
	restoreSaveEvery = 15 * time.Second
	// restoreSettle is how long a restored session's record keeps saying
	// which agent it had, while the sessions around it are restored.
	restoreSettle = 2 * time.Minute
	envRestore    = "REMINAL_RESTORE"
	// agentTypedFresh is how long an agent typed at the shell's prompt is
	// named in the record before it is seen in front (saveRestore): long
	// enough for any agent to show, short enough that one that never does
	// (not installed) is soon a plain shell again.
	agentTypedFresh = 20 * time.Second
)

// processCwd is one process's own working directory.
func processCwd(pid int) string {
	if pid <= 0 {
		return ""
	}
	if runtime.GOOS == "windows" {
		return processCwdWindows(pid)
	}
	return shellCwd(pid)
}

// restoreBanner marks, in the scrollback, where the old session ends and
// the restored one begins: why it came back, woken from sleep or after its
// machine restarted.
func restoreBanner(woke bool) string {
	why := "restored this session after its machine restarted"
	if woke {
		why = "woke this session from sleep"
	}
	return "\x1b[2m── reminal " + why + " ──\x1b[0m"
}

// saveRestore writes this session's restore record, and its scrollback when
// there is new output, now: what waits for a save (sleep, the restore-save
// control) reads a SavedAt from it. A failure costs only freshness.
func (a *Agent) saveRestore() { a.saveRestoreIf(true) }

// saveRestoreTick is restoreLoop's save, every restoreSaveEvery: the record
// is written only when what a restore brings back changed (restoreSum), the
// file is not the one this process last wrote, or restoreForceEvery passed.
// A quiet session's record was otherwise sealed, written, synced and read
// back every 15 s for nothing but its SavedAt.
func (a *Agent) saveRestoreTick() { a.saveRestoreIf(false) }

// restoreForceEvery is the longest a timed save leaves an unchanged record
// (its SavedAt, "last seen" in `reminal restore`) unwritten.
const restoreForceEvery = 10 * time.Minute

// restoreSum is what a restore record holds apart from when it was saved.
func restoreSum(r session.Restore) [sha256.Size]byte {
	r.SavedAt = time.Time{}
	b, err := json.Marshal(r)
	if err != nil {
		return [sha256.Size]byte{} // never equal to a written one: written
	}
	return sha256.Sum256(b)
}

// restoreFileStamp is the record file as stat says, to tell it was written
// or removed by something other than this process since its last save.
type restoreFileStamp struct {
	size int64
	mod  time.Time
}

func restoreRecordStamp(id string) (restoreFileStamp, bool) {
	p, err := session.RestoreRecordPath(id)
	if err != nil {
		return restoreFileStamp{}, false
	}
	st, err := os.Stat(p)
	if err != nil {
		return restoreFileStamp{}, false
	}
	return restoreFileStamp{st.Size(), st.ModTime()}, true
}

// restoreUnchanged says a timed save of r can be left out. Under restoreMu.
func (a *Agent) restoreUnchanged(r session.Restore, now time.Time) bool {
	if a.restoreWrittenAt.IsZero() || now.Sub(a.restoreWrittenAt) >= restoreForceEvery {
		return false
	}
	if restoreSum(r) != a.restoreWrittenSum {
		return false
	}
	st, ok := restoreRecordStamp(r.ID)
	return ok && st == a.restoreWrittenStamp
}

func (a *Agent) saveRestoreIf(force bool) {
	if a == nil || a.term == nil || a.paused.Load() || a.sessionID == "" {
		return
	}
	a.restoreMu.Lock()
	defer a.restoreMu.Unlock()
	if a.restoreSettled {
		return // ended: a save started on the way out must not bring it back
	}
	a.metaMu.Lock()
	name, cwd := a.name, a.cwd
	a.metaMu.Unlock()
	r := session.Restore{
		ID: a.sessionID, PIN: a.pin, PinHash: a.pinHash, Token: a.token,
		Name: name, Cwd: cwd, Headless: a.headless, SavedAt: time.Now(),
	}
	prog, args, pid, atPrompt := restoreForeground(a.term)
	ownTurn := false // its NoTurn said by ownConvNow
	if _, ok := resumers[prog]; ok {
		r.Fg, r.FgArgs = prog, args
		sent := a.sentSince(pid, prog, args)
		r.Conv = agentConv(prog, pid, a.sessionID, sent)
		// An agent read from its store: its conversation, and whether it
		// was never sent anything, from what was typed here and how it was
		// started (ownConv), not from marks another agent may have left.
		if conv, noTurn, ok := a.ownConvNow(prog, args, pid, sent); ok {
			r.Conv, r.NoTurn, ownTurn = conv, noTurn, true
		}
		// Resumed where the agent itself runs: an agent keys its
		// conversations by folder, and the session's own cwd is a guess —
		// on Windows, from its youngest helper process (cursor-agent's
		// worker sits in the home folder).
		if c := processCwd(pid); c != "" {
			r.Cwd = c
		}
	}
	now := time.Now()
	if r.Fg != "" {
		a.restoreAgentSeen = true // it is running again; the restore is over
		a.agentLastSeen = now
	}
	sinceAgent := time.Duration(1<<63 - 1)
	if !a.agentLastSeen.IsZero() {
		sinceAgent = now.Sub(a.agentLastSeen)
	}
	// A person typing the agent's quit: what says it was quit, and not
	// stopped by something else.
	a.metaMu.Lock()
	typed := typedToQuit(a.lastInput, a.agentLastSeen, a.agentGoneAt, a.startedAt)
	a.metaMu.Unlock()
	if r.Fg != "" {
		if !ownTurn {
			r.NoTurn = !a.turnSeenIn(r)
		}
	}
	if r.Fg == "" && holdPreviousAgent(a.restoring, a.restoreAgentSeen, atPrompt, typed, time.Since(a.startedAt), sinceAgent) {
		if prev, err := session.PeekRestore(a.sessionID); err == nil {
			r.Fg, r.FgArgs, r.Conv, r.NoTurn = prev.Fg, prev.FgArgs, prev.Conv, prev.NoTurn
		}
	}
	// An agent typed at the shell's prompt a moment ago, not yet seen in
	// front (it is seen on its first output): named as the one in front, a
	// fresh one (sent nothing yet: started afresh, never resumed). Killed
	// before it was seen, it was taken for a plain shell and left. Once it is
	// seen, it is read from the process as before; one that never shows (not
	// on this computer) stops counting after agentTypedFresh.
	if r.Fg == "" {
		a.metaMu.Lock()
		t := a.justTyped
		a.metaMu.Unlock()
		if t.prog != "" && now.Sub(t.at) < agentTypedFresh && t.at.After(a.agentLastSeen) {
			r.Fg, r.FgArgs, r.NoTurn = t.prog, t.args, true
		}
	}
	r.ConvSince = a.convSince(r.Conv, now)
	// What the record said before this save, for restore/events.log: kept
	// from this process's last save, read once at its first. Looked at,
	// never quarantined (PeekRestore): a record that will not open must not
	// take the session's .conv and scrollback away with it.
	prevFg, prevConv := a.savedFg, a.savedConv
	first := !a.savedFgKnown
	who := fmt.Sprintf("reminal %s (pid %d)", a.version, os.Getpid())
	if first {
		prev, err := session.PeekRestore(a.sessionID)
		switch {
		case err == nil:
			prevFg, prevConv = prev.Fg, prev.Conv
		case !errors.Is(err, os.ErrNotExist):
			session.LogRestore(a.sessionID, "first save by %s: the previous record is unreadable: %v", who, err)
		}
	}
	if first && a.resumed {
		// A restore or a hot restart taking the record over: the handoff a
		// record is most likely written over in.
		how := "a hot restart"
		if a.restoring {
			how = "a restore"
		}
		session.LogRestore(a.sessionID, "first save after %s, by %s: names %q (conv %q); the record named %q (conv %q)",
			how, who, r.Fg, r.Conv, prevFg, prevConv)
	}
	if r.Fg == "" && prevFg != "" {
		// About to forget an agent the record named: why, for the day a
		// session comes back without one (a restore types nothing for it).
		seen := "never in this process"
		if !a.agentLastSeen.IsZero() {
			seen = sinceAgent.Round(time.Second).String() + " ago"
		}
		session.LogRestore(a.sessionID, "record no longer names %s (conv %q), saved by %s: in front %q (pid %d), at its prompt %v, typed since %v, agent last seen %s, restoring %v (agent seen %v), up %s",
			prevFg, prevConv, who, prog, pid, atPrompt, typed, seen, a.restoring, a.restoreAgentSeen, time.Since(a.startedAt).Round(time.Second))
	}
	if force || !a.restoreUnchanged(r, now) {
		if err := session.WriteRestore(r); err != nil {
			if errors.Is(err, atrest.ErrCurrentKeyMissing) && !a.saveStalled {
				a.saveStalled = true
				agentNotify("  reminal: this session is not being saved — the key its saved details are protected with is missing; run `reminal doctor --repair-key`\n")
			}
			return // the keystore will not give the key up yet: try next tick
		}
		a.restoreWrittenSum, a.restoreWrittenAt = restoreSum(r), now
		a.restoreWrittenStamp, _ = restoreRecordStamp(r.ID)
	}
	a.saveStalled = false
	a.savedFg, a.savedConv, a.savedFgKnown = r.Fg, r.Conv, true
	if seq := a.buf.LatestSeq(); seq != a.restoreSeq {
		if p, err := session.RestoreScrollbackPath(a.sessionID); err == nil {
			id := a.sessionID
			if err := a.writeScrollbackDumpTo(p, func(b []byte) ([]byte, error) {
				return session.SealScrollback(id, b)
			}); err == nil {
				a.restoreSeq = seq
			}
		}
	} else {
		a.renewScreen()
	}
}

// renewScreen makes the session's copy of its screen a fresh terminal,
// holding the same, once a save finds no output since the last dump
// (restoreSaveEvery or more of quiet) and its terminal has grown
// (sessionScreen.Renew): the memory a burst of output and the dumps' reads
// of it took is given back. The renew's own garbage (its copy of the whole
// terminal, formatted) is handed back too, on a goroutine of its own.
//
// Not under screenMu: output goes on while it is made (sessionScreen.Renew
// holds its terminal only briefly, and takes the new one only if nothing was
// written meanwhile), and nothing it shows changes when it is taken.
func (a *Agent) renewScreen() {
	a.screenMu.Lock()
	scr := a.screen
	a.screenMu.Unlock()
	if scr != nil && scr.Renew() {
		go freeOSMemory()
	}
}

// turnSeenIn says whether the agent in front (r.Fg, its conversation r.Conv)
// is in a conversation that was written: it was started into one (its own
// resume or continue words: claude --continue picks up the latest here,
// someone's that ran turns), one of its turns began since it came to the
// front — its hook said so (TurnAt), or its state turned working
// (attnTurnAt) — or this session's record already said its conversation had
// one (the same agent and conversation: a resumed one ran its turns in an
// earlier run). Not known to be, it is started afresh on restore, never
// resumed (NoTurn).
func (a *Agent) turnSeenIn(r session.Restore) bool {
	if startedIntoConversation(r.Fg, r.FgArgs) {
		return true
	}
	// Its hook's word, by conversation: a turn ran in it, or the agent
	// went back into it (/resume picks an old one with nothing sent yet:
	// written all the same).
	if r.Conv != "" && session.ConvWritten(a.sessionID, r.Conv) {
		return true
	}
	// Not on disk where its agent keeps them: no turn ran in it, whatever
	// the screen showed (an agent's start can read as working) or an earlier
	// record said (that same reading, carried from save to save).
	if convNotWritten(r.Fg, r.Conv) {
		return false
	}
	if prev, err := session.PeekRestore(a.sessionID); err == nil && prev.Fg == r.Fg && prev.Conv == r.Conv && !prev.NoTurn {
		return true
	}
	a.metaMu.Lock()
	since, turn := a.attnFGAt, a.attnTurnAt
	a.metaMu.Unlock()
	// A turn begun since it came to the front, by its state or its hook. A
	// hook that names its conversation says from when: a turn begun before
	// it was named ran in another (before a /clear), and one after it, in
	// it — though the hook that said so named none (Cursor CLI's start hook
	// names the chat, and nothing else may: its chats came back new after
	// every restart). A conversation other than the one named is not told.
	if hookConv, namedAt := session.ReadConvAt(a.sessionID); hookConv != "" {
		if hookConv != r.Conv {
			return false
		}
		if namedAt.After(since) {
			since = namedAt
		}
	}
	if !turn.IsZero() && !turn.Before(since) {
		return true
	}
	hs := session.ReadHookStateAnyAge(a.sessionID)
	return hs != nil && !hs.TurnAt.IsZero() && !hs.TurnAt.Before(since)
}

// conversationWords are, by agent, what on its command line starts it into a
// conversation it already has — one written, as only one with a turn is.
// The Cursor CLI's Grok Build (cursor-grok-switch) runs the same CLI as the old
// cursor-agent, under the binary name grok or agent-host (or still cursor-agent, the
// self-switched symlink). Its resume grammar is unchanged (-r/--resume [id|title],
// -c/--continue), with new subcommands (grok 2.0.15 help), so cursor-agent, grok and
// agent-host share these. Its sessions stay in ~/.cursor (chats/), not ~/.grok, so
// the launch shape and hooks are the same. Read from a real grok 2.0.15.
var cursorResumeWords = []string{"--resume", "-r", "--continue", "-c", "resume"}

var cursorResumer = resumer{
	byID:   func(b string, f []string, c string) []string { return plainFlags(b, f, "--resume", c) },
	latest: func(b string, f []string) []string { return plainFlags(b, f, "--continue") },
	pick:   func(b string, f []string) []string { return plainFlags(b, f, "--resume") },
}

var cursorArgRules = argRules{oneShot: []string{"-p", "--print"},
	oneShotSub: []string{"login", "logout", "status", "whoami", "mcp", "update", "upgrade", "ls", "create-chat",
		"install-shell-integration", "uninstall-shell-integration",
		// Grok Build's own (grok 2.0.15 help):
		"bedrock", "du", "export", "memory", "persist", "sessions", "trace", "usage"},
	drop: []string{"--resume", "-r", "--continue", "-c"}}

var conversationWords = map[string][]string{
	"claude":       {"--resume", "-r", "--continue", "-c", "--from-pr", "--teleport"},
	"codex":        {"resume"},
	"cursor-agent": cursorResumeWords,
	"grok":         cursorResumeWords,
	"agent-host":   cursorResumeWords,
	"gemini":       {"--resume", "-r"},
	"qwen":         {"--resume", "-r", "--continue", "-c"},
	"opencode":     {"--continue", "-c", "--session", "-s"},
	"pi":           {"--continue", "-c", "--resume", "-r", "--session"},
	"agy":          {"--continue", "-c", "--conversation", "-r"},
	"amp":          {"continue"},
	"copilot":      {"--resume", "-r", "--continue", "--session-id", "--connect"},
	"kilo":         {"--continue", "-c", "--session", "-s"},
}

// startedIntoConversation says whether an agent's command line (args, its
// program first, perhaps behind an interpreter) starts it into one of its
// conversations rather than a new one.
func startedIntoConversation(prog string, args []string) bool {
	words := conversationWords[prog]
	for _, a := range args {
		if a == "--" {
			return false // what follows is a prompt
		}
		for _, w := range words {
			if a == w || strings.HasPrefix(a, w+"=") {
				return true
			}
		}
	}
	return false
}

// holdPreviousAgent reports whether a record with nothing recognised in the
// foreground should go on naming the agent it had.
//
// Something else in front for a moment — a pager the agent opened — is not the
// agent ending, so the record holds. The shell's own prompt IS the agent
// ending, with one exception: just after a restore the prompt is there only
// because the agent has not been started again yet, and sessions restored
// after this one read this record to decide whether they shared its folder
// (see resumePlan).
//
// That exception used to last the whole settle window regardless, so quitting
// the agent within two minutes of a restore left the record still naming it
// and the next restart brought it back from the dead. Once the agent has
// actually been seen running, the exception has served its purpose: a prompt
// after that is a person quitting, and must be recorded as one.
//
// A prompt within agentGoneGrace of the agent last being seen is held too.
// As a machine shuts down, the agent often quits a moment before reminal
// does; a save in that moment saw only the prompt, and the record forgot the
// agent the restart was meant to bring back.
//
// And past that, a prompt with nobody having typed since the agent was last
// seen (typed false) is held for as long as that lasts: an agent is quit by a
// person — /exit, ^C, ^D, then the shell — and one that left with nobody
// typing was stopped by something else, most often a machine going down,
// which may take minutes to reach reminal after it reached the agent. Timed
// alone, the grace ran out first: a restart brought 18 sessions back with a
// bare prompt, their records having forgotten claude. A person
// who quits it is recorded as such at the first save after the grace.
func holdPreviousAgent(restoring, agentSeen, atPrompt, typed bool, since, sinceAgent time.Duration) bool {
	if !atPrompt || sinceAgent < agentGoneGrace || !typed {
		return true
	}
	return restoring && !agentSeen && since < restoreSettle
}

// typedToQuit says a person typed the agent's quit: keys from just before it
// left (quitKeysBefore) or anything after. The keys that quit it — /exit and
// Return, a last ^C or ^D — come a moment before it goes, and a save can land
// between them and its exit, still seeing it running: judged against that
// sighting alone, the quit read as nobody typing and the record kept the
// agent for good. gone is when the attention probe saw it leave (to within
// a fraction of a second); without that, its last sighting stands in. Never
// seen in this run: anything typed since the session started.
func typedToQuit(input, seen, gone, started time.Time) bool {
	if input.IsZero() {
		return false
	}
	ref := seen
	if gone.After(seen) {
		ref = gone
	}
	if ref.IsZero() {
		return input.After(started)
	}
	return input.After(ref.Add(-quitKeysBefore))
}

// quitKeysBefore is how long before an agent leaves the keys that quit it
// may come.
const quitKeysBefore = 3 * time.Second

// agentGoneGrace is how long a prompt goes on naming the agent that just
// left it (see holdPreviousAgent): two saves.
const agentGoneGrace = 2 * restoreSaveEvery

// convSince is since when this session has had conv: kept while it stays
// the same, carried over from the record a restore started from, reset when
// it changes.
func (a *Agent) convSince(conv string, now time.Time) time.Time {
	if conv == "" {
		a.restoreConv, a.restoreConvSince = "", time.Time{}
		return time.Time{}
	}
	if conv != a.restoreConv {
		since := now
		if prev, err := session.PeekRestore(a.sessionID); err == nil && prev.Conv == conv && !prev.ConvSince.IsZero() {
			since = prev.ConvSince
		}
		a.restoreConv, a.restoreConvSince = conv, since
	}
	return a.restoreConvSince
}

// isResumer says prog (as the foreground reads it, a login shell's leading
// "-" and all) is an agent a restore starts again.
func isResumer(prog string) bool {
	_, ok := resumers[strings.TrimPrefix(prog, "-")]
	return ok
}

// saveRestoreIfNoConv saves the restore record when it names no
// conversation yet: an agent just started, which its first hook says.
// Written only when that changed what it holds (saveRestoreTick): every
// hook of an agent whose conversation is not read says so again.
func (a *Agent) saveRestoreIfNoConv() {
	if a == nil {
		return
	}
	a.restoreMu.Lock()
	none := a.restoreConv == ""
	a.restoreMu.Unlock()
	if none {
		a.saveRestoreTick()
	}
}

func (a *Agent) restoreLoop(stop <-chan struct{}) {
	t := time.NewTicker(restoreSaveEvery)
	defer t.Stop()
	a.saveRestoreTick()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			a.saveRestoreTick()
		}
	}
}

// settleRestore decides, as the session ends, whether it may come back. A
// session ended on purpose — its shell exited by itself — is forgotten; one
// ended by a signal (the machine shutting down, a crash) is kept. `reminal
// kill` and `reminal stop` forget it themselves.
func (a *Agent) settleRestore() {
	// No save from here on (saveRestore): one under way finishes first.
	a.restoreMu.Lock()
	a.restoreSettled = true
	a.restoreMu.Unlock()
	closed := a.tabClosed()
	if a.stopSignal.Load() {
		return
	}
	if !closed {
		if a.hungUp.Load() {
			return // its terminal app quit, or the machine is going down
		}
		// One asked to end (reminal kill, Ctrl-]) is ended on purpose, and
		// its shell is still running here (its terminal is closed after):
		// asking how that shell ended only held the exit for the two
		// seconds the answer is waited for.
		if a.term != nil && !a.quitAsked() && a.term.EndedBySignal() {
			return
		}
	}
	// Another agent serving this id (its record still there after this one
	// cleared only its own) keeps the session coming back.
	if session.ActiveState(a.sessionID) != session.Gone {
		return
	}
	_ = session.ClearRestore(a.sessionID)
}

// tabClosed reports whether the session ended because its terminal was
// closed on purpose: it was hung up, and what held its terminal is still
// running a moment later. A terminal app quitting, or a machine shutting down
// (whose apps quit before their processes are told to stop), takes the host
// with it, and that session is kept to come back. A host that cannot be told
// keeps it too, as before.
func (a *Agent) tabClosed() bool {
	if !a.hungUp.Load() || a.termHost == (termHost{}) {
		return false
	}
	deadline := time.Now().Add(tabClosedWait)
	for time.Now().Before(deadline) {
		if !a.termHost.alive() || a.stopSignal.Load() {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
	return a.termHost.alive() && !a.stopSignal.Load()
}

// tabClosedWait is how long a hung-up session watches its terminal's host
// before taking the hang-up for a tab closed: long enough for a quitting app
// (an editor, a busy machine) to be gone, or a shutdown's SIGTERM to arrive.
// Not measured: the two mistakes are not alike. Taking a slow quit for a
// closed tab forgets a session a restart should bring back; taking a closed
// tab for a quit only keeps it, as before this check. So it waits generously,
// and the cost is a process with no terminal, its shell already gone,
// lingering that long. While it waits, nothing can reach the session by its
// id: its record is cleared and its attach socket closed, and it still holds
// the id live, so nothing restores it (restoreguard.go).
const tabClosedWait = 10 * time.Second

// ---- the command that picks the agent up again ------------------------------

type resumer struct {
	byID   func(bin string, flags []string, conv string) []string
	latest func(bin string, flags []string) []string
	// pick opens the agent's own list of conversations to choose from —
	// what is typed when "latest" could be another session's.
	pick func(bin string, flags []string) []string
	// how says, to a person, how to find a conversation again by hand, for
	// an agent with no list to open.
	how string
	// store is where it keeps its conversations (convstore.go): known for an
	// agent that sleeps, which wakes on exactly its own.
	store convStore
}

func plainFlags(bin string, flags []string, tail ...string) []string {
	return append(append([]string{bin}, flags...), tail...)
}

// resumers: how each coding agent is told to pick a conversation up again —
// by the id its hook reported when there is one, else its latest in this
// directory. The flags it was started with (a model, a permission mode)
// are kept; a prompt given on the command line is not, or it would be sent
// again.
var resumers = map[string]resumer{
	"claude": {
		byID:   func(b string, f []string, c string) []string { return plainFlags(b, f, "--resume", c) },
		latest: func(b string, f []string) []string { return plainFlags(b, f, "--continue") },
		pick:   func(b string, f []string) []string { return plainFlags(b, f, "--resume") },
		store:  convStore{file: claudeConvFile},
	},
	"codex": {
		byID:   func(b string, f []string, c string) []string { return append(append([]string{b, "resume"}, f...), c) },
		latest: func(b string, f []string) []string { return append(append([]string{b, "resume"}, f...), "--last") },
		pick:   func(b string, f []string) []string { return append([]string{b, "resume"}, f...) },
		store:  convStore{file: codexConvFile},
	},
	"cursor-agent": cursorResumer,
	"grok":         cursorResumer,
	"agent-host":   cursorResumer,
	"gemini": {
		// Gemini CLI 0.74: --resume takes "latest", an index, or a session id.
		byID:   func(b string, f []string, c string) []string { return plainFlags(b, f, "--resume", c) },
		latest: func(b string, f []string) []string { return plainFlags(b, f, "--resume", "latest") },
		how:    "gemini --list-sessions, then gemini --resume <number>",
		store:  convStore{file: geminiConvFile},
	},
	"qwen": {
		byID:   func(b string, f []string, c string) []string { return plainFlags(b, f, "--resume", c) },
		latest: func(b string, f []string) []string { return plainFlags(b, f, "--continue") },
		pick:   func(b string, f []string) []string { return plainFlags(b, f, "--resume") },
		store:  convStore{file: qwenConvFile},
	},
	"opencode": {
		byID:   func(b string, f []string, c string) []string { return plainFlags(b, f, "--session", c) },
		latest: func(b string, f []string) []string { return plainFlags(b, f, "--continue") },
		how:    "opencode session list, then opencode --session <id>",
		store:  convStore{has: sessionListHas("opencode")},
	},
	"pi": {
		byID:   func(b string, f []string, c string) []string { return plainFlags(b, f, "--session", c) },
		latest: func(b string, f []string) []string { return plainFlags(b, f, "--continue") },
		pick:   func(b string, f []string) []string { return plainFlags(b, f, "--resume") },
		store:  convStore{file: piConvFile},
	},
	// Antigravity CLI: --conversation <id> (or -r <id>) resumes that one,
	// --continue the folder's latest (antigravity.google/docs/cli/reference).
	"agy": {
		byID:   func(b string, f []string, c string) []string { return plainFlags(b, f, "--conversation", c) },
		latest: func(b string, f []string) []string { return plainFlags(b, f, "--continue") },
		how:    "agy conversations list, then agy --conversation <id>",
	},
	// Amp 0.0.1797552066: threads continue takes a thread id; --last is the
	// latest here (a bare continue opens its picker).
	"amp": {
		byID:   func(b string, _ []string, c string) []string { return []string{b, "threads", "continue", c} },
		latest: func(b string, _ []string) []string { return []string{b, "threads", "continue", "--last"} },
		pick:   func(b string, _ []string) []string { return []string{b, "threads", "continue"} },
		how:    "amp threads list, then amp threads continue <id>",
	},
	// Copilot CLI 1.0.106: --resume takes its id joined, as its own help
	// writes it (its value is optional: a bare --resume opens its picker).
	"copilot": {
		byID:   func(b string, f []string, c string) []string { return plainFlags(b, f, "--resume="+c) },
		latest: func(b string, f []string) []string { return plainFlags(b, f, "--continue") },
		pick:   func(b string, f []string) []string { return plainFlags(b, f, "--resume") },
		store:  convStore{file: copilotConvFile},
	},
	// Kilo Code CLI 7.8.27, OpenCode's fork: its flags, and its session list.
	"kilo": {
		byID:   func(b string, f []string, c string) []string { return plainFlags(b, f, "--session", c) },
		latest: func(b string, f []string) []string { return plainFlags(b, f, "--continue") },
		how:    "kilo session list, then kilo --session <id>",
		store:  convStore{has: sessionListHas("kilo")},
	},
}

// valueFlags take the next argument as their value — used only when an
// agent's --help could not be read (see restoreflags.go).
var valueFlags = map[string]bool{
	"--model": true, "-m": true, "--permission-mode": true, "--add-dir": true, "--agent": true,
	"--settings": true, "--mcp-config": true, "--allowedTools": true, "--allowed-tools": true,
	"--disallowedTools": true, "--disallowed-tools": true, "--append-system-prompt": true,
	"--fallback-model": true, "--sandbox": true, "--profile": true,
	"--provider": true, "-e": true, "--extension": true, "--thinking": true, "--approval-mode": true,
}

// argRules are what each agent's arguments mean that its --help cannot say:
// which make a run one-shot (nothing to resume), which pick or start a
// conversation (replaced by the resume), and which carry a prompt (never
// sent twice). They differ by agent — -p is claude's print mode and codex's
// profile; -c is claude's continue and codex's config.
type argRules struct {
	oneShot    []string // flags that make a run non-interactive
	oneShotSub []string // subcommands that are not a conversation
	drop       []string // flags a resume replaces, or a prompt rides on
}

var agentRules = map[string]argRules{
	"claude": {oneShot: []string{"-p", "--print"},
		oneShotSub: []string{"mcp", "config", "update", "doctor", "install", "setup-token", "plugin", "migrate-installer"},
		drop:       []string{"--resume", "-r", "--continue", "-c", "--session-id", "--fork-session", "--from-pr"}},
	"codex": {oneShotSub: []string{"exec", "e", "review", "login", "logout", "mcp", "mcp-server", "app-server", "completion", "sandbox", "debug", "apply", "a", "cloud", "features"},
		drop: []string{"--last", "--all"}},
	"cursor-agent": cursorArgRules,
	"grok":         cursorArgRules,
	"agent-host":   cursorArgRules,
	"gemini": {oneShot: []string{"-p", "--prompt", "--list-sessions", "--delete-session", "--list-extensions"},
		oneShotSub: []string{"mcp", "extensions"},
		drop:       []string{"--resume", "-r", "--session-id", "--session-file", "-i", "--prompt-interactive"}},
	"qwen": {oneShot: []string{"-p", "--prompt"},
		oneShotSub: []string{"mcp", "extensions"},
		drop:       []string{"--resume", "-r", "--continue", "-c", "--session-id", "--fork-session", "-i", "--prompt-interactive"}},
	"opencode": {oneShotSub: []string{"run", "serve", "web", "acp", "mcp", "models", "session", "export", "import", "github", "stats", "auth", "upgrade", "agent", "plugin", "uninstall", "debug"},
		drop: []string{"--continue", "-c", "--session", "-s", "--fork", "--prompt"}},
	// Antigravity CLI: -p is its print mode; "conversations" lists them.
	"agy": {oneShot: []string{"-p", "--print"},
		oneShotSub: []string{"conversations"},
		drop:       []string{"--continue", "-c", "--conversation", "-r"}},
	// pi 1.x refuses --session-id and --fork in the restore path, so they are
	// dropped with the other session selectors rather than carried into
	// --continue.
	"pi": {oneShot: []string{"-p", "--print"},
		drop: []string{"--continue", "-c", "--resume", "-r", "--session", "--session-id", "--fork"}},
	"copilot": {oneShot: []string{"-p", "--prompt"},
		oneShotSub: []string{"app", "login", "help", "init", "config", "update", "version", "workflow", "sessions", "memories", "plugin", "mcp", "skill", "instruction", "lsp", "sandbox", "completion"},
		drop:       []string{"--resume", "-r", "--continue", "--session-id", "--connect", "-i", "--interactive"}},
	"kilo": {oneShotSub: []string{"completion", "acp", "mcp", "attach", "run", "debug", "auth", "providers", "agent", "upgrade", "uninstall", "serve", "models", "stats", "export", "import", "github", "pr", "session", "plugin", "plug", "db", "console", "cloud", "roll-call", "profile", "auto", "remote", "daemon", "config", "worktree", "help"},
		drop: []string{"--continue", "-c", "--session", "-s", "--fork", "--prompt"}},
}

func inList(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// flagSpecFor is the flag spec an agent's --help gives, asked once per agent
// in a process. Replaced in tests.
var flagSpecFor = func() func(string) flagSpec {
	cache := map[string]flagSpec{}
	return func(bin string) flagSpec {
		if s, ok := cache[bin]; ok {
			return s
		}
		s := helpSpec(bin)
		cache[bin] = s
		return s
	}
}()

// resumeArgv is the command that resumes r's agent, or nil — assuming it is
// the only one of its kind in its folder (see resumePlan).
func resumeArgv(r session.Restore) []string { return resumeArgvFor(r, "") }

// resumeArgvFor is resumeArgv for the shell it will be typed into.
func resumeArgvFor(r session.Restore, shell string) []string {
	rs, ok := resumers[r.Fg]
	if !ok {
		return nil
	}
	flags, _, ok := resumeFlagsFor(r, shellUnsafe(shell))
	if !ok {
		return nil
	}
	if r.NoTurn {
		// Sent nothing yet: no conversation of its to resume (it is written
		// on its first message). Started afresh, with its flags.
		return plainFlags(r.Fg, flags)
	}
	if !session.ValidConv(r.Conv) {
		r.Conv = "" // only an id is typed; anything else resumes "the latest"
	}
	if r.Conv != "" && rs.byID != nil {
		return rs.byID(r.Fg, flags, r.Conv)
	}
	if rs.latest != nil {
		return rs.latest(r.Fg, flags)
	}
	return nil
}

// resumePlan is what to type into r's restored shell, and a line to show
// above it, given every other session that is being (or was) restored.
//
// Resuming by id is exact. "Latest" is exact only when r was the one
// session running its agent in its folder: when two claudes shared a
// folder and a reboot ended both, "the latest conversation here" is one
// of theirs for both of them. Then the agent's own list is opened so a
// person picks — or, for an agent with none, it is not started and the
// line says how to find the conversation.
func resumePlan(r session.Restore, peers []session.Restore) (argv []string, note string) {
	return resumePlanFor(r, peers, "")
}

// resumePlanFor is resumePlan for the shell the command is typed into: a flag
// that shell would act on is left out, and the note says which.
func resumePlanFor(r session.Restore, peers []session.Restore, shell string) (argv []string, note string) {
	argv, note = resumePlanBody(r, peers, shell)
	if argv != nil {
		if _, dropped, _ := resumeFlagsFor(r, shellUnsafe(shell)); len(dropped) > 0 {
			left := "left out " + strings.Join(dropped, ", ")
			if note != "" {
				note += "; " + left
			} else {
				note = left
			}
		}
	}
	return argv, note
}

func resumePlanBody(r session.Restore, peers []session.Restore, shell string) (argv []string, note string) {
	if r.Fg == "" {
		return nil, ""
	}
	rs, known := resumers[r.Fg]
	if !known {
		return nil, r.Fg + " was running here; reminal does not know how to resume it — start it again by hand"
	}
	if !session.ValidConv(r.Conv) {
		r.Conv = ""
	}
	if _, ok := resumeFlags(r); !ok {
		return nil, r.Fg + " was running a one-off command here, not a conversation — nothing to resume"
	}
	// A record that says a turn ran, its conversation not on disk where its
	// agent keeps them (a record that took the agent's start for a turn, from
	// any version): resumed, the agent says "No conversation found" and exits,
	// and the session is a bare shell with no word why. Started afresh, said.
	notOnDisk := !r.NoTurn && convNotWritten(r.Fg, r.Conv)
	if notOnDisk {
		r.NoTurn = true
	}
	if r.NoTurn {
		// Never sent anything: started afresh (resumeArgvFor) — no
		// conversation to pick, nor anyone else's to take. Said how to go
		// back to the one it was in, should it have been written after all.
		argv := resumeArgvFor(r, shell)
		note := ""
		if session.ValidConv(r.Conv) && rs.byID != nil && argv != nil {
			flags, _, _ := resumeFlagsFor(r, shellUnsafe(shell))
			back := shellCommand(rs.byID(r.Fg, flags, r.Conv), shell)
			if notOnDisk {
				// The note shown when the conversation was never saved.
				note = "Started afresh: " + r.Fg + "'s conversation was never saved (nothing had been sent yet). If it is saved somewhere else, run: " + back
			} else {
				note = r.Fg + " had not been sent anything: started afresh; its last conversation, if it has one: " + back
			}
		}
		return argv, note
	}
	taken := r.Conv != "" && !ownsConv(r, peers)
	if taken {
		// Another session has this conversation, and had it first: resuming
		// it here too would open one conversation in two sessions. This
		// session's own is not known, so it is picked from the list.
		r.Conv = ""
	}
	argv = resumeArgvFor(r, shell)
	if argv == nil {
		return nil, r.Fg + " was running here; reminal cannot resume it — start it again by hand"
	}
	if (r.Conv != "" && rs.byID != nil) || (!taken && !sharesFolder(r, peers)) {
		return argv, ""
	}
	flags, _, _ := resumeFlagsFor(r, shellUnsafe(shell))
	if rs.pick != nil {
		if taken {
			return rs.pick(r.Fg, flags), "the conversation this session last had is open in another session — pick this session's"
		}
		return rs.pick(r.Fg, flags), "several " + r.Fg + " conversations were running in this folder — pick this session's"
	}
	how := rs.how
	if how == "" {
		how = "start " + r.Fg + " and pick the conversation"
	}
	return nil, r.Fg + " was running here, as it was in another session in this folder; to find this one's conversation: " + how
}

// ownsConv says r is the session to resume r.Conv in: no other record of
// the same agent names it, or r has had it longest (the other picked it up
// later, by continuing "the latest" here). A record that does not say since
// when comes after one that does; between equals, the lower id, so every
// session restored in one pass comes to the same answer.
func ownsConv(r session.Restore, peers []session.Restore) bool {
	for _, p := range peers {
		if p.ID == r.ID || p.Fg != r.Fg || p.Conv != r.Conv {
			continue
		}
		if convBefore(p, r) {
			return false
		}
	}
	return true
}

func convBefore(a, b session.Restore) bool {
	switch {
	case a.ConvSince.IsZero() != b.ConvSince.IsZero():
		return !a.ConvSince.IsZero()
	case !a.ConvSince.Equal(b.ConvSince):
		return a.ConvSince.Before(b.ConvSince)
	}
	return a.ID < b.ID
}

// sharesFolder says another session ran the same agent in r's folder.
func sharesFolder(r session.Restore, peers []session.Restore) bool {
	for _, p := range peers {
		if p.ID != r.ID && p.Fg == r.Fg && p.Cwd != "" && filepath.Clean(p.Cwd) == filepath.Clean(r.Cwd) {
			return true
		}
	}
	return false
}

// resumeFlags are the flags r's agent was started with that its resume
// takes, each with its value; false for a run that was never interactive.
//
// With its --help to go by, a flag is carried only if the resume command
// lists it, and a value only where the help says the flag takes one — so
// neither a flag the resume would refuse nor a prompt ever gets through.
// Without it, only the flags known here are.
func resumeFlags(r session.Restore) ([]string, bool) {
	flags, _, ok := resumeFlagsFor(r, hasControl)
	return flags, ok
}

// resumeFlagsFor is resumeFlags leaving out each flag that, or whose value,
// unsafe refuses (shellUnsafe), and saying which it left out.
func resumeFlagsFor(r session.Restore, unsafe func(string) bool) (flags, dropped []string, ok bool) {
	// Where the program's own arguments start: past its interpreter and the
	// interpreter's own options, to the LAST argument naming its file.
	// cursor-agent runs as `cursor-agent --use-system-ca
	// …/cursor-agent/versions/…/index.js <its args>` — the first mention is a
	// launcher, and --use-system-ca is node's, not cursor's to be given.
	args := r.FgArgs
	start := 0
	for i, a := range args {
		if strings.HasPrefix(a, "-") || !strings.Contains(a, r.Fg) {
			continue
		}
		if i == 0 || isRegularFile(a) {
			start = i + 1
		}
	}
	if start == 0 && len(args) > 0 {
		start = 1
	}
	rules := agentRules[r.Fg]
	spec := flagSpecFor(r.Fg)
	known := func(name string) (takes, ok bool) {
		if spec == nil {
			return valueFlags[name], strings.HasPrefix(name, "-")
		}
		if v, ok := spec[name]; ok {
			return v, true
		}
		// yargs takes --no-<flag> for any boolean it lists.
		if strings.HasPrefix(name, "--no-") {
			if v, ok := spec["--"+strings.TrimPrefix(name, "--no-")]; ok && !v {
				return false, true
			}
		}
		return false, false
	}
	sawPositional := false
	for i := start; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break // what follows is a prompt
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			if !sawPositional && inList(rules.oneShotSub, a) {
				return nil, nil, false
			}
			sawPositional = true
			continue // a prompt, or a subcommand: not carried over
		}
		name, _, hasValue := strings.Cut(a, "=")
		if inList(rules.oneShot, name) {
			return nil, nil, false
		}
		takes, ok := known(name)
		if inList(rules.drop, name) {
			// Its value goes with it: taken when the help says so, or — for
			// an optional one ([id]) — whatever does not look like a flag.
			if !hasValue && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && (takes || spec == nil) {
				i++
			}
			continue
		}
		if !ok {
			// Not a flag this resume takes. Its value, if it has one, is
			// not a flag either, and is dropped as a positional would be.
			continue
		}
		kept := []string{a}
		if takes && !hasValue {
			// Its value is the next argument. Without one — it came last, or
			// another flag follows — it is left out: kept bare, it would take
			// what the resume puts after it (--resume and its id) as its value,
			// and the agent would start a new conversation.
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				dropped = append(dropped, noteSafe(name, 40)+" (no value of its own)")
				continue
			}
			kept = append(kept, args[i+1])
			i++
		}
		if unsafe(kept[0]) || (len(kept) == 2 && unsafe(kept[1])) {
			dropped = append(dropped, noteSafe(name, 40)+" (characters a terminal would act on)")
			continue
		}
		flags = append(flags, kept...)
	}
	return flags, dropped, true
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellCommand is argv as a line for the session's shell to run: POSIX
// quoting, or PowerShell's or cmd's on Windows.
func shellCommand(argv []string, shell string) string {
	base := strings.ToLower(shell[strings.LastIndexAny(shell, `/\`)+1:])
	switch {
	case strings.HasPrefix(base, "pwsh"), strings.HasPrefix(base, "powershell"):
		q := make([]string, len(argv))
		for i, a := range argv {
			if shellSafe.MatchString(a) && !strings.ContainsAny(a, "@") {
				q[i] = a
			} else {
				q[i] = "'" + psQuotes.Replace(a) + "'"
			}
		}
		return strings.Join(q, " ")
	case isCmdShell(shell):
		q := make([]string, len(argv))
		for i, a := range argv {
			if shellSafe.MatchString(a) && !strings.ContainsAny(a, "%") {
				q[i] = a
			} else {
				q[i] = `"` + strings.ReplaceAll(a, `"`, `""`) + `"`
			}
		}
		return strings.Join(q, " ")
	}
	return shellJoin(argv)
}

// shellJoin quotes an argv for a POSIX shell.
func shellJoin(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		if shellSafe.MatchString(a) {
			q[i] = a
		} else {
			q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(q, " ")
}

// ---- coming back --------------------------------------------------------------

// LoadRestoreState turns a restore record into what a headless agent starts
// from: the session's identity and scrollback, no PTY (a new shell is
// started), and how to work out the command that resumes its agent.
//
// That last is a func, run once the session is up (restoreStart), not here:
// it reads the agent's --help, which under the load of a login restoring
// many sessions at once took longer than the daemon waits for a restored
// session to report that it started — and the daemon gave up on it.
func LoadRestoreState(id string) (*ResumeState, func() (run, note string), error) {
	// The id is this process's from here on, or it does not come back.
	if err := claimForRestore(id); err != nil {
		return nil, nil, err
	}
	r, err := session.ReadRestore(id)
	if err != nil {
		return nil, nil, fmt.Errorf("no restore record for %s: %w", id, err)
	}
	if r.PIN == "" {
		return nil, nil, errors.New("restore record has no PIN")
	}
	st := &ResumeState{SessionID: r.ID, PIN: r.PIN, PinHash: r.PinHash, Token: r.Token,
		StartedAt: time.Now(), Name: r.Name, Headless: true, Woke: session.IsAsleep(r.ID)}
	if p, err := session.RestoreScrollbackPath(r.ID); err == nil {
		id := r.ID
		st.Dump = readScrollbackDump(p, func(b []byte) ([]byte, error) {
			return session.OpenScrollback(id, b)
		})
	}
	if st.Dump == nil {
		// Not sealed yet: an older version's plain copy, read as it is (it
		// is sealed, and the plain copy removed, at this session's first
		// save).
		if p, err := session.LegacyScrollbackPath(r.ID); err == nil {
			st.Dump = readScrollbackDump(p, func(b []byte) ([]byte, error) { return b, nil })
		}
	}
	lead := restoreNoteEnv()
	plan := withRestoreNote(lead, func() (string, string) {
		peers, _ := session.ReadRestores()
		sh := config.Shell()
		argv, note := resumePlanFor(*r, peers, sh)
		if argv == nil {
			if note == "" {
				note = lostAgentNote(*r, peers, sh)
			}
			if note != "" {
				session.LogRestore(r.ID, "restored with nothing to start (pid %d): record names %q; said: %q", os.Getpid(), r.Fg, note)
			}
			return "", note
		}
		if why := resumeTooBig(*r); why != "" {
			return "", why
		}
		if note != "" {
			session.LogRestore(r.ID, "restored (pid %d): record names %q (conv %q); typed %q; said: %q", os.Getpid(), r.Fg, r.Conv, argv, note)
		}
		return shellCommand(lowPriority(argv, sh), sh), note
	})
	return st, plan, nil
}

// maxTypedHeld is how much a person may type while a restored session's
// resume waits, kept: past it, what was held is typed at once.
const maxTypedHeld = 64 << 10

// typedHoldMax is how long what a person typed is held at most, from their
// first key: a resume that waits on a relay slow to answer (its first try
// can take 45 s) does not keep someone typing at the session unanswered.
// Past it, what was held is typed, and the resume after it when it comes.
var typedHoldMax = 12 * time.Second

// holdTyped holds what a person types until releaseTyped: a restored
// session's resume is typed first, on a line of its own.
func (a *Agent) holdTyped() {
	a.typedMu.Lock()
	a.typedHolding = true
	a.typedDone = make(chan struct{})
	a.typedMu.Unlock()
}

// awaitTyped waits, as long as a person's keys may be held at most, until
// nothing is: an agent's keys (the keys control: MCP send_keys) are typed
// after the resume too, not into the middle of it.
func (a *Agent) awaitTyped() {
	a.typedMu.Lock()
	done := a.typedDone
	a.typedMu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(typedHoldMax):
	}
}

// releaseTyped types what was held, in order, and lets what is typed next
// go straight to the shell.
func (a *Agent) releaseTyped() {
	a.typedMu.Lock()
	defer a.typedMu.Unlock()
	a.typedHolding = false
	if a.typedTimer != nil {
		a.typedTimer.Stop()
		a.typedTimer = nil
	}
	if len(a.typedHeld) > 0 && a.term != nil {
		_, _ = a.term.Write(a.typedHeld)
	}
	a.typedHeld = nil
	if a.typedDone != nil {
		close(a.typedDone)
		a.typedDone = nil
	}
}

// typeIn is what a person typed, into the shell: held while a restored
// session's resume waits (holdTyped), never lost. Not once the session has
// gone to sleep (sleepNow): keys stamped before that last look kept it
// awake; ones after it would start a command its shell is ended in the
// middle of.
func (a *Agent) typeIn(data []byte) (int, error) {
	if a.asleep() {
		return len(data), nil
	}
	a.typedMu.Lock()
	if a.typedHolding && len(a.typedHeld)+len(data) <= maxTypedHeld {
		if a.typedTimer == nil {
			a.typedTimer = time.AfterFunc(typedHoldMax, a.releaseTyped)
		}
		a.typedHeld = append(a.typedHeld, data...)
		a.typedMu.Unlock()
		return len(data), nil
	}
	holding := a.typedHolding
	a.typedMu.Unlock()
	if holding { // more than is kept: the person's keys first, as typed
		a.releaseTyped()
	}
	return a.term.Write(data)
}

// resumedAgentHoldMax is how long, at most, a person's keys wait after a
// restored session's resume is typed for the agent it resumes to be up
// (holdForResumedAgent): a long conversation takes many seconds to resume
// on a slow machine; one that never comes up does not keep them for good.
const resumedAgentHoldMax = 30 * time.Second

// resumedAgentUp reports whether the agent a restored session resumed is up
// and reading keys, its resume typed at since: an agent program in front,
// come to the front since then, that has said it is up (its ready hook, or
// any hook) since; or, one that says nothing, whose first screen has been
// quiet for a moment (quiet: how long the session's output has been still).
// A test stands in on its own session (Agent.resumeUpFor).
func resumedAgentUp(a *Agent, since time.Time, quiet time.Duration) bool {
	a.metaMu.Lock()
	fg, fgAt := a.attnFG, a.attnFGAt
	a.metaMu.Unlock()
	if !isAgentProgram(strings.TrimPrefix(fg, "-")) || fgAt.Before(since) {
		return false
	}
	if at := session.HookReadyAt(a.sessionID); !at.IsZero() && !at.Before(fgAt) {
		return true
	}
	if hs := session.ReadHookStateAnyAge(a.sessionID); hs != nil && !hs.TS.Before(fgAt) {
		return true
	}
	return time.Since(fgAt) > resumedAgentSettle && quiet > resumedAgentQuiet
}

// resumedAgentSettle and resumedAgentQuiet: an agent that says nothing of
// being up is taken as up once it has been in front this long and its
// screen has been still for that long.
const (
	resumedAgentSettle = 2 * time.Second
	resumedAgentQuiet  = 700 * time.Millisecond
)

// restoreStart runs once the new shell is up: the banner, then — when an
// agent was running — the command that resumes it, typed at the prompt.
// What a person types meanwhile is typed after it (holdTyped).
func (a *Agent) restoreStart() {
	// What was held is typed as this ends, unless its resume was typed: then
	// once the agent it resumes is up (holdForResumedAgent, below).
	release := true
	defer func() {
		if release {
			a.releaseTyped()
		}
	}()
	// Not before the session's first try at the relay is over (registered,
	// or the relay unreachable or refusing): resuming a long conversation is
	// seconds of CPU (claude --resume of a 300 MB one is ~20 s on a quarter
	// of a CPU), and started first it starved the session's own
	// registration, which the process that started it waits for, with a
	// deadline (spawnHandshakeTimeout). The session is up at once, its
	// agent resumes behind it.
	<-a.resumeReady()
	if a.restorePlan != nil {
		a.restoreRun, a.restoreNote = a.restorePlan()
	}
	// Before the new shell's prompt or after it, as the session's first try
	// at the relay took: either way the prompt stays the cursor's line
	// (recordAtShell), never an empty one under the banner.
	a.recordAtShell(restoreBanner(a.restoreWoke))
	if a.restoreNote != "" {
		a.recordAtShell("\x1b[2m" + a.restoreNote + "\x1b[0m")
	}
	run := a.restoreRun
	if run == "" {
		return
	}
	// The prompt is drawn when the shell has printed and gone quiet. Printed
	// since it started, not since this began to look: its prompt is usually
	// drawn while the session's first try at the relay is waited for, above,
	// and this session's own lines (the banner, the note) are not the
	// shell's. Until it has printed, it is still starting: nothing is typed.
	// Nor while the cursor is at the start of a row: a shell that printed a
	// line ("Last login: …", a message of the day) and is still starting
	// (an nvm, conda or pyenv set-up) has not drawn its prompt, which leaves
	// the cursor after it; ConPTY's first paint leaves it at home. No screen
	// to ask: printed and quiet is enough. The deadline stands for a prompt
	// none of this sees.
	last, quietSince := a.buf.LatestSeq(), time.Now()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if s := a.buf.LatestSeq(); s != last {
			last, quietSince = s, time.Now()
		}
		if a.shellPrinted.Load() && time.Since(quietSince) > 700*time.Millisecond {
			if _, col, ok := a.cursorRow(); col > 0 || !ok {
				break
			}
		}
	}
	// Nothing but text is ever typed: the plan leaves out what holds a
	// control character, and this is the last word on it.
	var body, tail []byte
	err := errors.New("its command held characters a terminal would act on")
	if !hasControl(run) {
		// Its own command to the shell, never a line sent to its agent
		// (injectOwnKeys): the agent's conversation never holds it.
		if body, tail, err = PrepareInjectKeysSplit(run, true); err == nil {
			err = a.injectOwnKeys(body)
		}
	}
	if err != nil {
		// Never silent: the person is told what would have resumed it — as
		// text, never anything a terminal would act on.
		a.record([]byte("\x1b[2mreminal could not start it again (" + noteSafe(err.Error(), 120) + "); to resume: " + noteSafe(run, 300) + "\x1b[0m\r\n"))
		return
	}
	if tail != nil {
		time.Sleep(EnterSettle)
		_ = a.injectOwnKeys(tail)
	}
	// Its resume typed: this is done, and what was held waits on for its
	// agent, then is typed.
	release = false
	done := make(chan struct{})
	a.typedMu.Lock()
	a.resumeHold = done
	a.typedMu.Unlock()
	go func() {
		defer close(done)
		a.holdForResumedAgent(time.Now())
		a.releaseTyped()
	}()
}

// holdForResumedAgent keeps what a person types held (holdTyped) after a
// restored session's resume is typed, until the agent it resumes is up
// (resumedAgentUp), for resumedAgentHoldMax at most; its caller's release
// then types it, in order. Typed into an agent still starting, a key was
// lost: a space typed some 3 s after a machine restart, as Claude Code came
// back, went into the terminal (and was acknowledged) and never reached its
// box, with nothing said. The hold's own bound (typedHoldMax, from the
// first key) is for a resume that waits on its relay; from here the agent's
// start is waited for instead.
func (a *Agent) holdForResumedAgent(typedAt time.Time) {
	up, most := resumedAgentUp, resumedAgentHoldMax
	if a.resumeUpFor != nil {
		up = a.resumeUpFor
	}
	if a.resumeHoldFor > 0 {
		most = a.resumeHoldFor
	}
	a.typedMu.Lock()
	if a.typedTimer != nil {
		a.typedTimer.Stop()
	}
	a.typedTimer = time.AfterFunc(most, a.releaseTyped)
	a.typedMu.Unlock()
	last, quietSince := a.buf.LatestSeq(), time.Now()
	for deadline := typedAt.Add(most); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if a.ptyGone.Load() {
			return // the session's terminal is gone: nothing to wait for
		}
		if s := a.buf.LatestSeq(); s != last {
			last, quietSince = s, time.Now()
		}
		if up(a, typedAt, time.Since(quietSince)) {
			return
		}
	}
}

// Restorable is a session that can be brought back: a record whose session
// is not running — checked one by one (runningElsewhere), so a record that
// cannot be read, or an agent alive under its id, keeps it out. atrest.ErrLocked
// comes back WITH the records it could open when the keystore would not give
// the key up for the rest yet.
func Restorable() ([]session.Restore, error) {
	all, err := session.ReadRestores()
	if err != nil && !errors.Is(err, atrest.ErrLocked) {
		return nil, err
	}
	var out []session.Restore
	now := time.Now()
	for _, r := range all {
		// A session asleep was not ended by a restart: it stays asleep until it
		// is woken (a wake cut short just now is tried again).
		if sleepsOn(r.ID, now) {
			continue
		}
		if runningElsewhere(r.ID) == "" {
			out = append(out, r)
		}
	}
	return out, err
}

// RestoreSession starts a headless agent that takes r over. Its shell starts
// where the old one was, or at home when that directory is gone.
func RestoreSession(r session.Restore) (*SpawnedSession, error) {
	return RestoreSessionWith(r, "")
}

// RestoreSessionWith is RestoreSession, the restored session showing note
// (when there is one) under its restore banner: what came back, as of when.
func RestoreSessionWith(r session.Restore, note string) (*SpawnedSession, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer devnull.Close()
	cmd := exec.Command(exe, "--headless")
	extra := []string{envRestore + "=" + r.ID}
	if note = noteSafe(note, 200); note != "" {
		extra = append(extra, envRestoreNote+"="+note)
	}
	cmd.Env = spawnEnv(extra...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, devnull, devnull
	// The folder it was in, else its home: the session user's where it runs
	// as one, never root's (restoreDir).
	if dir := restoreDir(r.Cwd); dir != "" {
		cmd.Dir = dir
	}
	recv, afterStart, err := prepareHandshake(cmd)
	if err != nil {
		return nil, err
	}
	// On a machine that names a session user, the session runs as it, not
	// as the root reminal runs as there (sessionuser_unix.go).
	if err := asSessionUser(cmd); err != nil {
		afterStart()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		afterStart()
		return nil, err
	}
	afterStart()
	reapDetached(cmd)
	// Alive and still connecting to the relay: waited for (spawnwait.go), and
	// said, as a restore says each session it brings back.
	line, err := recv(spawnHandshakeTimeout, withSlowNote(func(id string) {
		fmt.Printf("reminal: restoring %s: %s\n", r.ID, SpawnSlowWords)
	}))
	if err != nil {
		return nil, err
	}
	sp := &SpawnedSession{}
	if err := json.Unmarshal([]byte(line), sp); err != nil {
		return nil, fmt.Errorf("parse handshake: %w", err)
	}
	if len(sp.Phases) > 0 {
		fmt.Printf("reminal: restored %s: load %d ms, agent %d ms, replay %d ms, register %d ms\n",
			sp.ID, sp.Phases["load"], sp.Phases["agent"], sp.Phases["replay"], sp.Phases["register"])
	}
	return sp, nil
}

// envRestoreNote is a line whoever restores a session asks it to show under
// its restore banner (what came back, as of when): REMINAL_RESTORE_NOTE.
const envRestoreNote = "REMINAL_RESTORE_NOTE"

// restoreNoteEnv is that line, made safe to show (no control character, at
// most 200 characters), or "". Taken out of the environment as it is read,
// as RestoreEnvID is: never inherited by the session's shell.
func restoreNoteEnv() string {
	n := strings.TrimSpace(noteSafe(os.Getenv(envRestoreNote), 200))
	_ = os.Unsetenv(envRestoreNote)
	return n
}

// withRestoreNote is plan with lead shown first in its note, when there is
// one: the restore banner's next line says both.
func withRestoreNote(lead string, plan func() (string, string)) func() (string, string) {
	if lead == "" {
		return plan
	}
	return func() (string, string) {
		run, note := plan()
		if note == "" {
			return run, lead
		}
		return run, lead + " — " + note
	}
}

// RestoreEnvID is the session a headless agent was started to restore, or "".
// It is taken out of the environment as it is read: the session's shell, and
// everything started from it, inherit this process's environment, and a
// `reminal new` run there would otherwise come up as this session again.
func RestoreEnvID() string {
	id := strings.ToUpper(strings.TrimSpace(os.Getenv(envRestore)))
	_ = os.Unsetenv(envRestore)
	return id
}

// restoreAtStart brings back every session a restart ended. REMINAL_NO_RESTORE=1
// turns it off (they can still be restored by hand).
//
// Saved sessions are sealed (see atrest). When the keystore will not give the
// key up yet — a Keychain not unlocked, a desktop keyring locked until the
// person logs in — the records are left as they are and tried again every
// restoreRetryEvery, so the sessions come back once it opens.
func restoreAtStart() {
	sweepHandoffDumps()
	if dir, err := reminalDir(); err == nil {
		atrest.SweepTemps(dir, 10*time.Minute)
	}
	session.QuarantinedRestores() // prune past their keep
	if dir, err := reminalDir(); err == nil {
		atrest.PruneQuarantine(dir) // a set-aside owner key, same keep
	}
	if os.Getenv("REMINAL_NO_RESTORE") == "1" {
		return
	}
	deadline := time.Now().Add(restoreRetryFor)
	tried := map[string]bool{} // a session is tried once; the retries are for locked records
	for {
		gone, err := Restorable()
		for _, r := range gone {
			if tried[r.ID] {
				continue
			}
			tried[r.ID] = true
			restore := RestoreSession
			if session.IsAsleep(r.ID) {
				restore = WakeSession // its wake was cut short: finish it
			}
			if _, err := restore(r); err != nil {
				// A handshake that timed out may still have brought it back,
				// slowly — or something else did: running is not a failure.
				if runningElsewhere(r.ID) != "" {
					continue
				}
				agentNotify("  reminal: could not restore session %s: %v\n", r.ID, err)
			}
		}
		if !errors.Is(err, atrest.ErrLocked) || time.Now().After(deadline) {
			return
		}
		time.Sleep(restoreRetryEvery)
	}
}

const (
	restoreRetryEvery = 30 * time.Second
	restoreRetryFor   = 24 * time.Hour
)

// sweepHandoffDumps removes hot-restart dumps no successor ever picked up (a
// crash mid-restart). They are single-use; one older than a few minutes will
// never be read. Plain ones from before sealing go the same way.
func sweepHandoffDumps() {
	dir, err := reminalDir()
	if err != nil {
		return
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		n := e.Name()
		if !strings.HasPrefix(n, "scrollback-") {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > 5*time.Minute {
			_ = os.Remove(filepath.Join(dir, n))
		}
	}
}

func isRegularFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func init() {
	session.PINFromSession = func(pid int) string {
		if pid == os.Getpid() {
			return "" // never ask ourselves
		}
		pin, err := sendControlToDeadline(pid, "pin", time.Second)
		if err != nil {
			return ""
		}
		return pin
	}
	// The sealing package reports a fallback taken or a record set aside —
	// on stderr, never stdout, which `reminal mcp` speaks its protocol on.
	atrest.Logf = func(format string, args ...any) { fmt.Fprintf(os.Stderr, "  "+format+"\n", args...) }
}

// ResumeLatest is the command that starts agent bin again on its latest
// conversation here, as a restore types it; "" for an agent reminal does
// not resume.
func ResumeLatest(bin string) string {
	rs, ok := resumers[bin]
	if !ok || rs.latest == nil {
		return ""
	}
	return shellJoin(rs.latest(bin, nil))
}
