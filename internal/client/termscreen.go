// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"errors"
	"fmt"
	"hash/fnv"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"reminal/internal/session"
	"reminal/internal/vtwasm"
)

// sessionScreen is the session's own copy of its terminal: what the program
// in it drew, kept the way a terminal keeps it, so a viewer that joins is
// shown it. A resize re-wraps the scrollback to the new width, bottom-anchored,
// as a terminal's own does (vtwasm): a narrower screen loses nothing, and a
// line wrapped for one width is re-wrapped for another. Safe for concurrent
// use: the agent reads it under screenMu, and the attention probe and tests
// read it as they do.
type sessionScreen struct {
	t *vtwasm.Terminal
	// mu guards everything below: what is kept of the terminal's answers
	// (vtwasm serializes the calls into it itself).
	mu sync.Mutex
	// maxLines bounds History: the terminal keeps whole pages of rows, so
	// its own bound is loose, and what it keeps past this is not shown.
	maxLines int
	// gen counts the changes to it (a write, a resize): History and Render
	// are kept for the gen they were made at, so a join to a session that
	// has not moved formats nothing. historyGen and renderGen are gen+1 of
	// what each was made at; zero, never made.
	gen                   uint64
	history               []string
	historyKey            string
	historyGen, renderGen uint64
	// historyStamp is historyStampLocked as of history: a change that left
	// the scrollback as it was (the screen below it redrawn, a clock, a
	// spinner) formats none of it again.
	historyStamp historyStamp
	// head is the history's first lines, kept so only what scrolled off
	// since is formatted (formatHistoryLocked); headWhy is why it was
	// dropped since, headRedo why the last format was of all of it ("",
	// it was not). fullHistory formats all of it every time, for a test.
	head              historyHead
	headWhy, headRedo string
	fullHistory       bool
	render            string
	// mainHistory is the history as of the main screen, held while a
	// program is on the alternate screen: the terminal formats only the
	// screen it is on, and the alternate one has no scrollback, so a join
	// to vim or a full-screen Claude Code would paint none. Nothing scrolls
	// off the main screen while the program is on the other, so it is as
	// it was at the switch (refreshed at the switch, Write).
	mainHistory    []string
	mainHistoryKey string
	// tail is the end of the last write (entersAltScreen).
	tail []byte
	// failed is the first write the terminal refused (memory it would not
	// give): from then on its copy is not what the program drew (Err).
	failed error
	// pruned says the terminal let the history's oldest lines go since
	// TakePruned was last asked.
	pruned bool
	// count is how many lines its history holds (uncapped) when it held
	// count.rows rows: kept so a resize need not format all of it
	// (HistoryLines).
	count lineCount
	// savedCursor says a program saved the cursor (DECSC) since the terminal
	// was made: what a terminal made again (Renew) would not carry.
	savedCursor bool
	// renewAt is the memory its terminal is renewed past (Renew): what it
	// held when it was made or last renewed, or last could not be, and
	// renewSlack more.
	renewAt uint64
}

// newSessionScreen is a screen of cols by rows keeping at most maxLines of
// scrollback (none past the default when maxLines is not positive).
func newSessionScreen(cols, rows, maxLines int) (*sessionScreen, error) {
	if maxLines <= 0 {
		maxLines = defaultScreenLines
	}
	t, err := vtwasm.New(cols, rows, maxLines*historyRowsPerLine)
	if err != nil {
		return nil, err
	}
	return &sessionScreen{t: t, maxLines: maxLines, renewAt: t.MemorySize() + renewSlack}, nil
}

// defaultScreenLines bounds the scrollback when no limit was set.
const defaultScreenLines = 20000

// historyRowsPerLine is how many rows the terminal keeps for each line of
// the bound: its own cap counts rows, and a line re-wrapped for a narrower
// screen is more of them (180 columns to a phone's 60 is three), so a cap of
// maxLines rows lost two thirds of a long session's oldest lines as the
// phone joined. Four keeps every line through a 240-to-60 narrowing; what
// History hands out is still at most maxLines lines.
const historyRowsPerLine = 4

func (s *sessionScreen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The switch can be split across two writes: the end of the last one
	// is read with the start of this one too.
	seam := append(s.tail, p[:min(len(p), altTail)]...)
	sw := entersAltScreen(p) || entersAltScreen(seam)
	if savesCursor(p) || savesCursor(seam) {
		s.savedCursor = true
	}
	if len(p) >= altTail {
		s.tail = append(s.tail[:0], p[len(p)-altTail:]...)
	} else {
		s.tail = append(s.tail[:0], seam[max(0, len(seam)-altTail):]...)
	}
	if sw && !s.t.AltScreen() {
		// What scrolled off up to now, kept for a join while the program
		// is on the alternate screen.
		s.historyLocked()
		s.dropHeadLocked("alternate screen")
	}
	s.gen++
	n, err := s.t.Write(p)
	if err != nil && s.failed == nil {
		s.failed = err
	}
	return n, err
}

// entersAltScreen says p switches to the alternate screen: DECSET 1049, 1047
// or 47, as full-screen programs do, alone or among other modes
// ("ESC[?1049;2004h").
func entersAltScreen(p []byte) bool {
	if !bytes.Contains(p, decsetStart) {
		return false // most writes, read without the regexp
	}
	for _, m := range decset.FindAllSubmatch(p, -1) {
		for _, mode := range bytes.Split(m[1], []byte(";")) {
			switch string(mode) {
			case "1049", "1047", "47":
				return true
			}
		}
	}
	return false
}

// savesCursor says p saves the cursor: DECSC (ESC 7) or SCOSC (CSI s).
func savesCursor(p []byte) bool {
	return bytes.Contains(p, []byte("\x1b7")) || bytes.Contains(p, []byte("\x1b[s"))
}

// renewSlack is how much more memory than it held when made (or last
// renewed) its terminal holds before it is renewed: below it, making it
// again is work for little.
const renewSlack = 8 << 20

// Renew makes its terminal again, holding the same (vtwasm.Renew), once it
// holds renewSlack more memory than when it was made or last renewed: a
// wasm instance never gives memory back, so what a burst of output, and the
// reads of it, grew stays the session's until it is. Not after a program
// saved the cursor (savedCursor), which the terminal made again would not
// carry. Nothing it shows changes, so nothing kept of it (gen) does. It
// says whether it was made again.
//
// The screen is not held while its terminal is made again (seconds, for a
// full scrollback), and the terminal only to copy it and to take the new
// one, which it takes only if nothing changed it meanwhile
// (vtwasm.ErrChanged): a write meanwhile, a program saving the cursor among
// them, keeps the terminal as it is.
func (s *sessionScreen) Renew() bool {
	s.mu.Lock()
	if s.savedCursor || s.t.MemorySize() < s.renewAt {
		s.mu.Unlock()
		return false
	}
	s.mu.Unlock()
	err := s.t.Renew()
	s.mu.Lock()
	defer s.mu.Unlock()
	if errors.Is(err, vtwasm.ErrChanged) {
		return false // tried again at a quiet save
	}
	// Renewed or not, not tried again until it grows by as much again:
	// one that could not be (its state, or one not made the same) is
	// formatted whole for nothing each time.
	s.renewAt = s.t.MemorySize() + renewSlack
	return err == nil
}

// decset is a DEC private mode set, its modes captured.
var decset = regexp.MustCompile(`\x1b\[\?([0-9;]+)h`)

// decsetStart is how every DEC private mode sequence starts.
var decsetStart = []byte("\x1b[?")

// altTail is how much of the last write is kept to find a switch split
// across two: longer than any DECSET that holds one.
const altTail = 32

// Resize makes it cols by rows, re-wrapping its scrollback. A height change
// is done as the viewer's xterm.js does it, since what the viewer shows is
// what the person sees and what the program redraws over: a shrink first
// drops the rows below the cursor, then scrolls the top into history, so
// the cursor ends on the bottom row; a grow with the cursor there pulls the
// rows back out of history (the terminal does that itself). The terminal on
// its own kept the rows below the cursor on a shrink, so after a phone
// keyboard closed Claude Code's cursor was not on the bottom row, its grow
// added blank rows, and its redraw left a stale copy of its frame in the
// history, shown twice by every join.
func (s *sessionScreen) Resize(cols, rows int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen++
	s.dropHeadLocked("resize")
	// The count of the history's lines is carried across (HistoryLines):
	// the screen's top left marked before, and the lines between where it
	// went and the screen's top now counted (shiftLocked). Not on the
	// alternate screen, whose resize re-wraps the main screen out of sight:
	// it is counted again later.
	alt := s.t.AltScreen()
	var firstBefore string
	lines, tracked := 0, false
	if !alt {
		lines = s.linesLocked()
		firstBefore = s.count.first
		tracked = s.count.valid && s.t.Mark() == nil
	}
	defer func() {
		s.count.valid = false
		if !tracked {
			return
		}
		first := s.firstLineLocked()
		if first != firstBefore {
			// The re-wrap took the scrollback past its budget: its oldest
			// lines went.
			s.pruned = true
			return
		}
		if d, ok := s.shiftLocked(); ok {
			s.count = lineCount{valid: true, lines: lines + d, rows: s.t.ScrollbackRows(), first: first}
		}
	}()
	if _, h := s.t.Size(); rows < h && !alt {
		if x, y := s.t.Cursor(); y < h-1 {
			if drop := min(h-rows, h-1-y); drop > 0 {
				// Delete the rows under the cursor (DL at the row below
				// it, the cursor put back), which leaves blank rows at the
				// bottom: the terminal trims those before it scrolls.
				_, _ = s.t.Write([]byte(fmt.Sprintf("\x1b[%d;1H\x1b[%dM\x1b[%d;%dH", y+2, drop, y+1, x+1)))
			}
		}
	}
	_ = s.t.Resize(cols, rows)
}

// Gen is how many times it has changed: what a cache of it is kept by.
func (s *sessionScreen) Gen() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen
}

func (s *sessionScreen) Width() int  { c, _ := s.t.Size(); return c }
func (s *sessionScreen) Height() int { _, r := s.t.Size(); return r }

// Render is the screen, a row a line joined by "\n", exactly Height rows,
// each row's colours and styles its own.
func (s *sessionScreen) Render() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.renderGen == s.gen+1 {
		return s.render
	}
	out, err := s.t.Screen()
	if err != nil {
		out = ""
	}
	rows := splitRows(out)
	h := s.Height()
	if len(rows) > h {
		rows = rows[len(rows)-h:]
	}
	for len(rows) < h {
		rows = append(rows, "")
	}
	s.render, s.renderGen = strings.Join(rows, "\n"), s.gen+1
	return s.render
}

// CursorPosition is the cursor's cell on the screen, 0-based.
func (s *sessionScreen) CursorPosition() uv.Position {
	x, y := s.t.Cursor()
	return uv.Pos(x, y)
}

func (s *sessionScreen) IsAltScreen() bool { return s.t.AltScreen() }

// History is what scrolled off the top, oldest first, the last maxLines of
// it: a line each as the program wrote it (the rows a long line wrapped
// onto joined again), with its styles. A viewer of any width wraps them anew.
func (s *sessionScreen) History() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.historyLocked()
}

// historyLocked is History under mu.
func (s *sessionScreen) historyLocked() []string {
	if s.t.AltScreen() {
		s.history, s.historyKey = s.mainHistory, s.mainHistoryKey
		return s.history
	}
	if s.historyGen == s.gen+1 {
		return s.history
	}
	stamp := s.historyStampLocked()
	if s.historyGen != 0 && stamp.ok && stamp == s.historyStamp {
		s.historyGen = s.gen + 1
		return s.history
	}
	s.historyStamp = stamp
	rows, err := s.formatHistoryLocked()
	s.count = lineCount{valid: err == nil, lines: len(rows), rows: s.t.ScrollbackRows(), first: s.firstLineLocked()}
	if len(rows) > s.maxLines {
		rows = rows[len(rows)-s.maxLines:]
	}
	s.history, s.historyGen = rows, s.gen+1
	h := fnv.New64a()
	for _, ln := range s.history {
		h.Write([]byte(ln))
		h.Write([]byte{0})
	}
	s.historyKey = strconv.Itoa(len(s.history)) + ":" + strconv.FormatUint(h.Sum64(), 16)
	s.mainHistory, s.mainHistoryKey = s.history, s.historyKey
	return s.history
}

// formatHistoryLocked is the history formatted, a line each, uncapped. Rows
// that scrolled off are never written again, so the lines of the rows up to
// where a line last started (s.head) are kept from one call to the next,
// and only the rows from there on are formatted: the lines a session's
// output scrolled off since, and the line still wrapping onto the screen.
// History is those two joined, byte for byte as a format of all of it gives
// (vtwasm.HistoryPart). The kept lines are dropped, and all of it formatted
// again, once anything may have changed them (headStaleLocked).
func (s *sessionScreen) formatHistoryLocked() ([]string, error) {
	n := s.t.ScrollbackRows()
	cols, _ := s.t.Size()
	if why := s.headStaleLocked(n, cols); why != "" {
		s.dropHeadLocked(why)
	}
	s.headRedo, s.headWhy = s.headWhy, ""
	if s.fullHistory {
		s.headRedo = "full"
		return s.formatAllLocked()
	}
	// The last row a line starts on: the lines before it are kept.
	h := &s.head
	b := h.b
	nb, err := s.t.LastPartStart(max(b+1, n-headSearch), n-1)
	if err != nil {
		return s.formatAllLocked()
	}
	nb = max(nb, b)
	lines := h.lines
	if nb > b {
		mid, err := s.t.HistoryPart(b, nb-1)
		if err != nil {
			return s.formatAllLocked()
		}
		lines = append(lines, splitPart(mid)...)
	}
	tail, err := s.t.HistoryRows(nb, n-1)
	if err != nil {
		return s.formatAllLocked()
	}
	// h.lines is no longer than its array: whatever is added to it is
	// added to a copy, never under the history handed out.
	all := append(lines, splitRows(tail)...)
	*h = historyHead{}
	if nb > 0 {
		top, terr := s.t.HistoryPart(0, min(headEdge, nb)-1)
		edge, eerr := s.t.HistoryPart(max(0, nb-headEdge), nb-1)
		if terr == nil && eerr == nil && s.t.Pin(nb) == nil {
			*h = historyHead{ok: true, b: nb, lines: all[:len(lines):len(lines)], rows: n, cols: cols, top: top, edge: edge}
		}
	}
	return all, nil
}

// formatAllLocked is the history formatted whole, nothing kept.
func (s *sessionScreen) formatAllLocked() ([]string, error) {
	s.head = historyHead{}
	if s.headRedo == "" {
		s.headRedo = "error"
	}
	out, err := s.t.History()
	if err != nil {
		return nil, err
	}
	return splitRows(out), nil
}

// historyHead is the lines of the history's rows 0 to b-1, formatted
// (formatHistoryLocked), and what it was kept with: the scrollback's rows
// and the width then, its first rows and its rows just before b formatted.
type historyHead struct {
	ok        bool
	b         int
	lines     []string
	rows      int
	cols      int
	top, edge string
}

// headSearch is how many of the history's last rows are asked of for where
// a line starts (vtwasm.LastPartStart): a line wrapped over more rows than
// that, at the end, is formatted again each time, as all of it was before.
const headSearch = 32

// headEdge is how many rows at each end of the kept lines are read again to
// tell they are the same.
const headEdge = 2

// headStaleLocked is why the kept lines (s.head) may no longer be the
// history's first, "" when they are. Rows that scrolled off change only
// all together: cleared (ED 3), reset (RIS), re-wrapped (a resize), the
// oldest let go at the bound, or the terminal made again (Renew). Each of
// those either drops them (dropHeadLocked: a resize, a new bound, the
// alternate screen, whose switch is a program's redraw), leaves fewer rows,
// or moves the row pinned where they end (vtwasm.Pin) from where it was,
// or lets it go. The rows at both of their ends are read again as well.
func (s *sessionScreen) headStaleLocked(n, cols int) string {
	h := &s.head
	switch {
	case s.headWhy != "":
		return s.headWhy
	case !h.ok:
		return "none kept"
	case cols != h.cols:
		return "width"
	case n < h.rows:
		return "fewer rows"
	}
	if x, y, ok := s.t.Pinned(); !ok || x != 0 || y != h.b {
		return "moved"
	}
	top, terr := s.t.HistoryPart(0, min(headEdge, h.b)-1)
	edge, eerr := s.t.HistoryPart(max(0, h.b-headEdge), h.b-1)
	if terr != nil || eerr != nil || top != h.top || edge != h.edge {
		return "ends"
	}
	return ""
}

// dropHeadLocked drops the kept lines of the history (s.head), for why.
func (s *sessionScreen) dropHeadLocked(why string) {
	s.head = historyHead{}
	if s.headWhy == "" {
		s.headWhy = why
	}
}

// historyStamp tells, without formatting the whole scrollback, that it is
// the one History was last made from: rows that scrolled off are never
// written again, so what changes it is rows scrolling off (more of them, or
// the oldest let go at its budget: its first rows), a clear (fewer), a
// re-wrap (its width) or its bound. Its first and last rows are read, a few
// each, and how many there are.
type historyStamp struct {
	ok              bool
	rows, cols, max int
	head, tail      string
}

// historyStampRows is how many rows at each end historyStamp reads.
const historyStampRows = 8

func (s *sessionScreen) historyStampLocked() historyStamp {
	cols, _ := s.t.Size()
	st := historyStamp{ok: true, rows: s.t.ScrollbackRows(), cols: cols, max: s.maxLines}
	if st.rows == 0 {
		return st
	}
	var herr, terr error
	st.head, herr = s.t.HistoryRows(0, min(historyStampRows, st.rows)-1)
	st.tail, terr = s.t.HistoryRows(max(0, st.rows-historyStampRows), st.rows-1)
	st.ok = herr == nil && terr == nil
	return st
}

// HistoryKey names History's content: the same while what scrolled off is
// the same, however the screen below it changed.
func (s *sessionScreen) HistoryKey() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.historyLocked()
	return s.historyKey
}

// HistoryLen is how many rows have scrolled off: cheap, read on every write
// to notice a clear (ESC[3J), when it falls.
func (s *sessionScreen) HistoryLen() int { return s.t.ScrollbackRows() }

// SetMaxLines bounds its scrollback to n lines.
func (s *sessionScreen) SetMaxLines(n int) {
	if n <= 0 {
		n = defaultScreenLines
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen++
	s.dropHeadLocked("bound")
	s.maxLines = n
	s.t.SetMaxLines(n * historyRowsPerLine)
}

// ClearScrollback forgets what scrolled off (ED 3, as a program clears it).
func (s *sessionScreen) ClearScrollback() { _, _ = s.Write([]byte("\x1b[3J")) }

// Err is why its terminal can no longer be used (a call into it trapped,
// ran past its memory or its time limit, or refused a write), or nil. Once it is not nil
// read of it is empty: its owner stops using it (Agent.dropFailedScreenLocked).
func (s *sessionScreen) Err() error {
	if err := s.t.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failed
}

// Close frees it.
func (s *sessionScreen) Close() { s.t.Close() }

// splitRows is the formatter's output a row (or line) each, without the
// resets it opens and closes each with: a row of plain text is just its
// text, and whoever paints the rows resets between them.
func splitRows(out string) []string {
	out = strings.TrimSuffix(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	if out == "" {
		return nil
	}
	return trimResets(strings.Split(out, "\n"))
}

// splitPart is splitRows for a part of the formatter's output that more
// follows, after a line break (vtwasm.HistoryPart): its last line is kept
// though empty (a blank row), as splitRows of the whole keeps it.
func splitPart(out string) []string {
	return trimResets(strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n"))
}

// trimResets is rows without the resets each opens and closes with.
func trimResets(rows []string) []string {
	for i, r := range rows {
		for strings.HasPrefix(r, sgrReset) {
			r = r[len(sgrReset):]
		}
		for strings.HasSuffix(r, sgrReset) {
			r = r[:len(r)-len(sgrReset)]
		}
		rows[i] = r
	}
	return rows
}

// sgrReset turns every colour and style off.
const sgrReset = "\x1b[0m"

// Cause is why it can no longer be used (Err), named for a log: its
// terminal's own failure (vtwasm.Cause), else a write it refused, with that
// write's kind; "" while it can be used.
func (s *sessionScreen) Cause() string {
	if err := s.t.Err(); err != nil {
		return vtwasm.Cause(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed != nil {
		return "write refused: " + vtwasm.Cause(s.failed)
	}
	return ""
}

// dropFailedScreenLocked stops using the session's screen once its terminal
// has failed (sessionScreen.Err), and says so: every read of it would be
// empty, and a join would be painted a blank screen with no history, the
// attention and login readers would read nothing. Without it, viewers are
// given the raw output instead, as with REMINAL_SNAPSHOT=0, until one is
// made again (rebuildScreenLocked). Each drop leaves a line in the session's
// events log, with its cause and nothing of what was on the screen. The
// person at the terminal is told nothing of the first, made good at the next
// output, which would only land in the middle of their work; once, when a
// copy made again fails too, that viewers may see it look off for a while.
// Caller holds screenMu, and lets it go with unlockScreen, which gives the
// notice and the line; true when it was dropped.
func (a *Agent) dropFailedScreenLocked() bool {
	if a.screen == nil {
		return false
	}
	err := a.screen.Err()
	if err == nil {
		return false
	}
	l := &a.screenLost
	if l.drops == 1 {
		a.notifyLocked("  reminal: rebuilding this session's screen for viewers. Until something new appears here, anyone who opens it may see it look a little off.\n")
	}
	// Failing again soon after the last was made: the output may be what
	// breaks it, so wait before the next, longer each time.
	now := screenNow()
	if l.drops > 0 && now.Sub(l.builtAt) < screenRebuildCalm {
		l.wait = min(max(2*l.wait, screenRebuildFirst), screenRebuildMax)
	} else {
		l.wait = 0
	}
	l.drops++
	l.retryAt = now.Add(l.wait)
	why, _, _ := strings.Cut(err.Error(), "\n") // not wazero's stack trace
	next := "at the next output"
	if l.wait > 0 {
		next = "at the next output after " + l.wait.String()
	}
	a.screenLogs = append(a.screenLogs, fmt.Sprintf("copy of the screen dropped (%d this session): %s (%s); made again %s",
		l.drops, a.screen.Cause(), why, next))
	a.screen.Close()
	a.screen = nil
	a.resizeSegs = nil
	a.segsGen++
	return true
}

// screenLoss is what a session keeps of its copies of the screen that
// failed: how many, and when one may be made again.
type screenLoss struct {
	drops   int
	builtAt time.Time     // when one was last made again
	wait    time.Duration // the last drop's wait before the next
	retryAt time.Time     // one is made again from then on; zero, none dropped
}

// A copy that fails within screenRebuildCalm of being made again waits
// before the next: screenRebuildFirst, then twice the last wait, at most
// screenRebuildMax. One that fails later than that is made again at once.
const (
	screenRebuildCalm  = 10 * time.Minute
	screenRebuildFirst = time.Minute
	screenRebuildMax   = time.Hour
)

// rebuildScreenLocked makes the session's copy of its screen again once one
// was dropped (dropFailedScreenLocked) and its wait is over: fresh, at the
// terminal's size and with the session's bound on its scrollback, so joins,
// the login and limit reads and transcripts come back. Called as output is
// recorded, before it is written, so the copy is of the output from then
// on: what came before is not replayed into it, as it may be what broke the
// last one, and a copy made on a read alone would be blank where the raw
// output shows something. Caller holds screenMu.
func (a *Agent) rebuildScreenLocked() {
	l := &a.screenLost
	if a.screen != nil || l.retryAt.IsZero() {
		return
	}
	now := screenNow()
	if now.Before(l.retryAt) {
		return
	}
	cols, rows := a.screenGeometry()
	scr, err := newSessionScreen(int(cols), int(rows), a.scrollbackLines)
	if err != nil {
		l.retryAt = now.Add(max(l.wait, screenRebuildFirst))
		a.screenLogs = append(a.screenLogs, fmt.Sprintf("copy of the screen not made again: %v", err))
		return
	}
	a.screen = scr
	a.sbLen = 0 // fresh emulator: the shrink watch starts from empty
	l.builtAt, l.retryAt = now, time.Time{}
	a.screenLogs = append(a.screenLogs, fmt.Sprintf("copy of the screen made again at %dx%d", cols, rows))
}

// notifyLocked keeps a notice for the person at the terminal until screenMu
// is let go (unlockScreen). agentNotify writes to the terminal, and a write
// to a terminal can wait (its output stopped, a slow connection) for as long
// as it likes: given under the lock, the session's output and every join
// would wait with it. Caller holds screenMu.
func (a *Agent) notifyLocked(format string, args ...interface{}) {
	a.screenNotices = append(a.screenNotices, fmt.Sprintf(format, args...))
}

// unlockScreen lets screenMu go and gives the notices kept under it
// (notifyLocked), in order, and keeps its lines for the events log, now
// that nothing waits on the lock.
func (a *Agent) unlockScreen() {
	notices, logs := a.screenNotices, a.screenLogs
	a.screenNotices, a.screenLogs = nil, nil
	a.screenMu.Unlock()
	for _, n := range notices {
		screenNotify(n)
	}
	for _, l := range logs {
		session.LogRestore(a.sessionID, "%s", l)
	}
}

// screenNotify gives a notice kept under screenMu; agentNotify, but for a test.
var screenNotify = func(notice string) { agentNotify("%s", notice) }

// screenNow is the time a copy of the screen is dropped and made again at;
// time.Now, but for a test.
var screenNow = time.Now

// haveScreen says the session has a copy of its screen to join from.
func (a *Agent) haveScreen() bool {
	a.screenMu.Lock()
	defer a.screenMu.Unlock()
	return a.screen != nil
}

// closeScreen frees the session's copy of its screen as the agent ends: its
// terminal's memory, reserved whole (vtwasm), is given back.
func (a *Agent) closeScreen() {
	a.screenMu.Lock()
	defer a.screenMu.Unlock()
	if a.screen != nil {
		a.screen.Close()
		a.screen = nil
	}
}

// lineCount is a count of the history's lines, as of a number of its rows
// and its first line (first): when the scrollback is at its budget the
// terminal lets its oldest pages go, and the first line changing says so.
type lineCount struct {
	valid       bool
	lines, rows int
	first       string
}

// firstLineLocked is the history's first line, as far as its first rows go.
func (s *sessionScreen) firstLineLocked() string {
	out, _ := s.t.HistoryRows(0, 7)
	if rows := splitRows(out); len(rows) > 0 {
		return rows[0]
	}
	return ""
}

// TakePruned says the terminal let the history's oldest lines go since it
// was last asked: every position counted from the top moved (the resize
// segments: resizeScreen).
func (s *sessionScreen) TakePruned() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pruned
	s.pruned = false
	return p
}

// HistoryLines is len(History()) without formatting all of it: the count of
// its lines is kept from the rows that scrolled off since (only those are
// read), and across a resize from where the history's last lines went
// (Resize). A resize reads it on every step of a drag, under the lock the
// program's output waits on, and formatting a full history took 150 ms.
func (s *sessionScreen) HistoryLines() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.t.AltScreen() {
		return len(s.mainHistory)
	}
	if s.historyGen == s.gen+1 {
		return len(s.history)
	}
	return min(s.linesLocked(), s.maxLines)
}

// linesLocked is the count of the history's lines, uncapped, brought up to
// date: from the rows added since it was taken when there are more, from the
// whole history when there are fewer (a clear, the oldest pages let go) or no
// count is kept.
func (s *sessionScreen) linesLocked() int {
	r := s.t.ScrollbackRows()
	first := s.firstLineLocked()
	if s.count.valid && first != s.count.first {
		// Its oldest lines went: counted again, whole.
		s.pruned, s.count.valid = true, false
	}
	if s.count.valid && r == s.count.rows {
		return s.count.lines
	}
	if s.count.valid && r > s.count.rows {
		// From the last row counted: its line, or the end of it, comes first.
		if out, err := s.t.HistoryRows(s.count.rows-1, r-1); err == nil {
			n := len(splitRows(out))
			if s.count.rows > 0 {
				n--
			}
			s.count = lineCount{valid: true, lines: s.count.lines + n, rows: r, first: first}
			return s.count.lines
		}
	}
	out, err := s.t.History()
	n := len(splitRows(out))
	s.count = lineCount{valid: err == nil, lines: n, rows: r, first: first}
	return n
}

// shiftLocked is how many lines the history gained (or lost, negative) since
// the screen's top left was marked (Mark): a shrink moves rows off the top
// of the screen into it, a grow, or a re-wrap to a wider screen, pulls its
// last rows back down. Those are the lines that start between where the
// marked cell went and the screen's top now, so only their rows are read;
// false when the mark is gone.
func (s *sessionScreen) shiftLocked() (int, bool) {
	x, y, ok := s.t.Marked()
	if !ok {
		return 0, false
	}
	// The first row that starts at or after the marked cell: a re-wrap can
	// join the screen's first row onto the end of the history's last.
	from := y
	if x > 0 {
		from++
	}
	top := s.t.ScrollbackRows()
	var n int
	var err error
	if from <= top {
		n, err = s.lineStartsLocked(from, top-1)
	} else {
		n, err = s.lineStartsLocked(top, from-1)
		n = -n
	}
	return n, err == nil
}

// lineStartsLocked is how many of rows y0 to y1 (of scrollback and screen
// together) start a line, not go on with the one in the row before.
func (s *sessionScreen) lineStartsLocked(y0, y1 int) (int, error) {
	if y0 > y1 {
		return 0, nil
	}
	if y0 == 0 {
		out, err := s.t.Rows(0, y1)
		return len(splitRows(out)), err
	}
	// From the row before: its line, or the end of it, comes first.
	out, err := s.t.Rows(y0-1, y1)
	return len(splitRows(out)) - 1, err
}
