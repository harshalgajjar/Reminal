// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// noticePatterns are every CLI notice pattern compiled lazily, each once.
func noticePatterns() []*lazyRegexp {
	var out []*lazyRegexp
	seen := map[*lazyRegexp]bool{}
	add := func(l *lazyRegexp) {
		if l != nil && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	rows := func(rs []loginRow) {
		for _, r := range rs {
			add(r.re)
			add(r.then)
		}
	}
	for _, rs := range harnessLoginScreens {
		rows(rs)
	}
	for _, rs := range harnessKeyRefusals {
		rows(rs)
	}
	rows(harnessLoginLines)
	rows(claudeExitNotices)
	rows(droidExitNotices)
	for _, ns := range harnessLimitNotices {
		for _, n := range ns {
			add(n.re)
		}
	}
	return out
}

// Every pattern compiles: compiled when first needed, one that does not
// would panic in a session host, not at its start.
func TestEveryNoticePatternCompiles(t *testing.T) {
	ps := noticePatterns()
	if len(ps) < 200 {
		t.Fatalf("only %d patterns found: a table is missing from noticePatterns", len(ps))
	}
	guarded := 0
	for _, p := range ps {
		if _, err := regexp.Compile(p.src); err != nil {
			t.Errorf("%q: %v", p.src, err)
		}
		if matchPrefixes(p.src) != nil {
			guarded++
		}
	}
	t.Logf("%d patterns, %d of them compiled only for a text starting with what a match starts with", len(ps), guarded)
}

// lazyNoticeCheckBudget is what TestLazyNoticePatternsMatchAsCompiled may
// take, under the race detector too: the release runs it in a test shard
// with a time limit of its own, on slower machines than a laptop.
const lazyNoticeCheckBudget = 60 * time.Second

// lazyNoMatchStride is how sparsely the lazy pattern is asked of the texts
// the compiled one does not match: one in this many.
const lazyNoMatchStride = 16

// raceTexts is about how many of the texts each pattern is run on under the
// race detector: there every regexp match allocates (the detector empties
// sync.Pool at random), the runtime lock it takes keeps the CPUs from
// sharing the work, and the whole corpus took minutes. The texts are read
// by pure functions, so the plain run of the same tests (the release shard
// runs both) reads every one; under the detector each pattern reads its own
// evenly spaced share, the shares of the patterns covering every text.
const raceTexts = 4096

// A pattern's prefixes never turn away a text it matches: over every row of
// every screen the tests read (flattened, as the notices are read, and with
// the rows under it joined on), the lazy pattern says what the compiled one
// says.
func TestLazyNoticePatternsMatchAsCompiled(t *testing.T) {
	start := time.Now()
	var texts []string
	err := filepath.WalkDir("testdata", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var flat []string
		for _, row := range strings.Split(stripANSI(string(b)), "\n") {
			f := strings.ToLower(strings.Join(strings.Fields(row), ""))
			if f == "" {
				continue
			}
			flat = append(flat, f)
			if at := wordAt(f); at > 0 {
				flat = append(flat, f[at:]) // from its first word, as core is
			}
		}
		for i := range flat {
			texts = append(texts, flat[i])
			j := flat[i]
			for k := i + 1; k < min(i+4, len(flat)); k++ {
				j += flat[k]
				texts = append(texts, j)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(texts)
	texts = slices.Compact(texts)
	// The lazy pattern says yes only where the compiled one does (it asks
	// that pattern, compiled, of what its prefixes let by), so the two can
	// differ only on a text the compiled pattern matches: each pattern is run
	// once on every text, and the lazy one asked of each text that matches.
	// Of the rest, it is asked every lazyNoMatchStride-th too, so its no is
	// read as well. The patterns are shared out over the CPUs; under the race
	// detector each is run on a share of the texts (raceTexts), the lazy one
	// asked of all of that share.
	ps := noticePatterns()
	stride := 1
	if raceDetector {
		stride = max(1, len(texts)/raceTexts)
	}
	var matched, asked atomic.Int64
	var next atomic.Int64
	var wg sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := int(next.Add(1)) - 1; i < len(ps); i = int(next.Add(1)) - 1 {
				p := ps[i]
				re := regexp.MustCompile(p.src)
				for j := i % stride; j < len(texts); j += stride {
					s := texts[j]
					want := re.MatchString(s)
					if !want && stride == 1 && j%lazyNoMatchStride != i%lazyNoMatchStride {
						continue
					}
					asked.Add(1)
					if got := p.MatchString(s); got != want {
						t.Errorf("%q on %q: lazy %v, compiled %v", p.src, s, got, want)
					}
					if want {
						matched.Add(1)
					}
				}
			}
		}()
	}
	wg.Wait()
	if matched.Load() < int64(max(1, 100/stride)) {
		t.Fatalf("only %d matches over %d texts: the screens read are not the CLIs'", matched.Load(), len(texts))
	}
	t.Logf("%d patterns on %d texts (each on 1 in %d), %d matches, the lazy pattern asked %d times: all alike", len(ps), len(texts), stride, matched.Load(), asked.Load())
	if took := time.Since(start); took > lazyNoticeCheckBudget {
		t.Errorf("took %v, over its budget of %v: the release test shard times out", took, lazyNoticeCheckBudget)
	}
}

func TestMatchPrefixes(t *testing.T) {
	for _, c := range []struct {
		src  string
		want []string // nil: none to tell by
		yes  []string
		no   []string
	}{
		{`^(?:you.?vehityour)`, []string{"you"}, []string{"youvehityour", "you'vehityour"}, []string{"yo", "your", "1234"}},
		{`^(?:please)?run/login`, []string{"plea", "run/"}, []string{"run/login", "pleaserun/login"}, []string{"run", "pleas"}},
		{`^(?:ab|cd)[xy]z`, []string{"abxz", "abyz", "cdxz", "cdyz"}, []string{"abyz!"}, []string{"abzz"}},
		{`^a{1,3}b`, []string{"a"}, []string{"ab", "aaab"}, []string{"b"}},
		{`^a{0,3}b`, []string{"a", "b"}, []string{"b", "aab"}, []string{"c"}},
		{`^(?:x|)yz`, []string{"xyz", "yz"}, []string{"yz"}, []string{"z"}},
		{`^[^x]y`, nil, nil, nil},         // too many
		{`^.{0,4}x`, nil, nil, nil},       // any character first
		{`limit`, nil, nil, nil},          // not anchored
		{`(?i)^limit`, nil, nil, nil},     // case folded
		{`^(?:a*)b`, nil, nil, nil},       // may start with anything a* leaves
		{`^(?:limit|x)|y`, nil, nil, nil}, // one branch not anchored
		{`^“kiro`, []string{"“k"}, []string{"“kiro"}, []string{"\"kiro"}},
	} {
		got := matchPrefixes(c.src)
		slices.Sort(got)
		want := slices.Clone(c.want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%q: prefixes %q, want %q", c.src, got, want)
		}
		l, re := lazyRE(c.src), regexp.MustCompile(c.src)
		for _, s := range append(append([]string{}, c.yes...), c.no...) {
			if l.MatchString(s) != re.MatchString(s) {
				t.Errorf("%q on %q: lazy %v, compiled %v", c.src, s, l.MatchString(s), re.MatchString(s))
			}
		}
		for _, s := range c.yes {
			if !re.MatchString(s) {
				t.Errorf("fixture: %q does not match %q", c.src, s)
			}
		}
	}
}

// A pattern is compiled only once something it could match is asked of it.
func TestLazyPatternCompilesOnlyWhenItCouldMatch(t *testing.T) {
	l := lazyRE(`^(?:you.?vehityour(?:session)?limit)$`)
	before := lazyCompiles.Load()
	for _, s := range []string{"1234", "user@host:~$", "yo"} {
		if l.MatchString(s) {
			t.Fatalf("%q matched", s)
		}
	}
	if l.re != nil || lazyCompiles.Load() != before {
		t.Fatal("compiled for texts no match could start")
	}
	if !l.MatchString("you'vehityoursessionlimit") || l.re == nil {
		t.Fatal("a notice is not matched, or matched without the pattern")
	}
}
