// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

// Why a terminal stopped is named by its kind, for a log to say: a call
// that ran past its time, memory refused, the module trapping.
func TestCauseNamesWhyATerminalStopped(t *testing.T) {
	v, err := New(80, 24, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	// A write far longer than its limit, in a process spending CPU time as
	// fast as the clock runs (cpulimit.go): it is stopped past its limit.
	busy(t)
	v.limit = time.Millisecond
	_, _ = v.Write(long)
	if got := Cause(v.Err()); got != "timeout" {
		t.Errorf("a call past its limit: %q (%v), want timeout", got, v.Err())
	}
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{errAlloc, "out of memory"},
		{fmt.Errorf("vtwasm: ghostty_terminal_vt_write: wasm error: unreachable\nwasm stack trace:\n\tf"), "trap"},
		{errClosed, "closed"},
		{errRange, "out of range"},
		{errors.New("something else"), "error"},
	} {
		if got := Cause(c.err); got != c.want {
			t.Errorf("Cause(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}
