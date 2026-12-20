// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
)

// defaultMemoryLimit is the soft limit on the Go runtime's own memory (its
// heap, stacks and bookkeeping; not a session's terminal engine, which is
// mapped apart) of a process with no GOMEMLIMIT. Under the runtime's default
// alone (GOGC 100) an idle session host's heap sat at half again what was
// live, some 31 MB against 19. Soft: a process that needs more takes it,
// collecting more often as it does, and the runtime holds collection to at
// most half its CPU. Measured (200x50, `seq 1 200000`, 57 MB of coloured
// output, idle after each): at 20 and 30 MiB a session host idle after the
// coloured output collected some 40-50 times a minute, under the limit with
// what it keeps live; at 40 MiB it collects as often as with none (0.3 a
// minute) and still starts at 28 MB instead of 44.
//
// A limit at or below what a process keeps live makes it collect
// near-continuously however little it allocates (a daemon with 46 MB of its
// own spent 15-37% of a CPU on nothing else), so the limit follows the live
// heap: see followLiveHeap.
const defaultMemoryLimit = 40 << 20

func init() { setDefaultMemoryLimit() }

// setDefaultMemoryLimit sets defaultMemoryLimit, unless the person set their
// own (GOMEMLIMIT, which the runtime has read already: "off" among them;
// set empty, it is not set, as the runtime reads it), and keeps it above the
// live heap from then on.
func setDefaultMemoryLimit() {
	if os.Getenv("GOMEMLIMIT") != "" {
		return
	}
	debug.SetMemoryLimit(defaultMemoryLimit)
	followLiveHeap()
}

// memoryLimitFor is the limit for a process with live bytes of heap after a
// collection: twice live, the heap GOGC 100 aims for anyway, so the limit
// only ever makes a small heap collect sooner, never below
// defaultMemoryLimit.
func memoryLimitFor(live uint64) int64 {
	if live > defaultMemoryLimit/2 {
		return int64(2 * live)
	}
	return defaultMemoryLimit
}

// gcSentinel is allocated only to be collected: its finalizer runs once
// after each collection. It holds a pointer so it is never a tiny
// allocation (sharing a block, it could outlive its cycle).
type gcSentinel struct{ _ *byte }

// liveHeap is read by the finalizer goroutine only.
var liveHeap = []metrics.Sample{{Name: "/gc/heap/live:bytes"}}

// followLiveHeap arms a sentinel whose finalizer, after the next
// collection, sets the limit for the live heap that collection found and
// arms the next. It changes the limit only when that moves it by more than
// a tenth.
func followLiveHeap() {
	runtime.SetFinalizer(&gcSentinel{}, func(*gcSentinel) {
		metrics.Read(liveHeap)
		if liveHeap[0].Value.Kind() == metrics.KindUint64 {
			want := memoryLimitFor(liveHeap[0].Value.Uint64())
			if cur := debug.SetMemoryLimit(-1); want > cur+cur/10 || want < cur-cur/10 {
				debug.SetMemoryLimit(want)
			}
		}
		followLiveHeap()
	})
}
