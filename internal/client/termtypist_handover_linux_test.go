// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build linux

package client

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"reminal/internal/pty"
)

// A piece the typist is writing when the session is handed to the next
// process (a hot restart) counts as typed in what is handed over: the next
// process, sent it again by its viewer, drops it, and it is typed once (by
// this process's write, into the same terminal). The pieces queued behind it
// are the next process's to type, and never typed here: what this process
// types is exactly what the next one drops. Both when the write is still
// held by the program past the hand-over's wait, and when it ends within it. Before, the hand-over said typed through the piece before, and
// the next process typed the piece a second time: a second Enter runs a
// command twice.
func TestAPieceBeingTypedAtAHandOverIsTypedOnce(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sleep string // how long the program leaves its input unread
	}{
		{"still being written", "2"},
		{"written within the wait", "0.6"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved, savedFrom := termEpoch, termFrom
			t.Cleanup(func() { termEpoch, termFrom = saved, savedFrom })
			a, v := sealedPair(t)
			dir := t.TempDir()
			out := filepath.Join(dir, "keys")
			script := filepath.Join(dir, "shell")
			if err := os.WriteFile(script, []byte("#!/bin/sh\nstty raw -echo; sleep "+tc.sleep+"; exec cat > "+out+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			s, err := pty.Start(script)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if p := s.Pid(); p > 0 {
					_ = syscall.Kill(p, syscall.SIGKILL)
				}
				_ = s.Close()
				_ = s.Wait()
			})
			go func() {
				b := make([]byte, 4096)
				for {
					if _, err := s.Read(b); err != nil {
						return
					}
				}
			}()
			a.term = s
			time.Sleep(100 * time.Millisecond) // its terminal in raw mode
			stream := v.seal.stream
			// The first is small and typed at once; the second, 256 KB, is
			// past what the terminal's input buffer takes, so it is written
			// in part and held; the third waits in the queue.
			piece := func(n uint64) string {
				size := 100
				if n == 2 {
					size = 256 << 10
				}
				return fmt.Sprintf("H%d", n) + strings.Repeat(string(rune('a'+n)), size)
			}
			for n := uint64(1); n <= 3; n++ {
				enc, err := a.box.Encrypt([]byte(piece(n)))
				if err != nil {
					t.Fatal(err)
				}
				if err := a.typeTermInput(stream, n, enc, termAckPath{}); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(300 * time.Millisecond) // the first typed, the second being written
			b := nextProcess(t, a.handOverTermInput())
			// What the next process drops is what this one types: k pieces.
			// The one being written at the hand-over is among them (k >= 2;
			// under load the hand-over can come after the third has begun).
			k := uint64(3)
			for n := uint64(1); n <= 3; n++ {
				if b.termIn.take(stream, n, false) {
					k = n - 1
					break
				}
			}
			if k < 2 {
				t.Errorf("the next process takes piece %d, being typed at the hand-over: it would be typed twice", k+1)
			}
			var want string
			for n := uint64(1); n <= k; n++ {
				want += piece(n)
			}
			read := func() string { got, _ := os.ReadFile(out); return string(got) }
			deadline := time.Now().Add(10 * time.Second)
			for len(read()) < len(want) && time.Now().Before(deadline) {
				time.Sleep(50 * time.Millisecond)
			}
			time.Sleep(300 * time.Millisecond)
			if got := read(); got != want {
				t.Errorf("typed %d bytes here; want the %d pieces the next process drops, each once (%d)", len(got), k, len(want))
			}
		})
	}
}
