// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"testing"
	"time"
)

// TestAMalformedChunkedReqDoesNotLeakItsBodyGoroutine covers a request that
// announces a chunked body (body_more:true) but fails the strict parse (a
// type-mismatched field), so handleTunnelReq rejects it before draining the
// body. The read loop registered the body channel off a permissive peek; the
// handler's cleanup takes it out of the map, after which handleTunnelReqBody
// can no longer reach it to close it on the final chunk. Unless the cleanup
// closes it itself, the drain blocks forever and the handler goroutine leaks.
func TestAMalformedChunkedReqDoesNotLeakItsBodyGoroutine(t *testing.T) {
	tn := &Tunnel{reqBodies: make(map[string]chan []byte)}
	const reqID = "R1"
	bodyCh := make(chan []byte, 8)
	tn.reqBodies[reqID] = bodyCh

	done := make(chan struct{})
	go func() {
		// headers is a string, not an object: the permissive peek (req_id +
		// body_more) accepts it, the strict unmarshal rejects it.
		tn.handleTunnelReq(nil, `{"req_id":"R1","body_more":true,"headers":"x"}`, reqID, bodyCh)
		close(done)
	}()

	// Wait until the handler's cleanup has removed the channel from the map, so
	// the late chunk below genuinely finds nothing (it cannot close bodyCh for
	// the handler). This is the state in which the unfixed drain blocks forever.
	gone := false
	for i := 0; i < 200; i++ {
		tn.reqBodiesMu.Lock()
		_, still := tn.reqBodies[reqID]
		tn.reqBodiesMu.Unlock()
		if !still {
			gone = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !gone {
		t.Fatal("handler never unregistered the rejected request's body channel")
	}

	// A late final chunk arrives after the channel is already out of the map;
	// it finds nothing and so cannot close bodyCh. The handler must still return
	// on its own.
	tn.handleTunnelReqBody(`{"req_id":"R1","more":false}`)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handleTunnelReq did not return: a rejected chunked request leaked its body-drain goroutine")
	}
}
