// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package vtwasm

import (
	"context"
	"errors"
	"strings"
)

// Cause names why a terminal could no longer be used (Err), in a word or
// two for a log:
//   - "timeout": a call ran past its limit (callLimit, formatLimit);
//   - "out of memory": the instance refused memory (its reservation, mem.go);
//   - "trap": the module trapped (wazero's "wasm error: ...");
//   - "closed", "out of range": used after Close, or memory outside the
//     instance's;
//   - "error": anything else.
//
// "" for nil.
func Cause(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errAlloc):
		return "out of memory"
	case errors.Is(err, errClosed):
		return "closed"
	case errors.Is(err, errRange):
		return "out of range"
	case strings.Contains(err.Error(), "wasm error:"):
		return "trap"
	}
	return "error"
}
