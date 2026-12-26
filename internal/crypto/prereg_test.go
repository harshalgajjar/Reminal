// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package crypto

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// preregVector pins HelperPreregChallenge for the page's own test: device
// key 32 bytes of 0x01, nonce 16 bytes of 0x02, unix 1767225600.
const preregVector = "620c9b9a520d6a31b746cf289293e7f4651bea1072da1124d7710c0aa47334ee"

func TestHelperPreregChallengeVector(t *testing.T) {
	got := hex.EncodeToString(HelperPreregChallenge(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 16), 1767225600))
	if got != preregVector {
		t.Fatalf("HelperPreregChallenge vector %s, pinned %s", got, preregVector)
	}
}
