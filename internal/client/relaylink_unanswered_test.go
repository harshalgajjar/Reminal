// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A connection that ends before the relay said anything (reset, closed, or a
// socket the OS took for connected that is not, as macOS reports a blocked
// IPv6 connect) reached no relay: it is tried again within relayProbeEvery,
// like a dial that got no answer. Before, it was taken for a refusal and
// the waits grew 2, 4, 8, 16 s, so a link back from an outage waited out
// the next of them.
func TestAConnectionEndedBeforeTheRelayAnsweredIsTriedAgainSoon(t *testing.T) {
	for _, tc := range []struct {
		name, scheme string
		reset        bool
	}{
		{"closed", "ws", false},
		{"reset after the upgrade was sent", "ws", true},
		{"closed in the TLS handshake", "wss", false},
		{"reset after the TLS hello", "wss", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					if tc.reset {
						// after the agent's first bytes (the upgrade, or the
						// TLS hello), so the reset meets a socket already
						// connected, never the connect
						_, _ = c.Read(make([]byte, 1))
						_ = c.(*net.TCPConn).SetLinger(0)
					}
					_ = c.Close()
				}
			}()
			t.Setenv("REMINAL_RELAY", tc.scheme+"://"+ln.Addr().String()+"/ws")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err = (&Agent{sessionID: "UNANSWERED"}).dialRelay(ctx)
			if err == nil {
				t.Fatal("a socket closed before any answer was taken for a relay")
			}
			var down *relayUnreachedError
			if !errors.As(err, &down) {
				t.Errorf("taken for a refusal by the relay: %v (%T)", err, errors.Unwrap(err))
			}
			var downSince time.Time
			wait, next := relayWait(err, 8*time.Second, &downSince)
			if limit := relayProbeEvery * 6 / 5; wait > limit || next != 8*time.Second {
				t.Errorf("waits %s, backoff after %s; want at most %s and the backoff left at 8s", wait, next, limit)
			}
		})
	}
}

// The control: a relay that answers and refuses is still backed off from.
func TestARelayThatAnswersAndRefusesIsStillBackedOffFrom(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer srv.Close()
	t.Setenv("REMINAL_RELAY", "ws://"+strings.TrimPrefix(srv.URL, "http://")+"/ws")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := (&Agent{sessionID: "REFUSED"}).dialRelay(ctx)
	if err == nil {
		t.Fatal("a refused upgrade was taken")
	}
	var down *relayUnreachedError
	if errors.As(err, &down) {
		t.Errorf("a relay that answered 403 was taken for unreached: %v", err)
	}
	var downSince time.Time
	if wait, next := relayWait(err, 8*time.Second, &downSince); wait != 8*time.Second || next != 16*time.Second {
		t.Errorf("waits %s, backoff after %s; want 8s then 16s", wait, next)
	}
}
