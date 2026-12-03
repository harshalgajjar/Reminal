// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"reminal/internal/protocol"
)

// A write to the relay that times out (a slow uplink, a relay that stopped
// reading) closes the connection, so the read loop ends and the tunnel
// connects again. Left open, every later answer failed at once while
// requests kept coming in: the forward up, answering nothing.
func TestATunnelWriteThatTimesOutClosesItsConnection(t *testing.T) {
	was := tunnelWriteWait
	tunnelWriteWait = 300 * time.Millisecond
	t.Cleanup(func() { tunnelWriteWait = was })

	hold := make(chan struct{})
	up := websocket.Upgrader{}
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		<-hold // never reads: the agent's writes back up until one times out
	}))
	defer relay.Close()
	defer close(hold)

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(relay.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	tun := &Tunnel{}
	big := protocol.Message{Type: protocol.TypeTunnelResp, Data: strings.Repeat("x", 1<<20)}
	var werr error
	for i := 0; i < 500 && werr == nil; i++ {
		werr = tun.writeMsg(conn, big)
	}
	var ne net.Error
	if !errors.As(werr, &ne) || !ne.Timeout() {
		t.Fatalf("writes to a relay that stopped reading: %v, want a timeout", werr)
	}

	// The read loop sees the connection gone at once, not at its deadline.
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	_, _, rerr := conn.ReadMessage()
	if rerr == nil {
		t.Fatal("read after a failed write: no error, want the connection closed")
	}
	if errors.As(rerr, &ne) && ne.Timeout() {
		t.Fatalf("read after a failed write waited for its deadline (%v): the connection was left open", rerr)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("read after a failed write took %v, want at once", d)
	}
}
