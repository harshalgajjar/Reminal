package client

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"reminal/internal/session"
)

// attention_probe.go detects a session's "attention state" — is the foreground
// agent working, blocked awaiting the user, or done — and writes it onto the
// session record so `reminal list` (and, later, the fleet view) can show which
// session needs you WITHOUT attaching to each one.
//
// It is deliberately signal-light and cooperation-free (works with any harness):
//   - alt:        emulator alt-screen flag — a full-screen TUI (claude/agy/…) is live
//   - settled_ms: how long the visible bottom rows have been byte-for-byte unchanged
//   - tail:       the bottom rows themselves (for the awaiting-input vs done split)
//   - fg:         foreground command name (fallback agent-detection for line-mode CLIs)
//
// The bet: settled_ms + alt split working (screen churning — spinners/animation)
// from settled (screen static); the tail text then splits "awaiting input"
// (an approval/question prompt) from "done". This is heuristic and errs toward
// "done" rather than a false "needs you". Hook-based ground truth (a harness's
// own Stop/Notification event) can override this later; the timing split is the
// drift-proof part, the tail patterns the maintainable part.
//
// Setting REMINAL_ATTENTION_PROBE=<file> additionally appends one JSON sample per
// tick to that file — the Phase-0 measurement log used to tune the thresholds.

const (
	// attnInterval is the closest two reads of the screen come: output
	// arriving faster than this is read at this pace, not per chunk.
	attnInterval = 300 * time.Millisecond
	attnTailRows = 12
	// attnPromptRows is how much of the bottom of the screen may overrule a
	// harness that has said "done". A real chooser is right at the prompt.
	attnPromptRows = 5
	// attnPausedRows is how far up from the bottom a paused header and its
	// chooser are looked for together (attnPausedChooser): a little more than
	// attnPromptRows, since a paused screen stacks a header, a line of prose
	// and the options above its retry spinner.
	attnPausedRows = 8
	// A screen unchanged for at least this long counts as "settled". Agent
	// spinners/elapsed-time counters repaint faster than this, so an actively
	// working agent stays "working"; a blocked or finished one goes settled.
	attnSettleMs = 1200
	// attnResizeGrace is how long after a resize a changing screen is the
	// program redrawing for it rather than working.
	attnResizeGrace = 1500 * time.Millisecond
	// attnHookGrace is how long after a hook fires we still attribute terminal
	// output to that hook's own event — the agent painting the prompt it just
	// announced. Past it, continued output means the agent resumed and the
	// resting state it reported is stale (see the hook block in runAttention).
	attnHookGrace = 3 * time.Second
)

// startAttention launches the attention detector for this session. The detector
// itself always runs (it's the feature); REMINAL_ATTENTION_PROBE only adds the
// raw-sample log on top. Called from initScreen, with or without a copy of
// the screen: one that could not be made reads as one dropped later does.
func (a *Agent) startAttention() {
	a.attnMu.Lock()
	if a.attnStop == nil {
		a.attnStop = make(chan struct{})
	}
	stop := a.attnStop
	if a.attnDone != nil {
		a.attnMu.Unlock()
		return // already running
	}
	done := make(chan struct{})
	a.attnDone = done
	a.attnMu.Unlock()
	go func() {
		defer close(done)
		a.runAttention(os.Getenv("REMINAL_ATTENTION_PROBE"), stop)
	}()
}

// kickAttention tells the detector something it reads may have changed: PTY
// output, a resize, a hook's new state. Cheap and never blocks — kicks
// arriving together are one read.
func (a *Agent) kickAttention() {
	select {
	case a.attnKicks() <- struct{}{}:
	default:
	}
}

func (a *Agent) attnKicks() chan struct{} {
	a.attnKickOnce.Do(func() { a.attnKick = make(chan struct{}, 1) })
	return a.attnKick
}

// stopAttention ends the detector and returns once it has: the session is
// going, and a probe still mid-read when the PTY closes polls a closed file
// (a data race the tests caught). Told to stop, it finishes the read it is
// in and returns; this waits for that, so whatever closes the PTY next is
// after it.
func (a *Agent) stopAttention() {
	a.attnMu.Lock()
	if a.attnStop != nil {
		close(a.attnStop)
		a.attnStop = nil
	}
	done := a.attnDone
	a.attnDone = nil
	a.attnMu.Unlock()
	if done != nil {
		<-done
	}
}

// releaseAfterBurstBytes is how much output makes a burst worth handing its
// memory back for once it is over.
const releaseAfterBurstBytes = 32 << 20

// releaseAfterBurst hands memory back to the OS once a burst of output is
// over (the detector finds the screen settled). Taking in a burst makes
// the emulator and the scrollback churn through far more memory than they
// keep; Go keeps the difference for reuse and returns it only slowly — an
// agent that printed for a minute sat at more than twice its live heap for
// minutes after. One collection and scavenge, once per burst, on its own
// goroutine: the detector does not wait for it.
func (a *Agent) releaseAfterBurst() {
	if a.outSinceFree.Load() < releaseAfterBurstBytes {
		return
	}
	a.outSinceFree.Store(0)
	go freeOSMemory()
}

// freeOSMemory is debug.FreeOSMemory; a variable for tests.
var freeOSMemory = debug.FreeOSMemory

// attnReadHook, for tests only, runs as the detector starts a read of the
// screen and the terminal.
var attnReadHook func()

type attentionProbeSample struct {
	TS        int64  `json:"ts"`         // unix millis
	FG        string `json:"fg"`         // foreground command name
	Alt       bool   `json:"alt"`        // alt-screen (full-screen TUI) active
	IdleMs    int64  `json:"idle_ms"`    // ms since last PTY output
	SettledMs int64  `json:"settled_ms"` // ms the visible tail has been unchanged
	State     string `json:"state"`      // final attention state (hook or screen)
	Source    string `json:"source"`     // "hook" (agent-reported) or "screen" (inferred)
	Tail      string `json:"tail"`       // bottom rows of the rendered screen
}

func (a *Agent) runAttention(logPath string, stop <-chan struct{}) {
	var enc *json.Encoder
	if logPath != "" {
		if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			defer f.Close()
			enc = json.NewEncoder(f)
		}
	}

	// The screen is read when something says it may have changed — a kick
	// (output, a resize, a hook) — and when a reading made earlier comes due
	// (a screen settling, a hook's "working" going stale), never on a clock
	// of its own: a session nobody is touching costs nothing. A kick within
	// attnInterval of the last read waits out the rest of it.
	timer := time.NewTimer(0)
	defer timer.Stop()
	var due time.Time // when timer fires; zero when it is not set
	at := func(t time.Time) {
		if !due.IsZero() && !t.Before(due) {
			return
		}
		due = t
		timer.Reset(time.Until(t))
	}
	due = time.Now()
	var lastRead time.Time
	kicks := a.attnKicks()

	var lastTail string
	lastChange := time.Now()
	var progCache foregroundProgCache
	// The programs whose own hook has spoken in this session (a state
	// written while that program was in front): one of them started again
	// says, by its hook, when its turn begins (resolveAttn).
	hookSpoke := map[string]bool{}
	// promptFGAt is the attnFGAt of the run in front whose prompt has been
	// seen drawn (attnPromptDrawn).
	var promptFGAt time.Time

	for {
		select {
		case <-stop:
			return
		case <-kicks:
			if next := lastRead.Add(attnInterval); time.Now().Before(next) {
				at(next)
				continue
			}
		case <-timer.C:
		}
		due = time.Time{}
		timer.Stop()
		lastRead = time.Now()
		if attnReadHook != nil {
			attnReadHook()
		}
		// With no copy of the screen (its terminal failed and it was
		// dropped, dropFailedScreenLocked) the read goes on without one:
		// the hook, the foreground and the output still say what the
		// session is doing. Only stop ends the detector; ended with the
		// copy, it left the state at its last read for the rest of the
		// session.
		var alt, haveScreen bool
		var render string
		a.screenMu.Lock()
		if scr := a.screen; scr != nil {
			haveScreen = true
			alt = scr.IsAltScreen()
			render = scr.Render()
		}
		resizedAt := a.resizedAt
		a.screenMu.Unlock()

		a.metaMu.Lock()
		last := a.lastActivity
		a.metaMu.Unlock()

		now := time.Now()
		tail := attentionProbeTail(render, attnTailRows)
		if tail != lastTail {
			lastTail = tail
			// Not a redraw the resize asked for: opening a finished session's
			// terminal on a phone resized it, and the session read as
			// "working" for a beat.
			if now.Sub(resizedAt) > attnResizeGrace {
				lastChange = now
			}
		}
		if !haveScreen && last.After(lastChange) {
			// No screen to see change on: its output is the change.
			lastChange = last
		}
		settledMs := now.Sub(lastChange).Milliseconds()
		var idleMs int64
		if !last.IsZero() {
			idleMs = now.Sub(last).Milliseconds()
		}
		if idleMs >= attnSettleMs {
			a.releaseAfterBurst()
		}

		// "An agent is running here" = a full-screen TUI took the alt screen, OR
		// a program other than the login shell holds the tty's foreground. The
		// latter is what catches inline TUIs like Claude Code, which never take
		// the alt screen — so alt alone would miss them.
		//
		// We decide it from the foreground command's NAME, not a pid compare,
		// because a pid compare breaks after a hot-restart: the resumed agent no
		// longer knows the shell's own pid, so Pid() falls back to the SAME
		// TIOCGPGRP as ForegroundPgrp — making `fgPgrp != shell` never true and an
		// idle Claude look like a bare shell, which dropped its badge the instant
		// the hook state aged out. The name check works either way; the pid
		// compare stays as a backstop for when the name can't be read.
		agentActive := alt
		fg := ""
		fgPgrpSeen := 0
		if a.term != nil {
			if fgPgrp := a.term.ForegroundPgrp(); fgPgrp > 0 {
				fgPgrpSeen = fgPgrp
				fg = attentionForegroundName(fgPgrp)
				if fg != "" && !isLoginShell(fg) {
					agentActive = true
				} else if shell := a.term.Pid(); shell > 0 && fgPgrp != shell {
					agentActive = true
				}
			}
		}

		// A console with no foreground process group to ask (Windows): the
		// program is found among the shell's children instead, now and then.
		if fgPgrpSeen == 0 && fg == "" {
			if prog := a.consoleForeground(now); prog != "" {
				fg, agentActive = prog, true
			}
		}
		prog := progCache.resolve(fgPgrpSeen, fg)
		a.noteForeground(prog, fgPgrpSeen)

		// Prefer the agent's own hook-reported state when it's fresh (an
		// integrated harness reporting via `reminal hook`); otherwise fall back to
		// the screen inference. The hook is precise; the screen is universal.
		a.metaMu.Lock()
		fgAt := a.attnFGAt
		a.metaMu.Unlock()
		// Whether prog has drawn its prompt since it came to the front: before
		// then a settled screen is it starting (attnPromptMarks), within
		// attnStartCap; after, a screen without it is a dialog over it.
		if attnPromptDrawn(prog, tail) {
			promptFGAt = fgAt
		}
		var sinceFG time.Duration
		if !fgAt.IsZero() {
			sinceFG = now.Sub(fgAt)
		} else {
			sinceFG = attnStartCap
		}
		screenState, asking := attnReadScreen(prog, agentActive, render, settledMs, sinceFG, !fgAt.IsZero() && promptFGAt.Equal(fgAt))
		// The hook is precise; the screen is universal. resolveAttn puts the
		// two together — including the cases where the hook is not to be
		// believed: written by a harness that has since exited, left at
		// "working" by a turn that died, or overtaken by output since.
		bottom := attentionProbeTail(render, attnPromptRows)
		// How many shells the harness still has running, reported alongside the
		// state rather than folded into it: a finished turn that left a build
		// going is honestly "done", and "done · 1 shell" is the thing worth
		// knowing before deciding it needs nothing from you.
		hs := session.ReadHookStateAnyAge(a.sessionID)
		// With what the harness's own hook said it left running: the footer
		// counts only what it shows, the hook what it lists; each kind the
		// larger of the two (attn_background.go).
		hb := attnHookBackground(agentActive, hs, fgAt)
		shells, agents, other := attnBackground(attnShellsOnScreen(agentActive, render), attnOtherOnScreen(prog, agentActive, render), hb)
		// And what it has set to run later, apart: never work running. Said
		// between turns only (attnHookBackground gives nothing while a turn
		// runs): a turn may set or clear jobs, and its end says the whole of
		// them, so a count shown while it runs could be one it has changed.
		var sched *session.Scheduled
		if hb != nil {
			sched = session.CleanScheduled(hb.Scheduled)
		}
		a.noteShells(shells, agents, other, sched)
		// Whether the agent here can work at all — its login. Read from the
		// same screen, before the attention state, because a logged-out agent
		// takes a message, ends its turn and looks done; by the program that
		// runs here, and its own hook, never by any login text on the screen.
		atWork := harnessAtWork(hs, now, settledMs)
		a.noteHarnessHealth(render, prog, atWork)
		// And whether it is held back by its service's limit, from the same
		// rows (harnesslimit.go). A new reset time read off the same notice
		// is news for the record even when the state stays "limited".
		// When its hook last said a turn began: kept beside the state, as a
		// short turn's "done" overwrites its "working" before a read.
		// And when it said that turn ended: what a notice's reset time is
		// read against, and what says a turn begun at the limit was answered.
		// And what its hook said ended it: an error, in Stop's place.
		var turnAt, endAt time.Time
		var failure string
		if hs != nil {
			turnAt = hs.TurnAt
			if hs.State == "working" && hs.TS.After(turnAt) {
				turnAt = hs.TS // a hook too old to keep it
			}
			if hs.State != "working" {
				endAt, failure = hs.TS, hs.Failure
			}
		}
		a.noteTurn(turnAt)
		if a.noteHarnessLimit(harnessTail(stripANSI(render), harnessRowsFor(prog)), prog, atWork, turnAt, endAt, failure) {
			a.metaDirty.Store(true)
		}
		if prog != "" && hookSpokeIn(hs, fgAt) {
			hookSpoke[prog] = true
		}
		state, source := resolveAttn(screenState, attnHookFor(prog, render, hs), last, fgAt, idleMs,
			asking, attnLooksBusy(bottom), hookTurns[prog], hookSpoke[prog], attnEmptyBoxAtBottom(bottom),
			// An intro that takes the next key needs the person too, though
			// it never stops moving.
			agentActive && (attnPausedChooser(attentionProbeTail(render, attnPausedRows)) || attnIntroOnScreen(bottom)))
		if a.harnessDown() {
			// It cannot work at all: that is what to report, not what it
			// looked like it was doing when it took the message.
			state, source = harnessLoggedOut, "screen(login)"
		} else if limited, _ := a.harnessLimitedNow(); limited {
			state, source = harnessLimited, "screen(limit)"
		}
		a.setAttnState(state)
		next, ok := attnNextRead(now, lastChange, last, hs, fgPgrpSeen == 0 && a.term != nil)
		// And when the login state waits on a read to settle (harnessReadAt):
		// a screen that has gone still must still clear it.
		for _, t := range []time.Time{a.harnessReadAt(), a.harnessLimitReadAt()} {
			if t.After(now) && (!ok || t.Before(next)) {
				next, ok = t.Add(time.Millisecond), true
			}
		}
		if ok {
			at(next)
		}

		if enc != nil {
			_ = enc.Encode(attentionProbeSample{
				TS: now.UnixMilli(), FG: fg, Alt: alt, Source: source,
				IdleMs: idleMs, SettledMs: settledMs, State: state, Tail: tail,
			})
		}
	}
}

// attnNextRead is when a reading made at now goes out of date with nothing
// else happening — no output, no resize, no hook — or false if it stays
// true until one of those comes:
//   - a changing screen settles attnSettleMs after its last change;
//   - output may be followed by a program taking the foreground, which says
//     nothing (the shell echoes the command, then starts it), so it is read
//     again once that output has settled too;
//   - a hook's "working" stops being believed past its TTL, or once the
//     screen has been still for hookWorkingSilentMs;
//   - a console whose foreground cannot be asked (Windows) is read at
//     attnInterval, as its program is found among the shell's children.
func attnNextRead(now, lastChange, lastActivity time.Time, hs *session.HookState, blindForeground bool) (time.Time, bool) {
	var next time.Time
	soonest := func(t time.Time) {
		if t.After(now) && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	settle := time.Duration(attnSettleMs) * time.Millisecond
	soonest(lastChange.Add(settle))
	if !lastActivity.IsZero() {
		soonest(lastActivity.Add(settle))
	}
	if hs != nil && hs.State == "working" {
		soonest(hs.TS.Add(session.HookStateTTL))
		if !lastActivity.IsZero() {
			soonest(lastActivity.Add(hookWorkingSilentMs * time.Millisecond))
		}
	}
	if blindForeground {
		soonest(now.Add(attnInterval))
	}
	// A millisecond past the threshold, so the read lands after it, not on it.
	if next.IsZero() {
		return next, false
	}
	return next.Add(time.Millisecond), true
}

// hookWorkingSilentMs is how long a screen may stay completely still before a
// hook's "working" stops being believed.
const hookWorkingSilentMs = 90_000

// foregroundProgCache resolves the foreground PROGRAM — what a person would
// call the thing running there — once per (process group, command name), since
// on macOS it costs a fork.
type foregroundProgCache struct {
	pgrp       int
	comm, prog string
}

func (c *foregroundProgCache) resolve(pgrp int, comm string) string {
	if pgrp == c.pgrp && comm == c.comm {
		return c.prog
	}
	c.pgrp, c.comm, c.prog = pgrp, comm, foregroundProgram(pgrp, comm)
	return c.prog
}

// agentPrograms are the coding agents reminal knows by their command name.
//
// Being on this list is what tells reminal to read a session's SCREEN rather
// than its scrollback (see programScreenText). An agent that draws a TUI on the
// main screen — no alternate screen to give it away — reads as a plain terminal
// until it is named here, and `read_transcript` returns the stream it painted
// with instead of what the screen says.
var agentPrograms = map[string]bool{
	"claude": true, "cursor-agent": true, "codex": true, "gemini": true, "aider": true,
	"goose": true, "crush": true, "qwen": true, "opencode": true, "amp": true,
	"copilot": true, "droid": true, "cline": true, "kiro": true, "agy": true,
	"pi": true, "kilo": true,
	// The Cursor CLI's Grok Build: cursor-agent self-switches to a grok binary
	// (~/.grok/bin/agent-host), run as cursor-agent, agent, or grok (cursor-grok-switch).
	"grok": true, "agent-host": true,
}

// isAgentProgram reports whether a command name is a known coding agent.
func isAgentProgram(name string) bool { return agentPrograms[name] }

// ambiguousPrograms are agent names common enough to appear in a command line
// that has nothing to do with the agent. They are matched only as the program
// being run — the kernel's name for it, or the first argument — never as a path
// component or a later argument, where "pi" also means pi.py, ./pi, -m pi, and
// any directory somebody called pi. Reading one of those as an agent would put
// the wrong program on the machines list and start dumping a plain script's
// screen into read_transcript.
var ambiguousPrograms = map[string]bool{"pi": true}

// npmPackagePrograms are the npm packages agents ship in, by the folder their
// scripts live under, and the program each is. Unambiguous as a path
// component: no other program lives in node_modules/@qwen-code/qwen-code.
var npmPackagePrograms = map[string]string{
	"claude-code":     "claude",
	"qwen-code":       "qwen",
	"gemini-cli":      "gemini",
	"pi-coding-agent": "pi",
	"opencode-ai":     "opencode",
}

// foregroundProgram names the program behind a command name. The kernel's
// name is often not it: Node renames its main thread, so cursor-agent shows up
// as "MainThread", and other agents run as plain "node" or "python3". The
// command line says what was actually launched.
func foregroundProgram(pid int, comm string) string {
	if pid <= 0 || isLoginShell(comm) || isAgentProgram(comm) {
		return comm
	}
	if prog := programFromArgs(processArgs(pid), comm); prog != "" {
		return prog
	}
	return comm
}

// programFromArgs picks the program out of a command line: a known agent named
// anywhere in the first few arguments (as a file or as a directory on the way
// to one), else argv[0] when the kernel's name is meaningless.
func programFromArgs(args []string, comm string) string {
	if len(args) > 4 {
		args = args[:4]
	}
	for i, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		// Either separator, whatever the OS the record is read on.
		segs := strings.FieldsFunc(arg, func(r rune) bool { return r == '/' || r == '\\' })
		for _, seg := range segs {
			seg = strings.TrimSuffix(seg, filepath.Ext(seg))
			// On Windows npm's shim runs the package's own script —
			// …\@qwen-code\qwen-code\cli-entry.js — so the package folder
			// is where the program's name is; Unix's shim path ends in it.
			if p, ok := npmPackagePrograms[seg]; ok {
				return p
			}
			if !isAgentProgram(seg) {
				continue
			}
			if ambiguousPrograms[seg] && i != 0 {
				continue // a short name anywhere but argv[0] is probably a file
			}
			return seg
		}
	}
	if (comm == "" || comm == "MainThread") && len(args) > 0 {
		return filepath.Base(args[0])
	}
	return ""
}

// processArgs is a process's command line, each argument whole: /proc on
// Linux, the kernel's own copy on macOS and Windows (see processargs_*.go),
// ps elsewhere — where an argument with a space in it comes apart.
func processArgs(pid int) []string {
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		if err != nil {
			return nil
		}
		return strings.FieldsFunc(string(b), func(r rune) bool { return r == 0 })
	}
	if args, ok := processArgsNative(pid); ok {
		return args
	}
	out, err := exec.Command("ps", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return nil
	}
	return strings.Fields(string(out))
}

// hookSpokeIn says hook state hs was written in the agent run that began at
// fgAt (any run, when that is not known): its hook speaks in this run.
func hookSpokeIn(hs *session.HookState, fgAt time.Time) bool {
	return hs != nil && (fgAt.IsZero() || !hs.TS.Before(fgAt))
}

// noteForeground records the foreground command and, when it changes, flushes
// the session record — `claude` starting or exiting is what turns a terminal
// into an agent and back, and `reminal list` should see it within a tick.
// attnHookBackground is the background work the harness's own hook said it
// left running, when that can be believed: said at rest (a turn that begins
// says nothing of it, and a new one takes its place), by the harness in the
// foreground now and not one that has since exited. nil otherwise, or when
// the hook said nothing about it.
func attnHookBackground(agentActive bool, hs *session.HookState, fgAt time.Time) *session.Background {
	if !agentActive || hs == nil || hs.Background == nil || hs.State == "working" {
		return nil
	}
	if !fgAt.IsZero() && hs.TS.Before(fgAt) {
		return nil
	}
	return hs.Background
}

// noteShells records how many shells and subagents the harness still has
// running, the rest of its background work by kind (other), and what it has
// set to run later (sched), and flushes the record when any of it changes so
// `reminal list` sees it within a tick.
func (a *Agent) noteShells(n, agents int, other map[string]int, sched *session.Scheduled) {
	a.metaMu.Lock()
	changed := n != a.attnShells || agents != a.attnAgents || !maps.Equal(other, a.attnOther) || !sameScheduled(sched, a.attnScheduled)
	a.attnShells, a.attnAgents, a.attnOther, a.attnScheduled = n, agents, other, sched
	a.metaMu.Unlock()
	if !changed {
		return
	}
	a.metaDirty.Store(true)
	if a.metaKick != nil {
		select {
		case a.metaKick <- struct{}{}:
		default:
		}
	}
}

// noteForeground records the program in the foreground, and when it STARTED
// (attnFGAt): the kernel's start time of its process group's leader, when
// that can be read and it is not a shell, else now. A hook written before that program started is
// another program's word (resolveAttn) — but one written by the program that
// is still running is its own, however recently this process began watching.
// Taking "now" there made every hook stale after a restart of reminal itself,
// and the screen's guess stood in for the harness's word indefinitely.
func (a *Agent) noteForeground(fg string, pgrp int) {
	a.metaMu.Lock()
	prev := a.attnFG
	changed := fg != a.attnFG
	if _, was := resumers[a.attnFG]; changed && was {
		if _, still := resumers[fg]; !still {
			a.agentGoneAt = time.Now() // see typedToQuit
		}
	}
	if changed && a.attnFG != "" {
		a.attnPrevFG = a.attnFG
	}
	a.attnFG = fg
	if changed {
		a.attnFGAt = time.Now()
		// Not for a shell: a harness that exited leaves its login shell in the
		// foreground, which started before the harness wrote its last hook —
		// that hook must read as another program's, not the shell's.
		if t, ok := session.ProcStartTime(pgrp); ok && pgrp > 0 && fg != "" && !isLoginShell(fg) && t.Before(a.attnFGAt) {
			a.attnFGAt = t
		}
	}
	a.metaMu.Unlock()
	if !changed {
		return
	}
	a.noteAgentVersion(fg, pgrp) // what version the agent now in front is (hookheal.go)
	a.healHooksFor(prev, fg)     // its hooks as its version can run them (hookheal.go)
	a.sayHealed(fg)              // what reminal's start added, said at the shell's prompt
	// An agent came to the front, or left it: its restore record says so
	// now, not at the next timed save — a machine that goes down seconds
	// after an agent started must still bring the agent back.
	if isResumer(prev) || isResumer(fg) {
		a.saveRestoreSoon(a.saveRestore)
	}
	a.metaDirty.Store(true)
	if a.metaKick != nil {
		select {
		case a.metaKick <- struct{}{}:
		default:
		}
	}
}

// setAttnState stores the state and, on a change, marks the record dirty and
// kicks an immediate meta-flush (same pattern as commitOscCwd) so `reminal list`
// reflects the new state within ~a tick instead of at the next slow flush.
func (a *Agent) setAttnState(state string) {
	if state == "done" || state == harnessLimited {
		// Before the state is written, and so before anything reads it
		// (a flush, the viewer's held keys): a no-op once taken.
		a.noteRestBase()
	}
	a.metaMu.Lock()
	changed := state != a.attnState
	a.attnState = state
	if changed {
		a.attnSince = time.Now()
		if state == "working" {
			a.attnTurnAt = a.attnSince
			a.noteFirstTurnLocked(a.attnSince)
		}
	}
	a.metaMu.Unlock()
	if !changed {
		return
	}
	a.metaDirty.Store(true)
	if a.metaKick != nil {
		select {
		case a.metaKick <- struct{}{}:
		default: // a kick is already pending — coalesce
		}
	}
	// Push the new state straight to the connected viewer so the pill for the
	// session it's watching updates immediately, instead of trailing the fleet
	// view's slower directory poll. On its own goroutine — gatherHostInfo
	// samples the machine and must not stall the detector tick. No-op when
	// there's no viewer.
	go a.pushHostInfo()
}

// resolveAttn decides the state a session reports, combining the screen verdict
// with the harness's own hook report. The hook is precise about WHAT happened;
// the screen and the output stream are the evidence of what is happening NOW,
// and they correct the hook where it cannot see:
//
//   - A resting hook state (input/done) claims the agent STOPPED. Terminal
//     output arriving well after that hook fired disproves it — the agent
//     resumed and the hook never said so. That is the gap no harness covers:
//     answering an in-chat question (AskUserQuestion, a tool permission)
//     continues the SAME turn without firing UserPromptSubmit, so "input" would
//     otherwise stick until Stop or the 15-minute TTL, showing "needs you" over
//     a session that is busily working. Output-after-hook needs no screen
//     inspection, so it is the one invalidator that also works on Windows, where
//     the foreground detector is blind. It is safe because an agent that is
//     genuinely waiting emits nothing — its prompt is painted and sits still, so
//     lastActivity freezes; attnHookGrace covers that prompt being drawn.
//
//   - A prompt visible on a settled screen beats a "done" hook. Claude Code
//     fires Stop (→ done) when it yields for a question, since it has no
//     distinct "I'm asking you" event — so the hook alone reads "done" while
//     you are in fact being asked to choose.
//
// source is for the probe log only; it names which signal decided.
//
// turnsByHook says the harness in front reports each turn's start by its own
// hook (hookTurns). For one that does, output after it said "done" or
// "needs you" is not a turn resuming: a turn comes with its "working", or
// shows on the busy footer. Its screen moves at rest all the same — a viewer
// connecting or resizing makes it repaint, its footer swaps one tip or
// notice for another — and each move read as "working", then "done": a turn
// nobody took, filed for review.
func resolveAttn(screenState string, hs *session.HookState, lastActivity, fgAt time.Time, idleMs int64,
	promptOnScreen, busyOnScreen, turnsByHook, spokeHere, restOnScreen, pausedPrompt bool) (state, source string) {
	state, source = screenState, "screen"
	switch {
	case hs == nil:
	case !fgAt.IsZero() && hs.TS.Before(fgAt):
		// Written by a harness that has since exited; the one running now has
		// not said anything yet. A "working" left behind by a turn that died
		// (a failed login, a crash) held every message for this session until
		// the TTL ran out.
		//
		// Not said anything yet is itself a state, though, for a harness
		// whose hook marks each turn's start and has spoken in this session
		// before (spokeHere): it has had no turn. Its screen still moves —
		// it draws itself as it starts, and repaints at rest — and each move
		// read as "working", then "done": a turn nobody took, filed for
		// review, over and over, in a session where a second copy of the
		// harness was started and left at its prompt. Its first turn comes
		// with its own "working", or shows on the busy footer (below).
		if turnsByHook && spokeHere && screenState == "working" {
			state, source = "done", "screen(no turn yet)"
		}
	case hs.State == "working" && time.Since(hs.TS) > session.HookStateTTL:
		// A turn longer than this would have said something since. A resting
		// state (done, input) has no such limit: the harness that wrote it is
		// still the one in the foreground (above), and at rest it says nothing
		// more for as long as it is left there.
	case hs.State == "working" && idleMs > hookWorkingSilentMs:
		// A working harness animates; this screen has not moved at all. Its
		// "done" never came — believe the screen.
	default:
		state, source = hs.State, "hook"
		if !turnsByHook && (hs.State == "input" || hs.State == "done") && lastActivity.After(hs.TS.Add(attnHookGrace)) {
			state, source = screenState, "screen(resumed)"
			if state == "" {
				// No screen verdict (a bare-shell read, or Windows where the
				// foreground cannot be seen). Output is still arriving, so the one
				// thing we know is that something is running.
				state, source = "working", "output(resumed)"
			}
		}
	}
	// A harness settled at its own empty input box is at rest, whatever its
	// hook last said. A question or an approval dismissed with Esc ends the
	// turn by an interrupt, and Claude Code fires no Stop for an interrupt:
	// nothing after the question's "needs you" says the turn ended, and an
	// idle notice a minute later says "needs you" again. So "input" stayed
	// with nobody being asked anything, every message for the session held
	// back. The screen settles on the empty box (a chooser or an approval is
	// drawn in its place; a cue below it is a question, asking), with nothing
	// running: done, read just as a "done" hook over the same screen is. Past
	// attnHookGrace only: the box may be the question's own, not drawn yet.
	if state == "input" && source == "hook" && restOnScreen && screenState == "done" && !promptOnScreen && !busyOnScreen &&
		hs != nil && time.Since(hs.TS) > attnHookGrace {
		state, source = "done", "screen(at rest)"
	}
	// A prompt visible on screen wins over a "done" hook. Claude Code fires
	// Stop (→ done) when it yields for an AskUserQuestion or ends a turn on a
	// question — there's no distinct "I'm asking you" event — so the hook
	// alone reads "done" while you are actually being asked to choose. Only
	// the BOTTOM of the screen may overrule it: a chooser sits at the prompt,
	// while rows of transcript above it are full of agents discussing
	// approvals in prose.
	if state == "done" && source == "hook" && screenState == "input" && promptOnScreen {
		state, source = "input", "hook+screen"
	}
	// A harness that says, at the bottom of its screen, how to interrupt it
	// is mid-turn, whatever else has been read. Claude Code fires Stop (→
	// done) as soon as its words end, before a tool it called has finished —
	// and a long tool call may draw nothing for a while, so neither the hook
	// nor the screen's stillness says "working". The footer does.
	//
	// So does one answered at a permission prompt and carrying on: no hook
	// marks that, and the hook stays at "needs you" until the turn's Stop —
	// unless a prompt is still on screen, which is the question itself.
	if (state == "done" || (state == "input" && source == "hook" && !promptOnScreen)) && busyOnScreen {
		state, source = "working", "screen(busy)"
	}
	// A chooser the model put up while it is paused — its safeguards flagged
	// the message, or it is between automatic retries — needs the person,
	// whatever else has been read. The turn never ended (no Stop fires while
	// it waits on the person), so the hook can still read "working"; and the
	// "Waiting for API response · will retry in …" spinner Claude Code draws
	// under the chooser keeps the screen moving, so the screen reads "working"
	// too. The chooser outranks both — only the person can answer it. A real
	// auto-retry clears the chooser on its own, and this falls away with it.
	if pausedPrompt {
		state, source = "input", "screen(paused)"
	}
	return state, source
}

// attnCancelMarks are the rows a CLI ends a turn with when the person
// cancels it, by the program name in front. Its hook says nothing of a
// cancelled turn (Gemini CLI fires no AfterAgent for one, Copilot CLI no
// agentStop), so the "working" its turn began with stays, and the session
// read as working for hookWorkingSilentMs after it had stopped; or the
// "needs you" a question it asked wrote, dismissed with Esc, stays for as
// long as it is left there.
var attnCancelMarks = map[string]attnCancel{
	// Gemini CLI 0.74.1 (testdata/harness-screens/gemini-cancelled-80.txt,
	// gemini-permission-esc-80.txt).
	"gemini": {mark: "ℹ Request cancelled."},
	// Copilot CLI 1.0.129 (testdata/harness-screens/copilot-cancelled-80.txt).
	"copilot": {mark: "● Operation cancelled by user", place: true},
	// Qwen Code 0.30.6 (testdata/harness-screens/qwen-permission-esc-80.txt).
	"qwen": {tool: true},
}

// attnCancel is a CLI's cancel mark; whether it draws its location row (the
// folder it works in) between the conversation and its input box (place);
// and whether a question it asked, dismissed, leaves the tool it asked
// about marked cancelled as its last row, "- " before the tool's name
// (tool). That row says only that the tool did not run: it ends the turn
// only while the hook says the turn asked (a turn may go on past a
// cancelled tool).
type attnCancel struct {
	mark        string
	place, tool bool
}

// attnToolCancelled says a row is a tool's, marked cancelled: "- ", then
// the tool's name, capitalised ("- Shell touch notes.txt").
func attnToolCancelled(t string) bool {
	rest, ok := strings.CutPrefix(t, "- ")
	if !ok {
		return false
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return unicode.IsUpper(r)
}

// attnHookFor is the hook state to read the screen with: hs, or, where hs
// says a turn is under way or asks the person something, and the screen
// shows that turn cancelled (attnTurnCancelled), the turn ended. A question
// dismissed with Esc cancels the turn it was asked in.
func attnHookFor(prog, render string, hs *session.HookState) *session.HookState {
	if hs == nil || (hs.State != "working" && hs.State != "input") || !attnTurnCancelled(prog, attentionProbeTail(render, attnTailRows), hs.State == "input") {
		return hs
	}
	ended := *hs
	ended.State = "done"
	return &ended
}

// attnTurnCancelled reports whether the last row of the conversation, the
// one right above the input box's top rule, is prog's cancel mark. Only
// blank rows, the box's own hint ("? for shortcuts") and the CLI's location
// row (attnCancel.place) may sit between them: a message sent since is
// echoed there, and a turn under way draws its spinner there. A row's
// sidebar edge ("┃", Copilot CLI's) is not its words. asked: the hook says
// the turn asked the person something.
func attnTurnCancelled(prog, tail string, asked bool) bool {
	c, ok := attnCancelMarks[prog]
	if !ok {
		return false
	}
	rows := strings.Split(stripANSI(tail), "\n")
	box := len(rows) - 1
	for box >= 0 && !attnIsRule(rows[box]) {
		box--
	}
	// A box drawn between two rules (Copilot CLI's): its top one.
	if box >= 2 && attnPromptRow(rows[box-1]) && attnIsRule(rows[box-2]) {
		box -= 2
	}
	for i := box - 1; i >= 0; i-- {
		switch t := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(rows[i]), "┃")); {
		case t == "" || t == "? for shortcuts":
			continue
		case c.place && i == box-1:
			continue // its location row
		case c.mark != "" && t == c.mark, c.tool && asked && attnToolCancelled(t):
			return true
		default:
			return false
		}
	}
	return false
}

// hookTurns are the harnesses whose own hook marks the start of every turn
// (`reminal integrate`: Claude Code's and Qwen's UserPromptSubmit, Gemini's
// BeforeAgent, Antigravity's PreInvocation, OpenCode's plugin, and Kilo's,
// the same), by the program name in front.
var hookTurns = map[string]bool{"claude": true, "opencode": true, "kilo": true, "qwen": true, "gemini": true, "agy": true}

// attnBusyCues are lowercase substrings a harness draws at the bottom of its
// screen only while a turn is running. Claude Code's footer reads "esc to
// interrupt" from the prompt's submission to its Stop; at rest the same
// footer has no such words. Matched the way attnLooksLikePrompt matches —
// as text, with the styling and the spaces taken out.
var attnBusyCues = []string{"esc to interrupt", "ctrl+c to interrupt", "to run in background"}

// attnShellPattern finds a harness's count of the shells it still has running.
//
// Claude Code puts it in the footer as "· 1 shell" / "· 4 shells", and keeps it
// there after the turn has ended — which is the case worth reporting, since the
// hook says done while the work carries on. The leading separator is what makes
// this safe to match: transcripts are full of "Ran 2 shell commands", which is a
// count of commands already finished and means the opposite.
var attnShellPattern = regexp.MustCompile(`·\s*([0-9]+)\s*shells?\b`)

// attnFooter is the harness's footer at the bottom of the screen: the rows
// under its input box. The count is read there and nowhere above: what the
// agent wrote above its prompt — a turn's summary "· 1 shell still running"
// long after that shell ended, a status line "● Status · 3 shells · all
// green" — kept a session that had stopped reading as working on its shells
// for half an hour. The box is only one whose rules are seen as one (a
// prompt row just under its top rule, attnBoxBottom): a rule the agent drew
// in its own output — a markdown "---" rendered as dashes — is not one.
// tail may be taller than the footer and the box together (attnTailRows);
// with no box seen in it, its last attnPromptRows rows, as before.
func attnFooter(tail string) string {
	rows := strings.Split(strings.TrimRight(tail, "\n"), "\n")
	if i := attnBoxBottom(rows); i >= 0 {
		return strings.Join(rows[i+1:], "\n")
	}
	if len(rows) > attnPromptRows {
		rows = rows[len(rows)-attnPromptRows:]
	}
	return strings.Join(rows, "\n")
}

// attnBoxRows is the most rows an input box takes between its rules (a long
// line typed in wraps).
const attnBoxRows = 12

// attnBoxBottom is the row of the lowest input box's bottom rule: a rule row
// with another above it, within attnBoxRows, the row under that one a
// prompt's ("❯", or ">" as older versions draw it); -1 when there is none.
func attnBoxBottom(rows []string) int {
	for i := len(rows) - 1; i > 0; i-- {
		if !attnRuleRow(rows[i]) {
			continue
		}
		for j := i - 1; j >= 0 && i-j <= attnBoxRows+1; j-- {
			if attnRuleRow(rows[j]) {
				if j+1 < i && attnPromptRow(rows[j+1]) {
					return i
				}
				break
			}
		}
	}
	return -1
}

// attnRuleRow says whether a row is an input box's rule: box-drawing dashes
// across it, or a rounded box's top or bottom (╭──╮, ╰──╯) with its corners.
func attnRuleRow(row string) bool {
	r := strings.TrimSpace(stripANSI(row))
	if utf8.RuneCountInString(r) < 10 {
		return false
	}
	r = strings.TrimRight(strings.TrimLeft(r, "╭╰"), "╮╯")
	return r != "" && strings.Trim(r, "─━") == ""
}

// attnPromptRow says whether a row is an input box's first: its prompt,
// inside a rounded box's side (│) where it has one.
func attnPromptRow(row string) bool {
	r := strings.TrimSpace(stripANSI(row))
	r = strings.TrimSpace(strings.TrimPrefix(r, "│"))
	return strings.HasPrefix(r, "❯") || strings.HasPrefix(r, ">")
}

// attnShellsOnScreen is the count of shells still running a screen's footer
// shows (attnShellCount), its input box looked for in the taller tail: a box
// of a few rows (a long line typed in wraps) over a footer of a few does not
// fit in the prompt rows, and what was typed in the box was read as the
// footer's count.
func attnShellsOnScreen(agentActive bool, render string) int {
	return attnShellCount(agentActive, attentionProbeTail(render, attnTailRows))
}

// attnShellCount reads that count off the harness's footer, or 0.
//
// agentActive is what makes the reading trustworthy, and it is not a detail: a
// count is only as live as the program that drew it. When a harness exits, its
// last footer stays in the scrollback until something scrolls past it, so a
// session sitting back at its own shell would go on reporting the shells the
// dead harness had — the stuck pill again, in the count instead of the state.
// No agent in the foreground, no count, whatever is still painted.
func attnShellCount(agentActive bool, tail string) int {
	if !agentActive {
		return 0
	}
	t := strings.ToLower(stripANSI(attnFooter(tail)))
	// By match position, not by searching for the matched text: two matches can
	// render the identical string, and looking the text up again finds the first
	// one every time. A footer under a decoy of the same shape was read against
	// the decoy's suffix and thrown away, leaving the session with no count.
	for _, loc := range attnShellPattern.FindAllStringSubmatchIndex(t, -1) {
		// "· 2 shell commands" would be a report of finished work, not of work
		// still running; the footer never says that, but a transcript line ending
		// in the same shape could.
		if strings.HasPrefix(strings.TrimSpace(t[loc[1]:]), "command") {
			continue
		}
		if n, err := strconv.Atoi(t[loc[2]:loc[3]]); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// attnLooksBusy reports whether the bottom of the screen says a turn is
// running.
func attnLooksBusy(tail string) bool {
	t := strings.ToLower(stripANSI(tail))
	flat := strings.Join(strings.Fields(t), "")
	for _, cue := range attnBusyCues {
		if strings.Contains(t, cue) || strings.Contains(flat, strings.ReplaceAll(cue, " ", "")) {
			return true
		}
	}
	return false
}

// classifyAttn maps the raw signals to an attention state:
//   - ""        nothing running in the foreground (a bare shell) — no badge
//   - "working" the foreground program's screen is actively changing
//   - "input"   the screen has settled on an approval/question prompt
//   - "done"    the screen has settled with no prompt cue
//
// agentActive is "a program (agent) is in the foreground" — see the caller.
func classifyAttn(agentActive bool, tail string, settledMs int64) string {
	if !agentActive {
		return ""
	}
	if settledMs < attnSettleMs {
		return "working"
	}
	if attnLooksLikePrompt(tail) {
		return "input"
	}
	return "done"
}

// classifyAttnFor is classifyAttn for the program prog, in front for sinceFG,
// drawn already (its prompt seen since it came to the front) or not: a
// screen without its prompt is not done. Before it has drawn, that is prog
// still starting, for at most attnStartCap; then the screen is read as any
// program's (one that never draws, hung, is not "at work" for ever). Once it
// has drawn, a screen without its prompt is a dialog over it (the model
// list, the command menu): at work, and nothing is typed into it.
func classifyAttnFor(prog string, agentActive bool, tail string, settledMs int64, sinceFG time.Duration, drawn bool) string {
	st := classifyAttn(agentActive, tail, settledMs)
	if st == "done" && !attnPromptDrawn(prog, tail) && (drawn || sinceFG < attnStartCap) {
		return "working"
	}
	return st
}

// attnStartCap is how long a program in attnPromptMarks may take to draw its
// prompt before its screen is read as any program's. OpenCode starting on a
// quarter of a CPU took 20 to 35 s; this is several times that.
const attnStartCap = 2 * time.Minute

// attnPromptMarks are, by program, a row its screen has whenever it is at its
// prompt: for agents that sit a long while before they draw anything. OpenCode
// starting on a small machine (a quarter of a CPU) leaves the screen as the
// shell left it for 20 to 35 s, its command line the last row — settled, so
// read as done — and keys typed then are lost: a message sent it then was
// never seen. Its prompt box ends in a row of its own ("╹▀▀▀…"), in its home
// view and in a conversation, at any width. Its dialogs (the model list, the
// command menu) are drawn over that row: it reads as at work while one is
// open, and nothing is typed into it.
var attnPromptMarks = map[string]*regexp.Regexp{
	"opencode": regexp.MustCompile(`(?m)^\s*╹▀{8,}`),
	"kilo":     regexp.MustCompile(`(?m)^\s*╹▀{8,}`), // OpenCode's fork: the same box
}

// attnPromptDrawn reports whether prog's screen shows it at its prompt, as far
// as its mark tells (always, for a program with none).
func attnPromptDrawn(prog, tail string) bool {
	re := attnPromptMarks[prog]
	return re == nil || re.MatchString(stripANSI(tail))
}

// attnDialogMarks are, by program, the shape of a question of its own, read
// on the whole screen: one may be drawn over its conversation, mid-screen,
// with its input box still drawn at the bottom, above the rows read for a
// prompt (attnPromptRows) and with the box below it read as at rest.
//
// Codex's choosers: options, the one under the cursor marked "› 1." or
// "› 2.", and under them a hint "enter <what> · esc <what>". "Resume paused
// goal?" (a thread whose goal was paused, resumed) is drawn over the rows of
// its conversation, so other text may be left of each row, and its hint is
// "enter select · esc back". It read as done, and a line said by voice was
// typed into it: the Return picked "1. Resume goal", and the goal ran turns
// on its own. "Update available" at its start ("enter continue · esc skip")
// is at the bottom, but no cue knew "›" or its hint: the Return would pick
// "1. Update now". A row of Codex's own conversation starts with "›" only
// for a message the person sent, never with such a hint under it.
var attnDialogMarks = map[string]*regexp.Regexp{
	"codex": regexp.MustCompile(`(?m)(?:^|\s\s)› [0-9]+\. .*\n(?:.*\n){0,12}?(?:.*\S\s\s)?\s*enter [a-z]+ · esc [a-z]+\s*$`),
}

// attnDialogOnScreen reports whether prog's screen shows a question of its
// own drawn over its conversation (attnDialogMarks).
func attnDialogOnScreen(prog, render string) bool {
	re := attnDialogMarks[prog]
	return re != nil && re.MatchString(stripANSI(render))
}

// attnPausedChooser reports whether the screen shows a chooser the model put up
// while paused: one of attnPausedAnchors, with a chooser (a marked numbered
// option and at least one more numbered option) in the rows a prompt can be in.
// This "needs you" state has to outrank the "Waiting for API response · will
// retry in …" spinner Claude Code draws below the chooser — which keeps the
// screen moving so it would otherwise read as working — and a hook still at
// "working" because the turn is blocked on the person.
//
// Only attnPromptRegion's rows are read — the chooser, or the footer under an
// input box, never the box's own line or the transcript above it — so a lead
// quoting a paused screen above a session's idle box is not taken for one, and
// a number typed into the box under "Session paused. Start typing to resume" is
// not an option. A chooser is two or more numbered choices, which the box's one
// line is not; the anchor on its own (prose, a quote) is not enough.
func attnPausedChooser(tail string) bool {
	region := attnPromptRegion(tail)
	if !attnChooserRows(strings.Split(region, "\n")) {
		return false
	}
	flat := attnFlat(region)
	for _, a := range retryPausedAnchors {
		if strings.Contains(flat, a) {
			return true
		}
	}
	return false
}

// attnChooserRows reports whether rows hold a chooser: a marked option (the
// caret ❯/›/> then a number, as Claude Code draws the highlighted choice) and
// at least one more numbered option in all. An input box's own line, even with
// a number typed into it ("❯ 1. …"), is one option alone, never a chooser; a
// bare caret or a single numbered line in prose is not a chooser either.
func attnChooserRows(rows []string) bool {
	options, marked := 0, false
	for _, r := range rows {
		l := attnInputLine(r)
		if l == "" {
			continue
		}
		if rest, ok := attnCutCaret(l); ok {
			if attnOptionRe.MatchString(rest) {
				options, marked = options+1, true
			}
			continue
		}
		if attnOptionRe.MatchString(l) {
			options++
		}
	}
	return marked && options >= 2
}

// attnCutCaret strips a chooser caret (❯/›/>) from the front of a row, reporting
// whether one was there and what follows it (trimmed).
func attnCutCaret(l string) (string, bool) {
	for _, m := range []string{"❯", "›", ">"} {
		if rest, ok := strings.CutPrefix(l, m); ok {
			return strings.TrimSpace(rest), true
		}
	}
	return "", false
}

// attnReadScreen is what the screen says: the state (classifyAttnFor, on its
// last rows) and whether a question is on it (the bottom rows, and a dialog
// drawn above them, which also makes a settled screen "input").
func attnReadScreen(prog string, agentActive bool, render string, settledMs int64, sinceFG time.Duration, drawn bool) (state string, asking bool) {
	state = classifyAttnFor(prog, agentActive, attentionProbeTail(render, attnTailRows), settledMs, sinceFG, drawn)
	dialog := agentActive && attnDialogOnScreen(prog, render)
	if state == "done" && dialog {
		state = "input"
	}
	return state, dialog || attnLooksLikePrompt(attentionProbeTail(render, attnPromptRows))
}

// attnPromptCues are lowercase substrings that mark a screen asking the user to
// act — tool/permission approvals and interactive questions across harnesses.
// Kept deliberately small and data-like so a harness UI change is a one-line fix.
// Every cue has to be PROMPT-SHAPED, not a word a prompt might use. Bare
// "confirm" matched "this just confirms the build is green" in an agent's own
// prose, and bare "approve" matched "Approve only what the task requires" in
// text it was reading — so a session that had plainly finished sat there
// reading "needs you". Agents talk about approvals constantly; only the shape
// of an actual question can be trusted.
var attnPromptCues = []string{
	"(y/n)", "[y/n]", "y/n)", "yes/no", "(y)",
	"do you want to", "would you like to", "allow this", "approve?", "approve this",
	// Claude Code 2.1.335 asks this when a command-check hook can't rewrite a
	// command on a cloud session; specific enough not to catch prose.
	"approve the command as written?",
	// Claude Code 2.1.336 draws a link/app-launch permission whose subtext
	// ends "… so only you can approve it." (its app-launch wording,
	// "… approve this launch.", is caught by "approve this"). The "so …"
	// clause is the permission's own; an agent recounting an approval rarely
	// leads a sentence with it.
	"so only you can approve",
	// Codex 0.175.0: a turn that failed and waits for R to try it again, and
	// a conversation another session holds, which waits for the person to
	// close that session or start a new one.
	"request interrupted. press r to retry",
	"close the other session and retry, or start a new conversation",
	"needs your permission", "permission to use", "permission to run",
	"proceed?", "continue?", "confirm?", "press enter", "press any key",
	"waiting for your", "1. yes", "1) yes", "❯ 1.", "> 1.",
	// Claude Code's interactive choosers (AskUserQuestion, permission prompts)
	// carry these footer hints under a numbered/❯ option list. NOT "esc to
	// interrupt" — that's the WORKING spinner's footer, not a prompt.
	"enter to select", "esc to cancel",
	// cursor-agent's approval prompt. It has no lifecycle hooks, so the screen
	// is the ONLY signal it gives, and none of the cues above appear on it —
	// which made a session stuck on this read as "done". NOT "run everything":
	// that is also the label of its yolo mode, printed in the footer of every
	// screen, so a session launched with -f read as stuck from its first second.
	"run this command?", "run (once)", "not in allowlist", "(esc or n)",
	// Gemini CLI's first screen in a folder it has not seen: whether to trust
	// it, a choice only the person can make (its options are marked "●", not
	// "❯", so no cue above matched and the session read as done). By its
	// question, and by its first choice, which stays in the rows read when
	// the question has scrolled above them.
	"do you trust the files in this folder?", "1. trust folder (",
	// Claude Code's first screen on a machine it has not run on: its theme
	// picker ("Let's get started. Choose the text style…"), a choice only the
	// person can make. Its options sit above a dashed preview, so the only
	// row under that last rule is the preview's own footer, matched by its
	// hint: shown by the theme picker alone (its /theme command's too, which
	// asks the same of the person), whether the highlighting is on or off.
	"(ctrl+t to disable)", "(ctrl+t to enable)",
	// Claude Code 2.1.353 words that footer "↑/↓ to navigate · enter to
	// continue · ctrl+t to disable highlighting".
	"ctrl+t to disable highlighting", "ctrl+t to enable highlighting",
	// goose's tool approval ("Goose would like to call the above tool, do
	// you allow?"), its question above the bottom rows, under it its
	// choices "|" led, the one the cursor is on marked "> ": by the marked
	// choice with its neighbour, wherever a key has moved the cursor. A
	// table or list of the same words has no "> " in it.
	"|  > allow (allow the tool call once)", "|    allow\n|  > always allow",
	"|    always allow\n|  > deny", "|    deny\n|  > cancel",
	// Kiro CLI 3.6: a tool waiting for approval ("{tool} requires
	// approval"), by the footer of its dialog, whose keys only that dialog
	// lists; and its lettered chooser, by its rows as it letters them. Kiro
	// has no hooks: the screen is all it says.
	// The footer's separator follows the glyphs Kiro is set to draw with:
	// "·" as it comes, "." in ASCII, "|" in plain.
	"y approve · n deny · t trust", "y approve . n deny . t trust", "y approve | n deny | t trust",
	"y allow once · n deny once · t create allow rule · d create deny rule",
	"y allow once . n deny once . t create allow rule . d create deny rule",
	"y allow once | n deny once | t create allow rule | d create deny rule",
	"(a) approve once", "(a) approve all pending", "(x) stop task run",
}

// attnIntroCues are the hints of a first-start intro drawn over the whole
// screen that takes the next key (pi 1.9.1): Enter signs up, Escape
// returns, any other key is lost. It animates until a key comes, so the
// screen never settles: it read as working, and a line said by voice was
// typed into it, its words lost and its Return starting the sign-up. The
// sign-up hint is not drawn once signed up; the other always is.
var attnIntroCues = []string{"enter to sign up", "escape to return"}

// attnIntroOnScreen reports whether the bottom rows show such an intro.
func attnIntroOnScreen(tail string) bool {
	low := attnFlat(stripANSI(attnPromptRegion(tail)))
	for _, cue := range attnIntroCues {
		if strings.Contains(low, attnFlat(cue)) {
			return true
		}
	}
	return false
}

// The screen is read as text: the render carries its styling, and Claude
// Code's trust-this-folder dialog reads "\x1b[38;5;246mEsc\x1b[m
// \x1b[38;5;246mto…" — no cue matched it, the session read as done, and a
// message typed into it confirmed "No, exit". Matched with whitespace
// removed from both, too: some screens draw the spaces as cursor moves.
//
// Only the harness's own question counts, not its conversation. A harness at
// rest draws its empty input box at the bottom (attnPromptRegion), and every
// row above that box is what the agent said — "press Enter once the typed
// text appears", "do you want to…" — so the cues are looked for below it
// only. A chooser or a permission prompt replaces the box, and is read whole.
func attnLooksLikePrompt(tail string) bool {
	region := stripANSI(attnPromptRegion(tail))
	low := attnFlat(region)
	for _, cue := range attnPromptCuesFlat {
		if strings.Contains(low, cue) {
			return true
		}
	}
	if attnIntroOnScreen(tail) {
		return true
	}
	return attnHintChooser(region)
}

// attnHintChooser reports whether region ends in a chooser read by its shape:
// a ❯-marked option, and under it, as the last rows, a row or more of its key
// hints (attnHintRow).
//
// Claude Code 2.1.341 started with permissions.defaultMode "acceptEdits"
// (or "plan", or "default") asks first "Make auto mode your default
// permission mode?": a paragraph, "❯ Yes, set auto mode as my default
// permission mode" / "No, keep accept edits", and under them "enter to
// confirm · esc to decline". None of attnPromptCues is on it (its options are
// not numbered), so a session waiting on it read as done, and a Return
// typed into it would have answered Yes. A key it drops is answered with a
// row "Not answered yet · ↑/↓ to choose · esc to decline". Read by shape, so
// a question it asks the same way with other words is one too.
//
// Rows, not words: the hints must be a row of their own, made of hint
// segments only, at the bottom of what is read, under a marked option. An
// agent quoting them in a sentence ("the footer says enter to confirm · esc
// to decline") has other words in its row, and is above the input box in any
// case (attnPromptRegion); a quoted hint row with no option over it is not a
// chooser either.
func attnHintChooser(region string) bool {
	rows := strings.Split(strings.TrimRight(region, "\n"), "\n")
	end := len(rows)
	for end > 0 && attnInputLine(rows[end-1]) == "" {
		end--
	}
	hints := end
	for hints > 0 && attnHintRow(attnInputLine(rows[hints-1])) {
		hints--
	}
	if hints == end {
		return false
	}
	for _, r := range rows[:hints] {
		if rest, ok := attnCutCaret(attnInputLine(r)); ok && rest != "" {
			return true
		}
	}
	return false
}

// attnHintRow says whether a row is a chooser's key hints: segments split by
// " · " (or the wide gaps some rows are drawn with), each "<key> [to] <verb>"
// or "not answered yet", one at least of them a chooser's own
// (attnChooserHints). "esc to interrupt" is the working spinner's, never a
// chooser's: a row with it is not one.
func attnHintRow(l string) bool {
	l = strings.ToLower(strings.TrimSpace(l))
	if l == "" {
		return false
	}
	own := false
	for _, part := range strings.Split(l, "·") {
		for _, seg := range attnHintGap.Split(strings.TrimSpace(part), -1) {
			seg = strings.TrimSpace(seg)
			if !attnHintSegment.MatchString(seg) || strings.HasSuffix(seg, " interrupt") {
				return false
			}
			for _, h := range attnChooserHints {
				own = own || seg == h
			}
		}
	}
	return own
}

var (
	attnHintGap     = regexp.MustCompile(`\s{2,}`)
	attnHintSegment = regexp.MustCompile(`^(?:(?:enter|esc|tab|space|↑/↓|↑↓|←/→)(?: to)? [a-z]+|not answered yet)$`)
	// attnChooserHints are the hints only a chooser draws (Claude Code
	// 2.1.341's yes/no question).
	attnChooserHints = []string{"enter to confirm", "esc to decline", "↑/↓ to choose", "↑/↓ choose", "not answered yet"}
)

// attnPromptRegion is the part of the screen's bottom rows a prompt can be
// in. When they end in a harness's own input box — Claude Code's
// "────" / "❯ …" / "────", Gemini's "╭──╮" / "│ > … │" / "╰──╯" — the agent
// is waiting at its prompt, and only the rows below the box (its footer) are
// returned; the rows above are the agent's own words. A box whose top rule
// has scrolled out of the rows still counts when its prompt line is empty.
// Anything else — no box, a chooser drawn instead of one — comes back whole.
func attnPromptRegion(tail string) string {
	rows := strings.Split(stripANSI(tail), "\n")
	last := -1
	for i := len(rows) - 1; i >= 0; i-- {
		if attnIsRule(rows[i]) {
			last = i
			break
		}
	}
	if last <= 0 {
		return tail
	}
	footer := strings.Join(rows[last+1:], "\n")
	// The box's prompt line, just above its bottom rule: empty, the box is
	// at rest even if its top rule is out of view.
	if attnIsEmptyInput(rows[last-1]) {
		return footer
	}
	for top := last - 1; top >= 0 && last-top <= attnInputBoxRows; top-- {
		if attnIsRule(rows[top]) {
			if top+1 < last && attnIsInputLine(rows[top+1]) {
				return footer
			}
			break
		}
	}
	return tail
}

// attnInputBoxRows bounds how tall an input box with text typed into it is
// taken to be.
const attnInputBoxRows = 8

// attnIsRule: a row drawn as a horizontal line (box-drawing characters, at
// least a few of them, and nothing else).
func attnIsRule(row string) bool {
	n := 0
	for _, r := range strings.TrimSpace(row) {
		switch r {
		case '─', '━', '═', '╌', '╍', '┄', '┅', '-':
			n++
		case '╭', '╮', '╰', '╯', '┌', '┐', '└', '┘':
		default:
			return false
		}
	}
	return n >= 8
}

// attnInputLine strips what frames an input line: a box's side bars, spaces
// (non-breaking ones too).
func attnInputLine(row string) string {
	return strings.TrimSpace(strings.Trim(strings.ReplaceAll(row, "\u00a0", " "), " │┃|"))
}

// attnIsInputLine: the row starts with a prompt marker, typed text or not.
// A chooser's option ("❯ 1. Yes") is not one.
func attnIsInputLine(row string) bool {
	l := attnInputLine(row)
	for _, m := range []string{"❯", ">", "›"} {
		if strings.HasPrefix(l, m) {
			rest := strings.TrimSpace(strings.TrimPrefix(l, m))
			return !attnOptionRe.MatchString(rest)
		}
	}
	return false
}

// attnIsEmptyInput: a prompt marker and nothing else.
func attnIsEmptyInput(row string) bool {
	switch attnInputLine(row) {
	case "❯", ">", "›":
		return true
	}
	return false
}

// attnOptionRe is a numbered option, as a chooser draws them.
var attnOptionRe = regexp.MustCompile(`^[0-9]+[.)]`)

func attnFlat(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }

var attnPromptCuesFlat = func() []string {
	out := make([]string, len(attnPromptCues))
	for i, c := range attnPromptCues {
		out[i] = attnFlat(c)
	}
	return out
}()

// attentionProbeTail returns the last n rows of a rendered screen (blank
// padding taken as one row where the screen is taller: probeTailCollapse),
// each right-trimmed (so trailing-space padding never counts as a change) and
// joined by "\n". Trailing empty rows are dropped first so the "tail" tracks the
// actual bottom of the content, not the bottom of the padded viewport.
func attentionProbeTail(render string, n int) string {
	return probeTail(render, n, probeTailCollapse)
}

// attentionProbeTailKept is attentionProbeTail with the padding kept: for a
// reader whose rows must sit right over the box (Codex's background-terminal
// summary, attn_background.go), where output further up, padding or not, is
// never it.
func attentionProbeTailKept(render string, n int) string {
	return probeTail(render, n, false)
}

func probeTail(render string, n int, collapse bool) string {
	rows := strings.Split(render, "\n")
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	end := len(rows)
	for end > 0 && rows[end-1] == "" {
		end--
	}
	rows = rows[:end]
	if len(rows) > n && collapse {
		rows = collapseBlankRuns(rows)
	}
	if len(rows) > n {
		rows = rows[len(rows)-n:]
	}
	return strings.Join(rows, "\n")
}

// probeTailCollapse: a window cut from a screen with more rows than it reads
// has each run of blank rows taken as one first (collapseBlankRuns). A
// program that draws its history at the top and its input box at the bottom
// (Codex in a fresh, short session) pads the rows between with blanks, and
// a window of the bottom rows held only that padding and the box: an error
// printed above it (Codex's "■ unexpected status 401 …") was never read, and
// the session read as done. A screen that fits the window, and a transcript
// (read whole), are as before. A variable only so a test can read the
// screen corpus both ways (TestProbeTailPaddingMovesOnlyItsCases).
var probeTailCollapse = true

// collapseBlankRuns keeps one blank row of each run of them: paragraph
// breaks stay, padding goes.
func collapseBlankRuns(rows []string) []string {
	out := rows[:0:0]
	for i, r := range rows {
		if r == "" && i > 0 && rows[i-1] == "" {
			continue
		}
		out = append(out, r)
	}
	return out
}

// isLoginShell reports whether a foreground command name is an interactive
// shell — i.e. the session is sitting at the prompt with nothing launched. A
// login shell shows up with a leading '-' in argv[0] ("-zsh"), so strip it first.
func isLoginShell(name string) bool {
	switch strings.TrimPrefix(name, "-") {
	case "sh", "bash", "zsh", "fish", "dash", "ash", "ksh", "tcsh", "csh", "pwsh", "powershell":
		return true
	}
	return false
}

// attentionForegroundName resolves a pid to its short command name: /proc/<pid>/comm
// on Linux (no fork), `ps -o comm=` elsewhere. Empty string if it can't be read.
func attentionForegroundName(pid int) string {
	if pid <= 0 {
		return ""
	}
	if runtime.GOOS == "linux" {
		if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm"); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	out, err := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(string(out))
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:] // ps may print the full path; keep the basename
	}
	return name
}

// attnEmptyBoxAtBottom reports whether the screen's bottom rows end in the
// harness's own input box with nothing typed in it: a rule, an empty prompt
// row, a rule, then only its footer. That is a harness at rest. A chooser or
// an approval is drawn in the box's place, and text typed in is a person at
// work, so neither is.
func attnEmptyBoxAtBottom(tail string) bool {
	rows := strings.Split(strings.TrimRight(stripANSI(tail), "\n"), "\n")
	for i := len(rows) - 1; i >= 2 && len(rows)-1-i <= attnPromptRows; i-- {
		if attnIsRule(rows[i]) {
			return attnIsEmptyInput(rows[i-1]) && attnIsRule(rows[i-2])
		}
	}
	return false
}
