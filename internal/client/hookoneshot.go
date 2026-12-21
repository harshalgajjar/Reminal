// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"strings"

	"reminal/internal/session"
)

// hookAgentDepth bounds the walk from a hook up to the agent that fired it:
// a shell or two between them at most.
const hookAgentDepth = 8

// HookFromOneShot says the coding agent that fired this hook is a one-off
// run of it (claude -p, codex exec, pi --print), not a conversation. Such a
// run inside a session (an agent's shell tool, a script) inherits the
// session and fires the hooks the session's own agent does, but what it
// names is not the session's conversation: recorded, a pi session's .conv
// and .ready named a Claude conversation pi had run with claude -p.
func HookFromOneShot() bool {
	return oneShotAncestor(session.ParentPID(os.Getpid()), session.ParentPID, processArgs)
}

// oneShotAncestor says the nearest process from pid up whose command line
// names a coding agent runs it one-off (oneShotArgs). None found: false.
func oneShotAncestor(pid int, parent func(int) int, args func(int) []string) bool {
	for i := 0; i < hookAgentDepth && pid > 1; i++ {
		if a := args(pid); len(a) > 0 {
			if prog := programFromArgs(a, filepath.Base(a[0])); prog != "" {
				return oneShotArgs(prog, a)
			}
		}
		next := parent(pid)
		if next == pid || next <= 0 {
			return false
		}
		pid = next
	}
	return false
}

// oneShotArgs says agent prog, run with args (its whole command line), is
// run one-off by its agentRules: one of its oneShot flags, or a first word
// that is one of its oneShotSub commands, before any "--". Its own arguments
// start where resumeFlagsFor's do.
func oneShotArgs(prog string, args []string) bool {
	rules, ok := agentRules[prog]
	if !ok {
		return false
	}
	start := 0
	for i, a := range args {
		if strings.HasPrefix(a, "-") || !strings.Contains(a, prog) {
			continue
		}
		if i == 0 || isRegularFile(a) {
			start = i + 1
		}
	}
	if start == 0 && len(args) > 0 {
		start = 1
	}
	sawPositional := false
	for _, a := range args[start:] {
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			if !sawPositional && inList(rules.oneShotSub, a) {
				return true
			}
			sawPositional = true
			continue
		}
		name, _, _ := strings.Cut(a, "=")
		if inList(rules.oneShot, name) {
			return true
		}
	}
	return false
}
