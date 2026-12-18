// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"os"
	"runtime/debug"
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
const defaultMemoryLimit = 40 << 20

func init() { setDefaultMemoryLimit() }

// setDefaultMemoryLimit sets defaultMemoryLimit, unless the person set their
// own (GOMEMLIMIT, which the runtime has read already: "off" among them;
// set empty, it is not set, as the runtime reads it).
func setDefaultMemoryLimit() {
	if os.Getenv("GOMEMLIMIT") != "" {
		return
	}
	debug.SetMemoryLimit(defaultMemoryLimit)
}
