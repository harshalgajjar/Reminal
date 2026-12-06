// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import (
	"context"
	"sync"
	"time"
)

// A call's limit (callLimit, formatLimit) is CPU time the process spent
// while the call ran, not time on the clock. The limit is there so that a
// module that spins never holds its caller; a spinning call spends CPU time
// as fast as the machine gives it any, and is stopped as before. But a call
// doing its work on a busy machine waits for a CPU most of the time: counted
// on the clock, a re-wrap of a full scrollback for a narrow viewer (about a
// second of work) passed its 10 s limit at a tenth of a CPU, the instance was
// closed, and the session's copy of its screen was gone for good. Two
// sessions on one loaded machine lost theirs minutes apart.
//
// The process's CPU time, not the calling thread's. What else the process
// does while a call runs (a viewer's frames, its scrollback's encryption)
// counts toward the call, and that is safe both ways:
//   - It never stops a call sooner than the clock's limit did. The limit is
//     first looked at once it has passed on the clock, so the most the rest
//     of the process can do is stop a call at the time the old limit would
//     have.
//   - It never hides a module that spins. The process's CPU time is never
//     less than the calling thread's, so a spin reaches the limit at least
//     as soon as the thread's own count would.
// The thread's own count would be exact only on a machine that is both
// starved and busy in this same process. Reading another thread's CPU time
// is not open to a build without cgo on darwin (it needs mach's
// thread_info) and is a different call on each system, so one rule
// everywhere is kept. Where the process's CPU time cannot be read
// (cpuTime's fallback), the clock's time stands in, as before.

// processCPU is the CPU time the process has spent; a variable for the tests.
var processCPU = cpuTime

// processStart is when the package was loaded: cpuTime's fallback counts the
// clock from it.
var processStart = time.Now()

// cpuLimit calls cancel once the process has spent limit of CPU time since
// it was called, looking first when limit has passed on the clock (no call
// spends CPU time faster than the clock runs on one thread) and again as
// often as what is left of the limit could be spent. stop ends it.
func cpuLimit(limit time.Duration, cancel func()) (stop func()) {
	start := processCPU()
	var mu sync.Mutex
	var t *time.Timer
	done := false
	var check func()
	check = func() {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return
		}
		used := processCPU() - start
		if used >= limit {
			done = true
			cancel()
			return
		}
		// Not before an eighth of the limit: a call starved for its CPU is
		// looked at a few times over each limit's length, not in a spin.
		t = time.AfterFunc(max(limit-used, limit/8), check)
	}
	mu.Lock()
	t = time.AfterFunc(limit, check)
	mu.Unlock()
	return func() {
		mu.Lock()
		defer mu.Unlock()
		done = true
		t.Stop()
	}
}

// overCPU is a call's context, ended by cpuLimit (end): ended, its Err is a
// deadline's, as when the limit was the clock's, so the call fails with the
// same error ("module closed with context deadline exceeded").
type overCPU struct {
	context.Context
	done chan struct{}
	once sync.Once
}

func newOverCPU(parent context.Context) *overCPU {
	return &overCPU{Context: parent, done: make(chan struct{})}
}

func (c *overCPU) Done() <-chan struct{} { return c.done }

func (c *overCPU) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c *overCPU) end() { c.once.Do(func() { close(c.done) }) }
