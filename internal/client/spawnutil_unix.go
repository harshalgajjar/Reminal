// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// prepareHandshake wires a not-yet-started detached child so it can report one
// JSON line of credentials back to this parent, and detaches it from our
// session so it survives this terminal closing.
//
// Unix mechanism: an inherited pipe on fd 3 (ExtraFiles) + Setsid. The child
// is told where to write via `--handshake-fd 3` appended to its argv.
//
// Returns:
//   - recv: blocks for the child's line (or the timeout). Call after Start.
//     A child that says it is alive and still connecting (hsProgress lines)
//     is waited for past the timeout, up to spawnHandshakeBound
//     (spawnwait.go); one that ends first is said as ended, in its words.
//   - afterStart: MUST be called immediately after cmd.Start() (success or
//     failure) — it closes the parent's copy of the write end so recv EOFs
//     if the child dies before reporting, instead of hanging to the timeout.
func prepareHandshake(cmd *exec.Cmd) (recv func(timeout time.Duration, opts ...recvOpt) (string, error), afterStart func(), err error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, fmt.Errorf("create handshake pipe: %w", err)
	}
	cmd.Args = append(cmd.Args, "--handshake-fd", "3")
	// This parent reads progress lines before the final one (spawnwait.go);
	// a child says them only when asked, so a parent from before, which
	// takes the first line as the credentials, never gets one.
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, envHandshakeProgress+"=1")
	cmd.ExtraFiles = []*os.File{w}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	recv = func(timeout time.Duration, opts ...recvOpt) (string, error) {
		defer r.Close()
		var o recvOpts
		for _, f := range opts {
			f(&o)
		}
		type result struct {
			line string
			err  error
		}
		lines := make(chan result, 8)
		go func() {
			br := bufio.NewReader(r)
			for {
				line, err := br.ReadString('\n')
				lines <- result{line, err}
				if err != nil {
					return
				}
				if _, ok := parseProgress(line); !ok {
					return // the final line
				}
			}
		}()
		start := time.Now()
		base := time.NewTimer(timeout)
		defer base.Stop()
		var bound <-chan time.Time
		var said hsProgress // the child's last progress line, if any
		for {
			select {
			case res := <-lines:
				if res.err != nil {
					// Ended before its final line: in its own words, never a
					// bare EOF (hunt-1216: "read handshake: EOF", nothing more).
					if res.line == "" && said.Progress != "" {
						why := spawnDeathReason(said.ID)
						if why == "" {
							why = "it left no word of why"
						}
						return "", fmt.Errorf("the new session ended before it was ready (%s)", why)
					}
					return "", fmt.Errorf("read handshake: %w", res.err)
				}
				if p, ok := parseProgress(res.line); ok {
					said = p
					continue
				}
				return res.line, nil
			case <-base.C:
				if said.Progress == "" {
					return "", errors.New("detached reminal didn't report ready within " + timeout.String())
				}
				// Alive and still connecting: waited for, and said, up to the bound.
				if o.slow != nil {
					o.slow(said.ID)
				}
				left := spawnHandshakeBound - time.Since(start)
				if left < 0 {
					left = 0
				}
				bound = time.After(left)
			case <-bound:
				return "", fmt.Errorf("detached reminal was still connecting to the relay after %s; it may yet come up (reminal list)", spawnHandshakeBound)
			}
		}
	}
	afterStart = func() { _ = w.Close() }
	return recv, afterStart, nil
}
