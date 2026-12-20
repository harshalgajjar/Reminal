// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// What hookStored asks every 15 seconds, for as long as the agent runs, of a
// conversation with nothing the person said in it yet (an agent opened and
// not yet spoken to) is read again each time: it must cost that one
// conversation, not every conversation of the folder, whichever agent's
// store keeps it. And an agent whose store is read through its own commands
// (opencode, kilo) runs them at most once a minute for it, as it does to
// find a conversation by what was typed.
func TestEachAgentsUnspokenConversationCheckReadsOnlyItself(t *testing.T) {
	t0 := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	many := func() []storedSaid {
		var s []storedSaid
		for i := 0; i < 3000; i++ {
			s = append(s, storedSaid{At: t0.Add(time.Duration(i) * time.Millisecond), Text: fmt.Sprintf("another conversation's line %d", i)})
		}
		return s
	}()
	hi := storedSaid{At: t0.Add(time.Minute), Text: "hello"}
	const other, own, spoken = "01a2871a-0000-7000-8000-000000000001", "01a2871a-0000-7000-8000-000000000002", "01a2871a-0000-7000-8000-000000000003"
	cases := []struct {
		prog  string
		write func(t *testing.T, home, id string, said ...storedSaid)
		// Codex writes its own environment message as the person's, so a
		// rollout with nothing typed has words: its store has always said so.
		unspokenStored bool
	}{
		{"codex", func(t *testing.T, home, id string, said ...storedSaid) {
			t.Setenv("CODEX_HOME", home)
			writeRollout(t, home, id, "/w", `"cli"`, t0, said...)
		}, true},
		{"gemini", func(t *testing.T, home, id string, said ...storedSaid) {
			t.Setenv("GEMINI_CLI_HOME", home)
			writeGeminiConv(t, home, "w", "/w", id, "main", t0, said...)
		}, false},
		{"pi", func(t *testing.T, home, id string, said ...storedSaid) {
			t.Setenv("PI_CODING_AGENT_DIR", home)
			writePiConv(t, home, "/w", id, t0, said...)
		}, false},
		{"copilot", func(t *testing.T, home, id string, said ...storedSaid) {
			t.Setenv("COPILOT_HOME", home)
			writeCopilotSession(t, home, id, "/w", t0, said...)
		}, false},
		{"cursor-agent", func(t *testing.T, home, id string, said ...storedSaid) {
			cfg, data := filepath.Join(home, "cfg"), filepath.Join(home, "data")
			t.Setenv("CURSOR_CONFIG_DIR", cfg)
			t.Setenv("CURSOR_DATA_DIR", data)
			var words []string
			for _, s := range said {
				words = append(words, s.Text)
			}
			writeCursorChat(t, cfg, data, "/w", id, t0, false, words...)
		}, false},
	}
	for _, c := range cases {
		t.Run(c.prog, func(t *testing.T) {
			home := isolateHome(t)
			c.write(t, home, other, many...)
			c.write(t, home, own)
			c.write(t, home, spoken, hi)
			if got := hookStored(c.prog, own, "/w", t0); got != c.unspokenStored {
				t.Fatalf("a conversation with nothing the person typed: stored %v, want %v", got, c.unspokenStored)
			}
			if got := testing.AllocsPerRun(3, func() { hookStored(c.prog, own, "/w", t0) }); got > 1500 {
				t.Errorf("each look at a conversation with nothing said yet: %.0f allocations, want a few hundred at most: it read the folder's other conversations", got)
			}
			if !hookStored(c.prog, spoken, "/w", t0) {
				t.Error("a conversation with the person's words in it is not found stored")
			}
			if hookStored(c.prog, "01a2871a-0000-7000-8000-000000000009", "/w", t0) {
				t.Error("a conversation never written counts as stored")
			}
		})
	}
	t.Run("opencode", func(t *testing.T) {
		isolateHome(t)
		now := t0
		runs := 0
		oldAsk, oldNow := agentAsk, askedNow
		agentAsk = func(agent, dir string, args ...string) ([]byte, error) { runs++; return []byte("[]"), nil }
		askedNow = func() time.Time { return now }
		t.Cleanup(func() { agentAsk, askedNow = oldAsk, oldNow; forgetAsked() })
		for i := 0; i < 8; i++ { // two minutes of looks, every 15 s
			if hookStored("opencode", own, "/w", t0) {
				t.Fatal("a conversation the store does not have counts as stored")
			}
			now = now.Add(15 * time.Second)
		}
		if runs > 2 {
			t.Errorf("opencode's commands ran %d times in two minutes for one conversation, want at most 2 (once a minute)", runs)
		}
	})
}
