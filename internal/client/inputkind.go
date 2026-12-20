// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"crypto/sha256"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// terminalReplyRe matches what a terminal sends on its own, not a person:
// answers to the program's queries (cursor position, device attributes,
// status, colours, version) and focus in/out. A program that asks every
// prompt (fish), or a window switched to and from, would otherwise read as
// someone typing into a tab nobody is at.
var terminalReplyRe = regexp.MustCompile(
	`\x1b\[\d*(;\d*)?R` + // cursor position report
		`|\x1b\[[?>=]?[\d;]*c` + // device attributes
		`|\x1b\[\??\d*(;\d*)*n` + // device status report
		`|\x1b\[[IO]` + // focus in / out
		`|\x1b\][^\x07\x1b]*(\x07|\x1b\\)` + // OSC reply (colour queries …)
		`|\x1bP[^\x1b]*\x1b\\`) // DCS reply (version, settings)

// typedByPerson says whether keys from a viewer or the host terminal hold
// anything a person sent, once the terminal's own replies are taken out.
func typedByPerson(b []byte) bool { return len(personKeys(b)) > 0 }

// personKeys are the keys in b a person sent: b without the terminal's own
// replies.
func personKeys(b []byte) []byte { return terminalReplyRe.ReplaceAll(b, nil) }

// inputLine follows whether the keys sent to a session left something typed
// and not yet sent on its input line (draft): printable keys start one; a
// Return sends it, Ctrl-C or Ctrl-U clears it. A paste is typed, its line
// ends included (they do not send it); other key sequences (arrows, function
// keys) change nothing. It errs toward a draft: a line cleared some other way
// (Esc Esc, backspacing it away) still reads as one until the next Return or
// turn, so a sleep asks rather than drops what was typed.
type inputLine struct {
	draft bool
	paste bool      // inside a bracketed paste
	at    time.Time // when keys last came (Agent.feedTyping)
	turn  time.Time // the last turn its agent's hook said began (Agent.noteTurn)
	// line is the text on the input line now, as the keys made it; sent,
	// the last typedKept lines a Return sent, each kept as when and a hash
	// of its words, never its text: what reminal knows was said in this
	// terminal, to tell its agent's conversation from a sibling's
	// (convByPrompts). In memory only, never sent anywhere.
	line []byte
	sent []typedLine
	// started is the agent the last line sent would start, were it typed at
	// a shell's prompt (typedAgentOf): its program and words only, as a
	// restore record keeps them for an agent in front.
	started typedAgent
}

// typedAgent is an agent a line sent would start: its program, its words,
// and when the line was sent.
type typedAgent struct {
	prog string
	args []string
	at   time.Time
}

// typedAgentOf is the agent a line typed at a shell's prompt starts, if any:
// the program of one of its commands ("claude", "cd /w && claude",
// "FOO=1 claude --model opus") that is a known agent (resumers), with that
// command's words, the program first by its name. The last such command,
// when there are several. "", nil when none starts one.
func typedAgentOf(line string) (string, []string) {
	var prog string
	var args []string
	for _, cmd := range strings.FieldsFunc(strings.NewReplacer("&&", "\n", "||", "\n", ";", "\n").Replace(line), func(r rune) bool { return r == '\n' }) {
		words := strings.Fields(cmd)
		for len(words) > 0 && shellAssignment(words[0]) {
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		name := filepath.Base(words[0])
		if _, ok := resumers[name]; ok {
			prog, args = name, append([]string{name}, words[1:]...)
		}
	}
	return prog, args
}

// shellAssignment: a word that sets a variable for the command after it
// ("FOO=1").
func shellAssignment(w string) bool {
	i := strings.IndexByte(w, '=')
	if i <= 0 {
		return false
	}
	for j, r := range w[:i] {
		if !(r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (j > 0 && r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

// typedLine is a line sent on a session's input line: when, the hash of
// its words (wordsSum) and how many words it has (words: lines sent in one
// burst may be kept by the agent as one message, burstHolds); cmd, a
// command to the agent itself (/clear), which is in no conversation.
type typedLine struct {
	at    time.Time
	sum   [32]byte
	words int
	cmd   bool
}

// newTypedLine is text, sent at at.
func newTypedLine(at time.Time, text string) typedLine {
	return typedLine{at: at, sum: wordsSum(text), words: len(strings.Fields(text)), cmd: strings.HasPrefix(strings.TrimSpace(text), "/")}
}

// wordsSum is the hash of text's words, their spacing made one space: how
// an agent keeps a line may differ from how it was typed (a paste's line
// ends, trailing spaces).
func wordsSum(text string) [32]byte {
	return sha256.Sum256([]byte(strings.Join(strings.Fields(text), " ")))
}

// typedKept is how many sent lines a session keeps.
const typedKept = 50

// typedClock stamps a sent line (a test's own).
var typedClock = time.Now

// send keeps the line on the input line as sent now, if it holds anything.
func (l *inputLine) send() {
	if text := string(l.line); strings.TrimSpace(text) != "" {
		if prog, args := typedAgentOf(text); prog != "" {
			l.started = typedAgent{prog: prog, args: args, at: typedClock()}
		}
		l.sent = append(l.sent, newTypedLine(typedClock(), text))
		if len(l.sent) > typedKept {
			l.sent = slices.Delete(l.sent, 0, len(l.sent)-typedKept)
		}
	}
	l.line = l.line[:0]
}

// sentSince is a copy of the lines sent at or after t.
func (l *inputLine) sentSince(t time.Time) []typedLine {
	var out []typedLine
	for _, s := range l.sent {
		if !s.at.Before(t) {
			out = append(out, s)
		}
	}
	return out
}

// turnBegan is a turn the agent's hook said began at t: what was typed
// before it went in with it (the hook fires on the prompt sent); keys typed
// since are a new draft. A turn read off the screen alone says nothing of
// what was typed (it may be the agent going on by itself), so only the
// hook's counts.
func (l *inputLine) turnBegan(t time.Time) {
	if !t.After(l.turn) {
		return
	}
	l.turn = t
	if !l.at.After(t) {
		l.draft = false
	}
}

func (l *inputLine) feed(b []byte) {
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c == 0x1b {
			rest := b[i:]
			switch {
			case bytes.HasPrefix(rest, pasteStart):
				l.paste = true
				i += len(pasteStart) - 1
			case bytes.HasPrefix(rest, pasteEnd):
				l.paste = false
				i += len(pasteEnd) - 1
			default:
				i += escLen(b[i:]) - 1
			}
			continue
		}
		switch {
		case l.paste:
			l.draft = true
			l.line = append(l.line, c)
		case c == '\r' || c == '\n':
			l.draft = false
			l.send()
		case c == 0x03 || c == 0x15: // Ctrl-C, Ctrl-U
			l.draft = false
			l.line = l.line[:0]
		case c == 0x7f || c == 0x08: // Backspace: its last character
			_, n := utf8.DecodeLastRune(l.line)
			l.line = l.line[:len(l.line)-n]
		case c == 0x17: // Ctrl-W: its last word
			l.line = bytes.TrimRight(l.line, " ")
			l.line = l.line[:bytes.LastIndexByte(l.line, ' ')+1]
		case c >= 0x20:
			l.draft = true
			l.line = append(l.line, c)
		}
	}
}

// escLen is the length of the key sequence at b (b[0] is ESC): a CSI to its
// final byte, an SS3 key, or ESC and the key pressed with Alt.
func escLen(b []byte) int {
	if len(b) < 2 {
		return 1
	}
	switch b[1] {
	case '[':
		for j := 2; j < len(b); j++ {
			if b[j] >= 0x40 && b[j] <= 0x7e {
				return j + 1
			}
		}
		return len(b)
	case 'O':
		return min(3, len(b))
	}
	return 2
}
