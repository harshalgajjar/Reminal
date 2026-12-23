// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package client

import (
	"os"
	"strconv"
	"testing"
	"time"
)

// TestSystemPromptsLive watches the real desktop for REMINAL_PROMPT_LIVE
// seconds and logs each notice with the time it was told, for a person raising
// prompts by hand on a test machine. Skipped unless that is set.
func TestSystemPromptsLive(t *testing.T) {
	secs, _ := strconv.Atoi(os.Getenv("REMINAL_PROMPT_LIVE"))
	if secs <= 0 {
		t.Skip("set REMINAL_PROMPT_LIVE=<seconds> to watch this machine's prompts")
	}
	src := systemPromptSource()
	stop := make(chan struct{})
	w := newPromptWatcher(src.scan, func(s string) {
		t.Logf("%s %s", time.Now().Format("15:04:05.000"), s)
	})
	go w.run(stop, src.kick, promptPollEvery)
	start := time.Now()
	for time.Since(start) < time.Duration(secs)*time.Second {
		time.Sleep(time.Second)
		t0 := time.Now()
		n := len(w32ScanPrompts())
		t.Logf("%s scan: %d up, took %v", time.Now().Format("15:04:05.000"), n, time.Since(t0))
	}
	close(stop)
}
