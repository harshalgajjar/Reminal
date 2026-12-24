// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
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

// macOS answers a connect its firewall dropped as connected, and the first
// write (the TLS hello) finds the socket not connected: nothing reached the
// relay, so it is tried again within relayProbeEvery.
func TestAFirstWriteFindingTheSocketNotConnectedIsTriedAgainSoon(t *testing.T) {
	t.Setenv("REMINAL_RELAY", "wss://127.0.0.1:1/ws")
	a := &Agent{sessionID: "NOTCONNECTED"}
	a.relayNetDial = func(context.Context, string, string) (net.Conn, error) {
		c, other := net.Pipe() // only for its deadlines and Close
		t.Cleanup(func() { _ = c.Close(); _ = other.Close() })
		return notConnectedConn{c}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := a.dialRelay(ctx)
	if err == nil {
		t.Fatal("a socket that is not connected was taken for a relay")
	}
	if !errors.Is(err, syscall.ENOTCONN) {
		t.Fatalf("the stand-in did not fail as macOS does: %v", err)
	}
	var down *relayUnreachedError
	if !errors.As(err, &down) {
		t.Errorf("taken for a refusal by the relay: %v", err)
	}
	var downSince time.Time
	wait, next := relayWait(err, 8*time.Second, &downSince)
	if limit := relayProbeEvery * 6 / 5; wait > limit || next != 8*time.Second {
		t.Errorf("waits %s, backoff after %s; want at most %s and the backoff left at 8s", wait, next, limit)
	}
}

// notConnectedConn fails as a socket macOS took for connected and is not.
type notConnectedConn struct{ net.Conn }

func (notConnectedConn) Write([]byte) (int, error) {
	return 0, &net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", syscall.ENOTCONN)}
}

func (notConnectedConn) Read([]byte) (int, error) {
	return 0, &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ENOTCONN)}
}

// A relay whose edge answered (its TLS handshake done, or, without TLS, some
// of an answer sent) and then dropped the upgrade is an overloaded relay, not
// a dark path: it is backed off from, so the machines that lost it do not
// all come back every second.
func TestAConnectionEndedAfterTheRelayAnsweredIsStillBackedOffFrom(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.StartTLS()
	serverTLS := srv.TLS.Clone()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	srv.Close()
	for _, tc := range []struct {
		name  string
		tls   bool
		reset bool
	}{
		{"TLS done, then reset before the upgrade's answer", true, true},
		{"TLS done, then closed before the upgrade's answer", true, false},
		{"part of an answer, then closed", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go func() {
				for {
					raw, err := ln.Accept()
					if err != nil {
						return
					}
					go func(raw net.Conn) {
						defer raw.Close()
						var c net.Conn = raw
						if tc.tls {
							sc := tls.Server(raw, serverTLS)
							if sc.Handshake() != nil {
								return
							}
							c = sc
						}
						_, _ = c.Read(make([]byte, 1)) // the upgrade request
						switch {
						case tc.reset:
							_ = raw.(*net.TCPConn).SetLinger(0)
							return // the deferred close resets, with no close_notify first
						case !tc.tls:
							_, _ = c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\n")) // and no more
						}
						_ = c.Close()
					}(raw)
				}
			}()
			scheme := "ws"
			if tc.tls {
				scheme = "wss"
			}
			t.Setenv("REMINAL_RELAY", scheme+"://"+ln.Addr().String()+"/ws")
			a := &Agent{sessionID: "ANSWERED", relayTLS: &tls.Config{RootCAs: roots}}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err = a.dialRelay(ctx)
			if err == nil {
				t.Fatal("a dropped upgrade was taken for a relay")
			}
			var down *relayUnreachedError
			if errors.As(err, &down) {
				t.Errorf("a relay that answered was taken for unreached: %v", err)
			}
			var downSince time.Time
			if wait, next := relayWait(err, 8*time.Second, &downSince); wait != 8*time.Second || next != 16*time.Second {
				t.Errorf("waits %s, backoff after %s; want 8s then 16s", wait, next)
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
