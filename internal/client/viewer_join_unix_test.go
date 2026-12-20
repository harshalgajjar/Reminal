// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"reminal/internal/crypto"
	"reminal/internal/protocol"
	"reminal/internal/pty"
)

// TestAViewerJoiningDoesNotResizeThePTY: a viewer coming (a switch back to a
// session, an open of it) at the size the PTY already has sends the program
// no SIGWINCH. It used to get two (a rows+1 jiggle and back), and pi in
// tuiMode "regular" redraws its whole history on each, so every switch
// showed the history scrolling past.
func TestAViewerJoiningDoesNotResizeThePTY(t *testing.T) {
	h := startSenderHarness(t, false)
	k, _ := crypto.NewSessionKey()
	h.a.box, _ = crypto.NewBox(k)
	dir := t.TempDir()
	count, ready := filepath.Join(dir, "winch"), filepath.Join(dir, "ready")
	script := filepath.Join(dir, "tui")
	body := "#!/bin/sh\ntrap 'echo w >> " + count + "' WINCH\ntouch " + ready + "\nwhile :; do sleep 0.05; done\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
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
	// The PTY at the size a viewer had it, before the program listens.
	h.a.sizeBook.setApplied(100, 30)
	_ = s.Resize(100, 30)
	h.a.term = s
	waitFor(t, 5*time.Second, "the program listening", func() bool { _, err := os.Stat(ready); return err == nil })

	go func() { _ = h.a.runReader(h.agentConn, h.cursorCh) }()
	relay := <-h.srvConn
	raw, _ := json.Marshal(protocol.Message{Type: protocol.TypeConnected, Count: 1})
	if err := relay.WriteMessage(websocket.TextMessage, raw); err != nil {
		t.Fatalf("send connected: %v", err)
	}
	// Its size still told to the viewer, and nothing else done to the PTY.
	waitFor(t, 5*time.Second, "the viewer counted", func() bool { return h.a.currentViewerCount() == 1 })
	time.Sleep(700 * time.Millisecond)
	got, _ := os.ReadFile(count)
	if n := strings.Count(string(got), "w"); n != 0 {
		t.Fatalf("a viewer joining at the PTY's size sent the program %d SIGWINCH, want 0", n)
	}
}
