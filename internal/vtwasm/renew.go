// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/tetratelabs/wazero/api"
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

// ErrChanged is Renew giving up on the one it made because the terminal
// changed while it was made (a write, a resize): nothing is lost, the
// terminal is as it was, and a renew later, once it is quiet, may be taken.
var ErrChanged = fmt.Errorf("%w: it changed meanwhile", ErrNotRenewed)

// renewMeanwhile is called while Renew works on its copy, the terminal let
// go. A variable for the tests.
var renewMeanwhile = func() {}

// Renew makes its instance again, holding the same: a wasm instance never
// gives memory back, so what its output and the reads of it grew is the
// session's for good until it is. Everything it holds is formatted with its
// state (modes, scrolling region, tab stops, cursor, pen, palette,
// charsets; not a cursor saved with DECSC, which nothing reads back: its
// caller does not renew one that has saved one), written into a new
// instance of the same size and bounds, and the new one is taken only if its
// scrollback and screen read the same as this one's, row for row, its
// cursor where this one's is. Else, or in a state that could not be made
// again the same, ErrNotRenewed and this one is kept.
//
// That work, seconds of it for a full scrollback, is done on a copy of the
// instance (snapshot), the terminal let go meanwhile: it is held only to copy
// its memory and to take the new one, which it does only if nothing changed
// it since the copy (ErrChanged).
func (v *Terminal) Renew() error {
	ctx, mod, err := instantiate()
	if err != nil {
		return err
	}
	ready(mod.Memory(), uint32(v.MemorySize()))
	v.mu.Lock()
	if v.err != nil || !v.renewable() {
		err := v.err
		v.mu.Unlock()
		mod.Close(ctx)
		if err != nil {
			return err
		}
		return ErrNotRenewed
	}
	snap, err := v.snapshot(ctx, mod)
	changes := v.changes
	v.mu.Unlock()
	if err != nil {
		mod.Close(ctx)
		return err
	}
	defer snap.Close()
	snap.mu.Lock()
	nv, err := snap.remade()
	snap.mu.Unlock()
	if err != nil {
		return err
	}
	renewMeanwhile()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.err != nil || v.changes != changes {
		nv.Close()
		if v.err != nil {
			return v.err
		}
		return ErrChanged
	}
	// The old instance is freed whole, and the new one becomes this one.
	for _, f := range v.fmts {
		v.call("ghostty_formatter_free", f)
	}
	for _, ref := range []uint32{v.mark, v.pin} {
		if ref == 0 {
			continue
		}
		v.call("ghostty_tracked_grid_ref_free", uint64(ref))
	}
	v.call("ghostty_terminal_free", v.t)
	v.mod.Close(v.ctx)
	v.err = nil // a trap freeing the old one is no matter now
	v.ctx, v.mod, v.fns, v.t = nv.ctx, nv.mod, nv.fns, nv.t
	v.scratch, v.in, v.inCap = nv.scratch, nv.in, nv.inCap
	v.data, v.have, v.mark, v.pin, v.fmts = nv.data, nv.have, 0, 0, nv.fmts
	return nil
}

// stackPointer is the module's one global (its shadow stack's top), which
// the instance's memory alone does not carry.
const stackPointer = "__stack_pointer"

// snapshot is a copy of the terminal in mod, a new instance of the module
// (ctx its context): its memory, byte for byte, and its stack pointer, the
// module's only global, so the copy is the terminal as it is, read and
// formatted the same, while this one goes on. Copying is a few milliseconds
// where formatting it all, and making it again of that, was seconds. Caller
// holds mu.
func (v *Terminal) snapshot(ctx context.Context, mod api.Module) (*Terminal, error) {
	from, to := v.mod.Memory(), mod.Memory()
	if to.Size() > from.Size() {
		return nil, ErrNotRenewed
	}
	if _, ok := to.Grow((from.Size() - to.Size()) / wasmPage); !ok || to.Size() != from.Size() {
		return nil, errAlloc
	}
	b, ok := from.Read(0, from.Size())
	if !ok || !to.Write(0, b) {
		return nil, errRange
	}
	sp, ok := mod.ExportedGlobal(stackPointer).(api.MutableGlobal)
	spFrom := v.mod.ExportedGlobal(stackPointer)
	if !ok || spFrom == nil {
		return nil, errors.New("vtwasm: no " + stackPointer)
	}
	sp.Set(spFrom.Get())
	return &Terminal{ctx: ctx, mod: mod, fns: map[string]api.Function{}, t: v.t,
		scratch: v.scratch, in: v.in, inCap: v.inCap, mark: v.mark, pin: v.pin, fmts: maps.Clone(v.fmts),
		maxLines: v.maxLines, maxBytes: v.maxBytes, formatted: v.formatted}, nil
}

// ready grows mem to size, and writes its new pages (zeros, as they are), so
// the copy into them (snapshot) does not wait on the OS for each one: a
// fresh instance's memory is committed, not yet in use, and making it so
// was most of the copy's time, the terminal held.
func ready(mem api.Memory, size uint32) {
	n := mem.Size()
	if size <= n {
		return
	}
	if _, ok := mem.Grow((size - n) / wasmPage); !ok {
		return
	}
	if b, ok := mem.Read(n, mem.Size()-n); ok {
		clear(b)
	}
}

// wasmPage is the size of a page of wasm memory, what it grows by.
const wasmPage = 64 << 10

// remade is a new terminal holding what v holds (Renew), or ErrNotRenewed
// when it does not come out the same. Caller holds mu.
func (v *Terminal) remade() (*Terminal, error) {
	cols, rows := v.size()
	state, err := v.formatRaw(emitVT, true, nil, extraState)
	if err != nil {
		return nil, err
	}
	nv, err := newTerminal(cols, rows, v.maxLines, v.maxBytes)
	if err != nil {
		return nil, err
	}
	for len(state) > 0 {
		n := min(len(state), inKeep)
		if _, err := nv.Write([]byte(state[:n])); err != nil {
			nv.Close()
			return nil, err
		}
		state = state[n:]
	}
	nv.mu.Lock()
	same, err := v.sameAs(nv)
	nv.mu.Unlock()
	if err != nil || !same {
		nv.Close()
		if err != nil {
			return nil, err
		}
		return nil, ErrNotRenewed
	}
	return nv, nil
}

// sameAs says o holds what v holds: as many rows of scrollback and screen,
// the same text and styles in each, and the same lines (where a long line
// wraps), its cursor and screen alike. Read some rowsAtOnce rows at a time,
// so neither instance grows for it: each part as rows, and as lines from
// the row before it to the row after, so every row's wrap, and its leading
// empty cells (which a part leaves off its first row), is read in one of
// them; any rows will do, read the same in both. Caller holds both locks.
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
	for y0 := 0; y0 < total; y0 += rowsAtOnce {
		y1 := min(y0+rowsAtOnce, total) - 1
		for _, p := range []struct {
			unwrap bool
			a      area
		}{
			{false, area{tagScreen, 0, y0, vc - 1, y1}},
			{true, area{tagScreen, 0, max(y0-1, 0), vc - 1, min(y1+1, total-1)}},
		} {
			a, err := v.formatRaw(emitVT, p.unwrap, &p.a, 0)
			if err != nil {
				return false, err
			}
			b, err := o.formatRaw(emitVT, p.unwrap, &p.a, 0)
			if err != nil {
				return false, err
			}
			if a != b {
				return false, nil
			}
		}
	}
	return true, nil
}
