// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"regexp"
	"regexp/syntax"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

// lazyRegexp is a pattern compiled the first time a text it could match is
// asked of it. The CLIs' notices (harnessLoginScreens, harnessLimitNotices
// and the rest) are hundreds of patterns, many with long counted repeats,
// and compiled they were some 10 MB of every session host's heap, from its
// start, though a session runs one CLI at most, and a shell none. A screen
// of a shell's output is asked for every CLI's notices (the program in front
// not being one of them), so a pattern is compiled only for a text that
// starts with one of the few things a match of it can start with (prefixes),
// which a shell's rows almost never do: what MatchString says is what the
// compiled pattern says, always.
type lazyRegexp struct {
	src string

	once     sync.Once
	prefixes []string // nil: any text may match
	compile  sync.Once
	re       *regexp.Regexp
}

// lazyRE is src, compiled when first needed. A pattern that does not
// compile panics then, as regexp.MustCompile would have at the start: the
// tests ask every one of them (TestEveryNoticePatternCompiles).
func lazyRE(src string) *lazyRegexp { return &lazyRegexp{src: src} }

// lazyCompiles counts the patterns compiled, for the tests.
var lazyCompiles atomic.Int64

// MatchString reports whether s contains a match of the pattern.
func (l *lazyRegexp) MatchString(s string) bool {
	l.once.Do(func() { l.prefixes = matchPrefixes(l.src) })
	if l.prefixes != nil && !hasAnyPrefix(s, l.prefixes) {
		return false
	}
	return l.regexp().MatchString(s)
}

// regexp is the pattern compiled.
func (l *lazyRegexp) regexp() *regexp.Regexp {
	l.compile.Do(func() {
		l.re = regexp.MustCompile(l.src)
		lazyCompiles.Add(1)
	})
	return l.re
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// prefixLen and prefixesMax bound matchPrefixes: the prefixes are at most
// this many bytes, and there are at most this many of them.
const (
	prefixLen   = 4
	prefixesMax = 64
)

// matchPrefixes is, for a pattern anchored at the text's start, the texts
// one of which every match starts with, each non-empty; nil when there are
// none to tell by (a pattern not anchored there, one whose match can start
// with almost anything, or one that does not parse: the compile says why).
// A text that starts with none of them holds no match: a match starts where
// the text does, and starts with one of them.
func matchPrefixes(src string) []string {
	re, err := syntax.Parse(src, syntax.Perl)
	if err != nil || !anchoredAtStart(re) {
		return nil
	}
	ps, ok := prefixesOf(re, prefixLen)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		if p.s == "" {
			return nil // a match may start with anything
		}
		out = append(out, p.s)
	}
	return out
}

// anchoredAtStart says every match of re starts at the text's start.
func anchoredAtStart(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpBeginText:
		return true
	case syntax.OpCapture:
		return anchoredAtStart(re.Sub[0])
	case syntax.OpConcat:
		return len(re.Sub) > 0 && anchoredAtStart(re.Sub[0])
	case syntax.OpAlternate:
		for _, s := range re.Sub {
			if !anchoredAtStart(s) {
				return false
			}
		}
		return len(re.Sub) > 0
	}
	return false
}

// prefix is the start of a match: the whole of it (whole), or what it
// starts with.
type prefix struct {
	s     string
	whole bool
}

// prefixesOf is what every match of re starts with, one of them: each at
// most k bytes, a whole match only when it is shorter than that. ok false
// when there are too many to keep (prefixesMax), or re can match something
// this does not follow (any character, a case-folded one): then a match
// starts with anything.
func prefixesOf(re *syntax.Regexp, k int) ([]prefix, bool) {
	switch re.Op {
	case syntax.OpEmptyMatch, syntax.OpBeginText, syntax.OpEndText, syntax.OpBeginLine, syntax.OpEndLine,
		syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		// Zero width: what follows starts the match. Each only narrows
		// where one is, so taking it as matching anywhere is safe.
		return []prefix{{"", true}}, true
	case syntax.OpLiteral:
		if re.Flags&syntax.FoldCase != 0 {
			return nil, false
		}
		s := string(re.Rune)
		if len(s) > k {
			return []prefix{{s[:k], false}}, true
		}
		return []prefix{{s, true}}, true
	case syntax.OpCharClass:
		if re.Flags&syntax.FoldCase != 0 {
			return nil, false
		}
		var out []prefix
		for i := 0; i+1 < len(re.Rune); i += 2 {
			for r := re.Rune[i]; r <= re.Rune[i+1]; r++ {
				if len(out) >= prefixesMax || !utf8.ValidRune(r) {
					return nil, false
				}
				s := string(r)
				if len(s) > k {
					out = append(out, prefix{s[:k], false})
				} else {
					out = append(out, prefix{s, true})
				}
			}
		}
		return out, len(out) > 0
	case syntax.OpCapture:
		return prefixesOf(re.Sub[0], k)
	case syntax.OpConcat:
		// Each part goes on the prefixes of the parts before it, while
		// they are whole matches of those parts and short of k. Where a
		// part cannot be followed (or would make too many), the prefixes so
		// far are what every match starts with.
		cur := []prefix{{"", true}}
		for _, sub := range re.Sub {
			var next []prefix
			ok := true
			for _, p := range cur {
				if !p.whole || len(p.s) >= k {
					next = append(next, prefix{p.s, false})
					continue
				}
				var ps []prefix
				if ps, ok = prefixesOf(sub, k-len(p.s)); !ok {
					break
				}
				for _, q := range ps {
					next = append(next, prefix{p.s + q.s, q.whole})
				}
				if len(next) > prefixesMax {
					ok = false
					break
				}
			}
			if !ok {
				for i := range cur {
					cur[i].whole = false
				}
				return dedupPrefixes(cur), true
			}
			cur = dedupPrefixes(next)
		}
		return cur, true
	case syntax.OpAlternate:
		var out []prefix
		for _, sub := range re.Sub {
			ps, ok := prefixesOf(sub, k)
			if !ok {
				return nil, false
			}
			out = append(out, ps...)
			if len(out) > prefixesMax {
				return nil, false
			}
		}
		return dedupPrefixes(out), true
	case syntax.OpQuest:
		ps, ok := prefixesOf(re.Sub[0], k)
		if !ok {
			return nil, false
		}
		return dedupPrefixes(append(ps, prefix{"", true})), true
	case syntax.OpPlus, syntax.OpRepeat:
		// A match starts with one of the first's, and may go on with more.
		ps, ok := prefixesOf(re.Sub[0], k)
		if !ok {
			return nil, false
		}
		out := make([]prefix, 0, len(ps)+1)
		for _, p := range ps {
			out = append(out, prefix{p.s, false})
		}
		if re.Op == syntax.OpRepeat && re.Min == 0 {
			out = append(out, prefix{"", true})
		}
		return dedupPrefixes(out), true
	case syntax.OpStar:
		return []prefix{{"", true}, {"", false}}, true
	}
	return nil, false // any character, and the rest: anything
}

// dedupPrefixes is ps with each kept once, in order.
func dedupPrefixes(ps []prefix) []prefix {
	seen := make(map[prefix]bool, len(ps))
	out := ps[:0]
	for _, p := range ps {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
