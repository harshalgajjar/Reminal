// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"reflect"
	"testing"
	"time"
)

// What was sent on the input line, line by line, with when: keys as typed
// (a Backspace, Ctrl-W and Ctrl-U edit it, Ctrl-C drops it), a paste whole
// with its line ends, a Return sending it. Arrow keys and other sequences
// change no text. An empty line is not sent.
func TestTheLinesSentAreKeptWithWhen(t *testing.T) {
	at := time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC)
	typedClock = func() time.Time { at = at.Add(time.Second); return at }
	t.Cleanup(func() { typedClock = time.Now })
	var l inputLine
	l.feed([]byte("my numbr\x7f\x7fber is 101\r"))
	l.feed([]byte("drop this\x03"))
	l.feed([]byte("wrong words\x15fix the \x1b[Dgate\r"))
	l.feed([]byte("one two three\x17four\r"))
	l.feed([]byte("\x1b[200~line one\nline two\x1b[201~\r"))
	l.feed([]byte("\r   \r"))
	var got, want [][32]byte
	for _, s := range l.sent {
		got = append(got, s.sum)
	}
	for _, w := range []string{"my number is 101", "fix the gate", "one two four", "line one\nline two"} {
		want = append(want, wordsSum(w))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sent %x, want %x", got, want)
	}
	for i := 1; i < len(l.sent); i++ {
		if !l.sent[i].at.After(l.sent[i-1].at) {
			t.Fatalf("times not in order: %v", l.sent)
		}
	}
	// Only the last typedKept are kept.
	for i := 0; i < typedKept+5; i++ {
		l.feed([]byte("x\r"))
	}
	if len(l.sent) != typedKept {
		t.Fatalf("kept %d, want %d", len(l.sent), typedKept)
	}
}

// The line that started the agent (typed at the shell, a moment before the
// agent's start, which is whole seconds) is not one sent to it: a session
// that was sent nothing else was never sent anything (the restore rig's never-sent cases:
// it counted, and a never-sent session opened a picker, a shell, or an id
// never saved).
func TestTheLineThatStartedTheAgentIsNotSentToIt(t *testing.T) {
	start := time.Date(2026, 12, 18, 4, 0, 10, 0, time.UTC) // whole seconds, as a process's start is read
	launch := newTypedLine(start.Add(200*time.Millisecond), "codex")
	prompt := newTypedLine(start.Add(6*time.Second), "my number is 341")
	l := inputLine{sent: []typedLine{newTypedLine(start.Add(-time.Minute), "ls"), launch, prompt}}
	if got := agentLines(&l, start); len(got) != 1 || got[0].sum != prompt.sum {
		t.Fatalf("lines sent to the agent: %d, want only its prompt", len(got))
	}
	if got := agentLines(&inputLine{sent: []typedLine{launch}}, start); len(got) != 0 {
		t.Fatalf("only the launch line: got %d, want none (never sent anything)", len(got))
	}
}

// The line that started the agent is known by its words too: a process's
// start as read can be seconds before the Return that started it (seen live
// in a container: gemini's start read 2s early), so a time alone left
// "gemini" counted as sent to gemini, and a never-sent gemini was resumed
// into its start-up hook's id. Its words are the agent's command line.
func TestTheLaunchLineIsKnownByItsWords(t *testing.T) {
	start := time.Date(2026, 12, 18, 18, 9, 34, 0, time.UTC)
	launch := newTypedLine(start.Add(2*time.Second), "gemini")
	prompt := newTypedLine(start.Add(9*time.Second), "my number is 342")
	l := inputLine{sent: []typedLine{launch, prompt}}
	got := agentLinesOf(&l, start, "gemini", []string{"node", "/usr/local/bin/gemini"})
	if len(got) != 1 || got[0].sum != prompt.sum {
		t.Fatalf("lines sent to the agent: %d, want only its prompt", len(got))
	}
	// Its flags are its command line's too; a prompt that happens to be the
	// agent's name, long after its start, is a prompt.
	l = inputLine{sent: []typedLine{newTypedLine(start.Add(time.Second), "claude --model opus"), newTypedLine(start.Add(time.Minute), "claude")}}
	if got := agentLinesOf(&l, start, "claude", []string{"claude", "--model", "opus"}); len(got) != 1 {
		t.Fatalf("got %d, want the later line only", len(got))
	}
}
