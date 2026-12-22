// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"reminal/internal/client"
	"reminal/internal/session"
)

// slowFleet is a stand-in fleet: this machine with one session (LOCA2345,
// named "here", whose agent answers a transcript dump), and one owned remote
// machine, "slow-box", behind a relay that takes every connection and never
// says a word, so asking it costs the whole directory timeout. dials counts
// the connections made to that relay.
func slowFleet(t *testing.T) (dials *atomic.Int32) {
	t.Helper()
	home := isolateHome(t)
	t.Setenv("REMINAL_OWNERS_DIR", filepath.Join(home, "etc"))
	t.Setenv("REMINAL_SESSION", "")
	t.Setenv("REMINAL_WEB", "http://127.0.0.1:1")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dials = new(atomic.Int32)
	var mu sync.Mutex
	var held []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			dials.Add(1)
			mu.Lock()
			held = append(held, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		for _, c := range held {
			c.Close()
		}
		mu.Unlock()
	})
	t.Setenv("REMINAL_RELAY", "ws://"+ln.Addr().String()+"/ws")

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.RecordOwnedMachine(pub); err != nil {
		t.Fatal(err)
	}
	if _, err := client.RenameOwnedMachine(client.MachineID(pub), "slow-box"); err != nil {
		t.Fatal(err)
	}

	writeRec(t, session.Active{ID: "LOCA2345", Name: "here", Cwd: "/src"})
	sock, err := net.Listen("unix", filepath.Join(home, ".reminal", fmt.Sprintf("agent-%d.sock", os.Getpid())))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sock.Close() })
	go func() {
		for {
			c, err := sock.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				if line, _ := bufio.NewReader(c).ReadString('\n'); line == "transcript\n" {
					fmt.Fprintln(c, `ok {"text":"hello from here","truncated":false}`)
				}
			}(c)
		}
	}()
	return dials
}

// Reading a session on this machine by its id asks no other machine, so a
// machine that is slow to answer costs it nothing.
func TestReadTranscriptOfALocalIDDoesNotWaitOnTheFleet(t *testing.T) {
	dials := slowFleet(t)
	start := time.Now()
	out, err := mcpReadTranscript("LOCA2345", "", "", transcriptView{})
	took := time.Since(start)
	t.Logf("read_transcript of a local id, one remote machine silent: %v", took)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "hello from here") {
		t.Fatalf("read the wrong thing: %s", out)
	}
	if took > 100*time.Millisecond {
		t.Errorf("took %v, want under 100ms", took)
	}
	if n := dials.Load(); n != 0 {
		t.Errorf("asked the fleet %d time(s), want none", n)
	}
}

// listBudget is FleetWait (2s) and a margin.
const listBudget = 3 * time.Second

// list_sessions answers within its wait with this machine's sessions, and
// names the machine that did not answer rather than waiting on it. A call
// right after joins the query still out instead of asking again.
func TestListSessionsNamesTheSlowMachineInsteadOfWaiting(t *testing.T) {
	dials := slowFleet(t)
	for i := range 2 {
		start := time.Now()
		out, err := mcpListSessions()
		took := time.Since(start)
		t.Logf("list_sessions call %d, one remote machine silent: %v", i+1, took)
		if err != nil {
			t.Fatal(err)
		}
		if took > listBudget {
			t.Errorf("call %d took %v, want within %v", i+1, took, listBudget)
		}
		var got struct {
			Machines []struct {
				Name     string `json:"name"`
				Local    bool   `json:"local"`
				Online   bool   `json:"online"`
				NoAnswer bool   `json:"no_answer"`
				Sessions []struct {
					ID string `json:"id"`
				} `json:"sessions"`
			} `json:"machines"`
			NotAnswered []string `json:"machines_not_answered"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if len(got.NotAnswered) != 1 || got.NotAnswered[0] != "slow-box" {
			t.Errorf("machines_not_answered = %v, want [slow-box]", got.NotAnswered)
		}
		var local bool
		for _, m := range got.Machines {
			if m.Local && len(m.Sessions) == 1 && m.Sessions[0].ID == "LOCA2345" {
				local = true
			}
			if m.Name == "slow-box" && (m.Online || !m.NoAnswer) {
				t.Errorf("slow-box listed online=%v no_answer=%v", m.Online, m.NoAnswer)
			}
		}
		if !local {
			t.Errorf("this machine's session is not listed: %s", out)
		}
	}
	if n := dials.Load(); n != 1 {
		t.Errorf("the slow machine was asked %d times, want once (the second call joins the first)", n)
	}
}

// Only an id read here skips the fleet. A name may be another machine's too
// (the fleet says whether it is ambiguous, as before), and a machine named
// that is not this one is that machine's to answer.
func TestOnlyALocalIDSkipsTheFleet(t *testing.T) {
	slowFleet(t)
	for _, tc := range []struct {
		sel, machine string
		want         bool
	}{
		{"LOCA2345", "", true},
		{"loca2345", "", true},
		{"LOCA2345", "local", false}, // not a machine name: the fleet's to resolve, as before
		{"here", "", false},
		{"LOCA2345", "slow-box", false},
		{"NOPE2345", "", false},
	} {
		if _, ok := localSessionByID(tc.sel, tc.machine); ok != tc.want {
			t.Errorf("localSessionByID(%q, %q) = %v, want %v", tc.sel, tc.machine, ok, tc.want)
		}
	}
}
