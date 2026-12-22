// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import "time"

// censusGate says on which of the census owner's ticks the display census
// runs (vdisplayLoop). For now: every one.
type censusGate struct{}

func newCensusGate() *censusGate { return &censusGate{} }

func (g *censusGate) due(now time.Time, watched bool, stamp string) bool { return true }

func (g *censusGate) ran(now time.Time) {}

func (g *censusGate) changed() {}

func (g *censusGate) reset() {}

// censusBackstop is the longest the owner goes without a census while a
// watcher reports changes.
const censusBackstop = 5 * time.Minute
