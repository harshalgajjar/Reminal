// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"sort"
	"testing"
)

// Every agent restore can resume says which conversation each of its
// running processes is in: its own files (liveConvs) or its hook at every
// start and switch (convByHook), and it resumes one by its id (byID), so
// several sessions of it in one folder each come back to their own, none to
// "the latest" there; or it is in agentsNotExact, saying why not. Never two
// of these for one agent.
func TestEveryResumableAgentKnowsItsOwnConversation(t *testing.T) {
	var progs []string
	for p := range resumers {
		progs = append(progs, p)
	}
	sort.Strings(progs)
	for _, p := range progs {
		_, live := liveConvs[p]
		hook, no := convByHook[p], agentsNotExact[p]
		n := 0
		for _, b := range []bool{live, hook != "", no != ""} {
			if b {
				n++
			}
		}
		switch {
		case n == 0:
			t.Errorf("%s: nothing says which conversation its process is in, nor why not", p)
		case n > 1:
			t.Errorf("%s: known more than one way (reader %v, hook %q, not exact %q)", p, live, hook, no)
		case no == "" && resumers[p].byID == nil:
			t.Errorf("%s: no resume by id", p)
		}
	}
}
