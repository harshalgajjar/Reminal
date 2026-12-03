// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"reminal/internal/protocol"
)

// A window waits for room, and ends on stop or when nothing is acknowledged.
func TestRespWindowWaitsForRoom(t *testing.T) {
	w := newRespWindow()
	if err := w.wait(100, 100, time.Second); err != nil {
		t.Fatalf("within the window: %v", err)
	}
	got := make(chan error, 1)
	go func() { got <- w.wait(250, 100, 5*time.Second) }()
	select {
	case err := <-got:
		t.Fatalf("returned with 250 sent and nothing acknowledged: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	w.ack(100, false)
	select {
	case err := <-got:
		t.Fatalf("returned with 150 unacknowledged: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	w.ack(150, false)
	if err := <-got; err != nil {
		t.Fatalf("with room again: %v", err)
	}
	w.ack(10, false) // an older acknowledgement takes nothing back
	if err := w.wait(250, 100, time.Second); err != nil {
		t.Fatalf("after an older acknowledgement: %v", err)
	}

	go func() { got <- w.wait(1000, 100, 5*time.Second) }()
	w.ack(0, true)
	if err := <-got; !errors.Is(err, errVisitorGone) {
		t.Fatalf("after stop: %v, want errVisitorGone", err)
	}

	idle := newRespWindow()
	if err := idle.wait(1000, 100, 30*time.Millisecond); !errors.Is(err, errAckIdle) {
		t.Fatalf("nothing acknowledged: %v, want errAckIdle", err)
	}
}

// ackingRelay is a stand-in relay for handleTunnelReq: it reads every
// tunnel_resp the agent writes and answers with tunnel_resp_ack through
// onBody, which sees each message's body and returns what to send back.
type ackingRelay struct {
	mu      sync.Mutex
	body    []byte
	length  int64
	errored string
	msgs    int
}

func runAckingTunnelReq(t *testing.T, backendPort int, onMsg func(r *ackingRelay, tun *Tunnel)) *ackingRelay {
	return runTunnelReqAt(t, backendPort, true, onMsg)
}

// runTunnelReqAt is runAckingTunnelReq to a relay that marks the request
// resp_acks (acks) or, like one from before, does not.
func runTunnelReqAt(t *testing.T, backendPort int, acks bool, onMsg func(r *ackingRelay, tun *Tunnel)) *ackingRelay {
	t.Helper()
	r := &ackingRelay{length: -1}
	tun := &Tunnel{port: backendPort, httpClient: &http.Client{}}
	done := make(chan struct{})
	up := websocket.Upgrader{}
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		c, err := up.Upgrade(w, req, nil)
		if err != nil {
			return
		}
		defer c.Close()
		defer close(done)
		for {
			_, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			var outer protocol.Message
			var inner struct {
				Body   string `json:"body"`
				Length *int64 `json:"length"`
				Error  string `json:"error"`
			}
			if json.Unmarshal(data, &outer) != nil || json.Unmarshal([]byte(outer.Data), &inner) != nil {
				t.Errorf("unreadable message")
				return
			}
			b, _ := base64.StdEncoding.DecodeString(inner.Body)
			r.mu.Lock()
			r.msgs++
			r.body = append(r.body, b...)
			if inner.Length != nil {
				r.length = *inner.Length
			}
			if inner.Error != "" {
				r.errored = inner.Error
			}
			r.mu.Unlock()
			onMsg(r, tun)
		}
	}))
	defer relay.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(relay.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	payload, _ := json.Marshal(map[string]any{"req_id": "R1", "method": "GET", "url": "/", "headers": map[string]string{}, "resp_acks": acks})
	finished := make(chan struct{})
	go func() {
		tun.handleTunnelReq(conn, string(payload), "", nil)
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(60 * time.Second):
		t.Fatal("handleTunnelReq did not finish")
	}
	_ = conn.Close()
	<-done
	return r
}

func ack(tun *Tunnel, acked int64, stop bool) {
	b, _ := json.Marshal(map[string]any{"req_id": "R1", "acked": acked, "stop": stop})
	tun.handleTunnelRespAck(string(b))
}

func bodyOf(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i * 7)
	}
	return b
}

// To a relay that acknowledges, a long body goes through the window whole,
// with its length on the head, and never more than the window ahead of what
// the visitor has taken.
func TestTunnelRespAcksKeepABoundedWindow(t *testing.T) {
	body := bodyOf(3*respWindowBytes + 12345)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
	}))
	defer backend.Close()

	var taken int64
	worst := int64(0)
	r := runAckingTunnelReq(t, mustPort(t, backend.URL), func(r *ackingRelay, tun *Tunnel) {
		r.mu.Lock()
		got := int64(len(r.body))
		r.mu.Unlock()
		if ahead := got - taken; ahead > worst {
			worst = ahead
		}
		// A visitor that takes it all only once half a window is waiting: the
		// agent must stop short of the window in between.
		if got-taken >= respWindowBytes/2 {
			taken = got
			ack(tun, taken, false)
		}
	})
	if string(r.body) != string(body) {
		t.Fatalf("got %d bytes, want the %d sent", len(r.body), len(body))
	}
	if r.errored != "" {
		t.Fatalf("ended with an error: %s", r.errored)
	}
	if r.length != int64(len(body)) {
		t.Fatalf("head length %d, want %d", r.length, len(body))
	}
	if worst > respWindowBytes {
		t.Fatalf("%d bytes ahead of the visitor, over the %d window", worst, respWindowBytes)
	}
}

// A visitor that has gone ends the response: nothing more is sent.
func TestTunnelRespAcksStopEndsIt(t *testing.T) {
	body := bodyOf(4 * respWindowBytes)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	defer backend.Close()

	r := runAckingTunnelReq(t, mustPort(t, backend.URL), func(r *ackingRelay, tun *Tunnel) {
		ack(tun, 0, true)
	})
	if n := len(r.body); n > respWindowBytes+tunnelChunkBytes {
		t.Fatalf("sent %d bytes after the visitor had gone", n)
	}
}

// To a relay from before acknowledgements (no resp_acks on the request), the
// agent keeps no window: it never waits, and a body past the window still
// arrives whole though nothing is ever acknowledged.
func TestTunnelRespWithoutAcksKeepsNoWindow(t *testing.T) {
	body := bodyOf(2*respWindowBytes + 999)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	defer backend.Close()

	var tunSeen *Tunnel
	r := runTunnelReqAt(t, mustPort(t, backend.URL), false, func(_ *ackingRelay, tun *Tunnel) { tunSeen = tun })
	if string(r.body) != string(body) {
		t.Fatalf("got %d bytes, want the %d sent", len(r.body), len(body))
	}
	if r.errored != "" {
		t.Fatalf("ended with an error: %s", r.errored)
	}
	tunSeen.respWindowsMu.Lock()
	n := len(tunSeen.respWindows)
	tunSeen.respWindowsMu.Unlock()
	if n != 0 {
		t.Fatalf("%d windows left open", n)
	}
}
