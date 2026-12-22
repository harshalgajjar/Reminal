// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package relay

import (
	"testing"

	"reminal/internal/protocol"
)

// A viewer's resume reaches the agent with the size it says (cols, rows) and
// the rest of it as sent: the relay passes it on, never strips a field.
func TestAResumeReachesTheAgentWithItsSize(t *testing.T) {
	g := newParkRig(t)
	a := g.agent()
	v := g.viewer()
	g.want(a, protocol.TypeConnected)
	_ = v.WriteJSON(protocol.Message{Type: protocol.TypeResume, FromSeq: 7, Viewer: "v1", Snap: "gz+parts", SnapAck: true, Cols: 132, Rows: 41})
	m := g.want(a, protocol.TypeResume)
	if m.Cols != 132 || m.Rows != 41 || m.FromSeq != 7 || m.Viewer != "v1" || m.Snap != "gz+parts" || !m.SnapAck {
		t.Fatalf("the agent got %+v", m)
	}
}
