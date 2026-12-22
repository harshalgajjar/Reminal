// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build darwin

package client

import (
	"bufio"
	"io"
	"os/exec"
	"sync/atomic"
)

// displayWatch runs `reminal-capture displaywatch` for the census owner while
// closed-lid mode is on: the helper prints a line when the displays are
// reconfigured or the lid moves (native/reminal-capture/main.swift), and the
// census runs on that word (censusGate) instead of on every tick. It carries
// the same stdin lifeline as the other helpers, so it cannot outlive us.
type displayWatch struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	done  chan struct{} // closed once the helper has exited and its output is read
	ready *atomic.Bool  // this run said it is up
	// events gets one word per change, coalesced: the loop wakes on it.
	events chan struct{}
	// off: the helper cannot watch (too old to know the subcommand, or no
	// display server to ask). It does not learn to, so this holds for the
	// life of the process, and the census runs on every tick as before.
	off bool
}

func newDisplayWatch() *displayWatch { return &displayWatch{events: make(chan struct{}, 1)} }

// up reports whether a watcher is running and has said it watches.
func (d *displayWatch) up() bool {
	if d.cmd == nil {
		return false
	}
	select {
	case <-d.done:
		return false
	default:
	}
	return d.ready.Load()
}

// ensure starts the watcher unless it is running or cannot run here.
func (d *displayWatch) ensure() {
	if d.cmd != nil {
		select {
		case <-d.done:
			// One that never came up is a helper that cannot watch; one that
			// did and ended (killed by hand) is started again.
			if !d.ready.Load() {
				d.off = true
			}
			d.cmd, d.stdin, d.done, d.ready = nil, nil, nil, nil
		default:
			return
		}
	}
	if d.off {
		return
	}
	helper, err := captureHelperPath()
	if err != nil {
		return
	}
	cmd := helperCommand(helper, "displaywatch")
	stdin, err := cmd.StdinPipe() // lifeline
	if err != nil {
		return
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return
	}
	ready, done, events := &atomic.Bool{}, make(chan struct{}), d.events
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			if sc.Text() == "displaywatch up" {
				ready.Store(true)
			}
			// Every line is a word to look, "up" too: a change between the
			// last census and the watcher coming up is looked at once.
			select {
			case events <- struct{}{}:
			default:
			}
		}
		_ = cmd.Wait() // after the output is read, as Wait requires
		close(done)
	}()
	d.cmd, d.stdin, d.done, d.ready = cmd, stdin, done, ready
}

// stop ends the watcher, if one runs: EOF on its lifeline, then a kill as the
// backstop, and waits for it.
func (d *displayWatch) stop() {
	if d.cmd == nil {
		return
	}
	_ = d.stdin.Close()
	waitOrKill(d.cmd, d.done)
	d.cmd, d.stdin, d.done, d.ready = nil, nil, nil, nil
}
