// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"bufio"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// reloadedEnv marks a process that re-exec'd itself onto a new binary, so the
// new image knows to tell the client its tool list has changed.
const reloadedEnv = "REMINAL_MCP_RELOADED"

// mcpIdleWait bounds the request reader's wait while a newly installed
// binary waits to be swapped in and the swap was held off (a tool call
// running, notes of our own): the reader looks again this often until it
// can. With no swap waiting, the reader just waits for the next line.
var mcpIdleWait = 5 * time.Second

// mcpIdleLapses counts the reader's waits that lapsed with no line: each one
// is a wake of an idle server. Read by the idle budget test.
var mcpIdleLapses atomic.Int64

// mcpStatSelf is os.Stat for the binary watch; a test counts the looks and
// stands a different file in for a newly installed binary.
var mcpStatSelf = os.Stat

var binarySwapped atomic.Bool

// mcpReader is the request reader's file while it reads (mcpReadLines), so a
// swap noticed elsewhere can cut its wait short.
var mcpReader atomic.Pointer[os.File]

// noteBinarySwapped raises binarySwapped and wakes the request reader, which
// swaps at once if the process is idle (mcpIdle).
func noteBinarySwapped() {
	binarySwapped.Store(true)
	if f := mcpReader.Load(); f != nil {
		_ = f.SetReadDeadline(time.Now())
	}
}

// mcpSelfWatch notices when our own on-disk binary is replaced — reminal
// upgrading itself underneath us — and raises a flag the main loop acts on
// between requests, never mid-call.
//
// The daemon solves this by exiting and letting its service manager restart it
// (watchBinaryAndExit). An MCP server has no service manager: it is a stdio
// child of the client, and if it exits the client may not bring it back, which
// is worse than serving a stale tool list. So we re-exec in place instead.
//
// It returns one look: a stat of the binary, compared with the one this
// process started from. The server's one watch makes it on each idle tick and
// on a request (toolsWatch.look); once the binary has changed it looks no
// more, and mcpIdle acts on the flag. No binary to look at: a look that does
// nothing.
func mcpSelfWatch() func() {
	exe, err := os.Executable()
	if err != nil {
		return func() {}
	}
	base, err := mcpStatSelf(exe)
	if err != nil {
		return func() {}
	}
	var seen atomic.Bool
	return func() {
		if seen.Load() {
			return
		}
		fi, err := mcpStatSelf(exe)
		if err != nil {
			return // caught mid-rename; look again next time
		}
		if !fi.ModTime().Equal(base.ModTime()) || fi.Size() != base.Size() {
			seen.Store(true)
			noteBinarySwapped()
		}
	}
}

// maybeReexec replaces this process with the newly installed binary, keeping
// stdin/stdout — the client's pipes — open across the swap, so the client never
// sees its server disconnect and never has to respawn anything.
//
// Called only when nothing of the client's is in this process's hands: just
// after a request was answered (the client has not received the reply, so it
// has not sent the next one), or when the reader's wait lapsed with nothing
// read and nothing half read (mcpReadLines). Anything unread in a buffer
// would not survive exec; what is still in the kernel's pipe does.
//
// On success it does not return. On failure — or on Windows, which has no exec —
// we stay on the old image and fall back to the staleness warning, since a
// server that exits is one the client may never bring back.
func maybeReexec() {
	if !binarySwapped.CompareAndSwap(true, false) {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	// The new image is told to announce the change; this one's environment
	// is left as it is, in case the exec fails and it carries on.
	mcpExec(exe, os.Args, append(os.Environ(), reloadedEnv+"=1"))
}

// mcpExec is execSelf, a variable so a test can see whether a swap happened
// without one happening.
var mcpExec = execSelf

// mcpReadLines hands each line of a client's requests to handle, and between
// lines — only then — lets the process swap onto a newly installed binary.
//
// Waiting on a line blocks, and a client that never calls a reminal tool
// never sends one: an agent started before reminal was upgraded kept the
// old build's tools for as long as it ran, whatever the new build added.
// So a swap noticed while the reader waits cuts the wait short
// (noteBinarySwapped), and while one is waiting the wait has a deadline.
// When it lapses with nothing read and nothing buffered, the process is
// provably idle: anything the client has written since is still in the
// kernel's pipe, and survives exec for the new image to read. A partial line
// read before the deadline is kept and completed first; exec never happens
// while one is held. With no swap waiting there is no deadline: an idle
// server's reader sleeps until the client writes.
func mcpReadLines(in *os.File, handle func(line string)) {
	f := mcpPollable(in)
	mcpReader.Store(f)
	defer mcpReader.CompareAndSwap(f, nil)
	rd := bufio.NewReaderSize(f, 64<<10) // a line longer than this is gathered in partial
	var partial []byte
	for {
		// A fresh deadline for every wait, whether or not a line is half
		// read: a deadline is a bound on one wait, and one left in the past
		// makes every read after it fail at once — the server then never
		// reads again (a re-exec'd image inherits an already-pollable stdin
		// and did exactly that after its first request). Cleared first and
		// the flag read after: a swap noticed in between sets its own
		// deadline after this one is cleared, so it is never lost.
		_ = f.SetReadDeadline(time.Time{})
		if binarySwapped.Load() {
			_ = f.SetReadDeadline(time.Now().Add(mcpIdleWait))
		}
		chunk, err := rd.ReadString('\n')
		partial = append(partial, chunk...)
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				mcpIdleLapses.Add(1)
				// On a lapsed wait bufio has handed back all it held, so
				// partial alone says whether a request is half read.
				if len(partial) == 0 {
					mcpIdle() // nothing of the client's is in our hands
				}
				continue
			}
			// The client closed its end. A last line without its newline is
			// still a request.
			if line := strings.TrimSpace(string(partial)); line != "" {
				handle(line)
			}
			return
		}
		line := strings.TrimSpace(string(partial))
		partial = partial[:0]
		if line == "" {
			continue
		}
		handle(line)
		// Just answered: the client has not sent the next request yet, and
		// nothing is buffered to lose across exec.
		if rd.Buffered() == 0 {
			mcpIdle()
		}
	}
}

// mcpIdle runs when the server provably holds nothing of the client's. What it
// does is swap onto a newer binary if one was installed; a variable so the
// reader's timing can be tested without an exec.
var mcpIdle = maybeReexec
