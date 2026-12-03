// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"testing"
)

// host_info says what this process does with typed input, as its WebRTC
// offer does: it links a viewer's new stream, acknowledges typed input, and
// its tag. A viewer with no direct channel learns it here, on the relay, and
// so asks for acknowledgements too.
func TestHostInfoSaysWhatItDoesWithTypedInput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a, _, _ := speechAgent(t)
	msg, ok := a.hostInfoMsg(false)
	if !ok {
		t.Fatal("no host_info")
	}
	raw, err := a.box.Decrypt(msg.Data)
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		TermLink  bool   `json:"termLink"`
		TermAck   bool   `json:"termAck"`
		TermEpoch string `json:"termEpoch"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		t.Fatal(err)
	}
	if !info.TermLink || !info.TermAck || info.TermEpoch == "" || info.TermEpoch != termEpoch {
		t.Fatalf("host_info's typed-input caps: %+v (%s)", info, raw)
	}
}
