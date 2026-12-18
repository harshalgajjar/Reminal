// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import (
	"errors"
)

// The formatter's extras that carry a terminal's state, not its text
// (GHOSTTY_FORMATTER_EXTRA_*): with styles and links, all of them.
const (
	extraPalette         = 1 << 0
	extraModes           = 1 << 1
	extraScrollingRegion = 1 << 2
	extraTabstops        = 1 << 3
	extraPwd             = 1 << 4
	extraKeyboard        = 1 << 5
	extraCursor          = 1 << 6
	extraProtection      = 1 << 9
	extraKittyKeyboard   = 1 << 10
	extraCharsets        = 1 << 11

	extraState = extraPalette | extraModes | extraScrollingRegion | extraTabstops | extraPwd | extraKeyboard |
		extraCursor | extraStyle | extraHyperlink | extraProtection | extraKittyKeyboard | extraCharsets
)

// ErrNotRenewed is Renew leaving the instance as it was: the terminal is in
// a state it cannot be sure to make again the same (renewable), or the one
// made did not come out the same.
var ErrNotRenewed = errors.New("vtwasm: not made again")

// The terminal's data Renew reads (GHOSTTY_TERMINAL_DATA_*), past those
// kept (data), and the modes it asks of (a GhosttyMode: an ANSI mode has
// its top bit set).
const (
	dataCursorPendingWrap = 5  // bool
	dataMode              = 37 // GhosttyTerminalModeConfig {uint16 mode; bool value}
	dataVTGround          = 38 // bool

	modeAutowrap = 7         // DECAWM
	modeInsert   = 4 | 1<<15 // IRM
)

// renewable says the terminal is in a state the formatter writes whole, so
// one made of it is the same: not on the alternate screen (only the screen in
// use is formatted); its parser between sequences (one cut off mid-way by
// the output's end would be lost); the cursor not waiting to wrap (no
// sequence sets that); and wrapping, not inserting (the formatter sets the
// modes before it writes the text, which would then land elsewhere). Caller
// holds mu.
func (v *Terminal) renewable() bool {
	if v.get32(dataActiveScreen) != 0 {
		return false
	}
	ground, ok1 := v.getBool(dataVTGround)
	wrap, ok2 := v.getBool(dataCursorPendingWrap)
	autowrap, ok3 := v.mode(modeAutowrap)
	insert, ok4 := v.mode(modeInsert)
	return ok1 && ok2 && ok3 && ok4 && ground && !wrap && autowrap && !insert
}

// getBool reads a bool of the terminal's data, from the instance every time.
func (v *Terminal) getBool(data int) (bool, bool) {
	p := v.scratch + scratchVal
	if !v.mod.Memory().WriteUint64Le(p, 0) {
		return false, false
	}
	if rc := v.call("ghostty_terminal_get", v.t, uint64(data), uint64(p)); rc != 0 || v.err != nil {
		return false, false
	}
	b, ok := v.mod.Memory().ReadByte(p)
	return b != 0, ok
}

// mode says whether a mode is set.
func (v *Terminal) mode(m uint16) (bool, bool) {
	p := v.scratch + scratchVal
	mem := v.mod.Memory()
	if !mem.WriteUint64Le(p, 0) || !mem.WriteUint16Le(p, m) {
		return false, false
	}
	if rc := v.call("ghostty_terminal_get", v.t, dataMode, uint64(p)); rc != 0 || v.err != nil {
		return false, false
	}
	b, ok := mem.ReadByte(p + 2)
	return b != 0, ok
}

// MemorySize is how much memory its instance holds, in bytes.
func (v *Terminal) MemorySize() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.err != nil {
		return 0
	}
	return uint64(v.mod.Memory().Size())
}

// Renew makes its instance again, holding the same: a wasm instance never
// gives memory back, so what its output and the reads of it grew is the
// session's for good until it is. Everything it holds is formatted with its
// state (modes, scrolling region, tab stops, cursor, pen, palette,
// charsets; not a cursor saved with DECSC, which nothing reads back: its
// caller does not renew one that has saved one), written into a new
// instance of the same size and bounds, and the new one is taken only if its
// scrollback and screen read the same as this one's, row for row, its
// cursor where this one's is. Else, or in a
// state that could not be made again the same, ErrNotRenewed and this one
// is kept.
func (v *Terminal) Renew() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.err != nil {
		return v.err
	}
	cols, rows := v.size()
	if !v.renewable() {
		return ErrNotRenewed
	}
	state, err := v.formatRaw(emitVT, true, nil, extraState)
	if err != nil {
		return err
	}
	nv, err := newTerminal(cols, rows, v.maxLines, v.maxBytes)
	if err != nil {
		return err
	}
	for len(state) > 0 {
		n := min(len(state), inKeep)
		if _, err := nv.Write([]byte(state[:n])); err != nil {
			nv.Close()
			return err
		}
		state = state[n:]
	}
	nv.mu.Lock()
	same, err := v.sameAs(nv)
	nv.mu.Unlock()
	if err != nil || !same {
		nv.Close()
		if err != nil {
			return err
		}
		return ErrNotRenewed
	}
	// The old instance is freed whole, and the new one becomes this one.
	for _, f := range v.fmts {
		v.call("ghostty_formatter_free", f)
	}
	if v.mark != 0 {
		v.call("ghostty_tracked_grid_ref_free", uint64(v.mark))
	}
	v.call("ghostty_terminal_free", v.t)
	v.mod.Close(v.ctx)
	v.err = nil // a trap freeing the old one is no matter now
	v.ctx, v.mod, v.fns, v.t = nv.ctx, nv.mod, nv.fns, nv.t
	v.scratch, v.in, v.inCap = nv.scratch, nv.in, nv.inCap
	v.data, v.have, v.mark, v.fmts = nv.data, nv.have, 0, nv.fmts
	return nil
}

// sameAs says o holds what v holds: as many rows of scrollback and screen,
// the same text and styles in each (read in parts, so neither instance grows
// for it), its cursor and screen alike. Caller holds both locks.
func (v *Terminal) sameAs(o *Terminal) (bool, error) {
	vc, vr := v.size()
	oc, or := o.size()
	if vc != oc || vr != or ||
		v.get32(dataScrollbackRows) != o.get32(dataScrollbackRows) || v.get32(dataTotalRows) != o.get32(dataTotalRows) ||
		v.get16(dataCursorX) != o.get16(dataCursorX) || v.get16(dataCursorY) != o.get16(dataCursorY) ||
		v.get32(dataActiveScreen) != o.get32(dataActiveScreen) {
		return false, nil
	}
	total := int(v.get32(dataTotalRows))
	for y0, y1 := 0, 0; y0 < total; y0 = y1 + 1 {
		y1 = y0 + min(rowsAtOnce, total-y0) - 1
		a, err := v.formatRaw(emitVT, false, &area{tagScreen, 0, y0, vc - 1, y1}, 0)
		if err != nil {
			return false, err
		}
		b, err := o.formatRaw(emitVT, false, &area{tagScreen, 0, y0, vc - 1, y1}, 0)
		if err != nil {
			return false, err
		}
		if a != b {
			return false, nil
		}
	}
	// And a long line wraps where it did: the same lines, unwrapped.
	a, err := v.formatRows(tagScreen, vc, 0, total-1)
	if err != nil {
		return false, err
	}
	b, err := o.formatRows(tagScreen, vc, 0, total-1)
	return err == nil && a == b, err
}
