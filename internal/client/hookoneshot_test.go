// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import "testing"

// The agent nearest above a hook is the one that fired it: a one-off run of
// it (claude -p from pi's shell tool) is told from the session's own agent,
// through the shells between them, and the agents further up are not asked.
func TestAHookIsFromAOneOffRunOnlyWhenItsNearestAgentIsOne(t *testing.T) {
	piArgs := []string{"node", "/opt/homebrew/lib/node_modules/@mariozechner/pi-coding-agent/dist/cli.js"}
	cases := []struct {
		name  string
		chain [][]string // from the hook's parent up
		want  bool
	}{
		{"claude -p through sh, under pi", [][]string{{"/bin/sh", "-c", "reminal hook ready"}, {"claude", "-p", "say hi"}, {"/bin/bash", "-c", "claude -p 'say hi'"}, piArgs, {"-zsh"}}, true},
		{"pi itself, its extension's hook", [][]string{piArgs, {"-zsh"}}, false},
		{"interactive claude", [][]string{{"/bin/sh", "-c", "reminal hook done"}, {"claude", "--model", "opus"}, {"-zsh"}}, false},
		{"claude --print=yes", [][]string{{"claude", "--print=yes"}}, true},
		{"codex exec", [][]string{{"/usr/local/bin/codex", "exec", "fix it"}}, true},
		{"pi --print, by its package", [][]string{append(append([]string{}, piArgs...), "--print", "hi")}, true},
		{"a prompt after --", [][]string{{"claude", "--", "-p"}}, false},
		{"interactive claude under a one-off pi", [][]string{{"claude"}, append(append([]string{}, piArgs...), "-p", "hi")}, false},
		{"no agent above", [][]string{{"/bin/sh"}, {"-zsh"}}, false},
	}
	for _, c := range cases {
		// pids 100, 101, ... from the hook's parent up; 1 above the last.
		args := func(pid int) []string {
			if i := pid - 100; i >= 0 && i < len(c.chain) {
				return c.chain[i]
			}
			return nil
		}
		parent := func(pid int) int {
			if pid-100+1 < len(c.chain) {
				return pid + 1
			}
			return 1
		}
		if got := oneShotAncestor(100, parent, args); got != c.want {
			t.Errorf("%s: one-off %v, want %v", c.name, got, c.want)
		}
	}
}
