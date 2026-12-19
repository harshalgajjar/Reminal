// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"slices"
	"testing"
	"time"
)

// An agent that was never sent anything (opencode or kilo started in a
// terminal, its prompt untouched) has never come to rest, so no rest
// baseline was taken. Its own `reminal mcp`, which it starts for itself,
// then read as work left running and its sleep was refused ("sleeping would
// end reminal, left running in the background"), seen 2/2 runs in a live
// matrix. With no turn yet, nothing it runs was asked of it: all of it is
// the agent's own.

// neverToldTerm is a terminal: shell 100, the agent 200 in front (its own
// group), its MCP server 300 under it, and a job 400 the shell left
// running in the background.
func neverToldTerm() []procRow {
	return []procRow{
		{pid: 100, ppid: 1, pgid: 100, comm: "bash", tty: "pts/7", start: "1"},
		{pid: 200, ppid: 100, pgid: 200, comm: "node", tty: "pts/7", start: "2"},
		{pid: 300, ppid: 200, pgid: 200, comm: "reminal", tty: "pts/7", start: "3"},
	}
}

func startAny(procRow) (time.Time, bool) { return time.Unix(1000, 0), true }

func TestANeverToldAgentsOwnMCPIsNotWorkLeftRunning(t *testing.T) {
	procs := neverToldTerm()
	// Never came to rest: no baseline. Never sent anything: its turn is
	// known to be none.
	base, agent := strayBase(true, nil, ownTurn{known: true}, procs, 200, startAny)
	if agent != 200 {
		t.Fatalf("the agent in front was let go of (fg %d): its own group then reads as strays", agent)
	}
	if got := strays(procs, 100, agent, base); len(got) != 0 {
		t.Fatalf("a never-told agent's own MCP server named as left running: %v", got)
	}
}

func TestWorkLeftRunningStillCountsWhenItIsNotTheAgentsOwn(t *testing.T) {
	procs := append(neverToldTerm(),
		// After its first turn (at 1500), the agent left a dev server running.
		procRow{pid: 500, ppid: 200, pgid: 500, comm: "vite", tty: "pts/7", start: "5"})
	startOf := func(p procRow) (time.Time, bool) {
		if p.pid == 500 {
			return time.Unix(2000, 0), true
		}
		return time.Unix(1000, 0), true
	}
	base, agent := strayBase(true, nil, ownTurn{known: true, turn: time.Unix(1500, 0)}, procs, 200, startOf)
	got := strays(procs, 100, agent, base)
	if !slices.Contains(got, "vite") {
		t.Fatalf("work the agent left running after its turn was not named: %v", got)
	}
	if slices.Contains(got, "reminal") {
		t.Fatalf("its own MCP server, up before its turn, named: %v", got)
	}
	// Not known whether it had a turn (no hook, no record): nothing is
	// taken as its own, as before.
	_, agent = strayBase(true, nil, ownTurn{}, procs, 200, startOf)
	if agent != 0 {
		t.Fatalf("an agent whose turns can't be told was trusted with its children (fg %d)", agent)
	}
}
