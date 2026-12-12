// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import "strings"

// linksPerLine is libghostty's VT output with every hyperlink (OSC 8) ended
// on the line it is in. The formatter ends a link only before the next cell
// it writes outside it, which is often rows later (blank rows write nothing).
// But what it gives is taken a line at a time (lines trimmed at the seam with
// the screen, dropped as repaints, cut to a budget), and a line whose link is
// ended only on a line that was dropped leaves
// the viewer's terminal in it: every cell written after is part of the link,
// and xterm.js draws each one underlined (dashed), whatever SGR says, since a
// reset does not end a link. So each line that ends inside a link ends it,
// and the line after opens it again before its first text, when that text is
// still the link's (no other OSC 8 came first: a wrapped address).
func linksPerLine(s string) string {
	if !strings.Contains(s, "\x1b]8;") {
		return s
	}
	const end = "\x1b]8;;\x1b\\"
	var b strings.Builder
	b.Grow(len(s) + 64)
	open := ""    // the sequence that opened the link in force, "" for none
	pending := "" // a link ended at a line's end, to open again before the next text
	for i := 0; i < len(s); {
		c := s[i]
		if c == 0x1b && i+1 < len(s) && s[i+1] == ']' {
			j, term := oscEnd(s, i+2)
			seq := s[i:j]
			body := s[i+2 : j-term]
			if !strings.HasPrefix(body, "8;") {
				b.WriteString(seq)
				i = j
				continue
			}
			pending = ""
			params := body[2:]
			if k := strings.IndexByte(params, ';'); k >= 0 && params[k+1:] != "" {
				open = seq
				b.WriteString(seq)
			} else if open != "" {
				open = ""
				b.WriteString(seq)
			} // an end with no link in force adds nothing
			i = j
			continue
		}
		if c == 0x1b {
			// Any other sequence (SGR, a step) passes as it is, whole.
			j := min(i+2, len(s))
			if j == i+2 && s[i+1] == '[' {
				for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
					j++
				}
				j = min(j+1, len(s))
			}
			b.WriteString(s[i:j])
			i = j
			continue
		}
		switch {
		case c == '\n' || c == '\r':
			if open != "" {
				b.WriteString(end)
				pending, open = open, ""
			}
		case pending != "" && c != ' ':
			b.WriteString(pending)
			open, pending = pending, ""
		}
		b.WriteByte(c)
		i++
	}
	if open != "" {
		b.WriteString(end)
	}
	return b.String()
}

// oscEnd is the index just past the OSC string that starts its body at i,
// and how many bytes its terminator (BEL or ESC \) takes; an unterminated
// one runs to the end.
func oscEnd(s string, i int) (int, int) {
	for ; i < len(s); i++ {
		if s[i] == 0x07 {
			return i + 1, 1
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
			return i + 2, 2
		}
	}
	return len(s), 0
}
