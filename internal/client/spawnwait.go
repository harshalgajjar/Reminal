// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"os"
	"strings"
	"time"

	"reminal/internal/session"
)

// A detached session reports ready (its one JSON line on the handshake
// channel) once the relay has it, or once the relay is found unreachable.
// That is the process starting plus about two round trips to the relay:
// under a second on broadband, about 7 s at 1.5 s each way (measured,
// hunt-1216), more on a link that freezes for seconds at a time, or a
// machine under load. spawnHandshakeTimeout alone failed a start that was
// alive and still connecting, and a move with it ("detached reminal didn't
// report ready within 15s", 412 on staging).
//
// So the child says, before its final line, that it is alive and still
// connecting (hsProgress lines, every spawnProgressEvery), and the parent
// keeps waiting past spawnHandshakeTimeout while those come, saying so once
// (withSlowNote), up to spawnHandshakeBound. A child that ends first is
// said as ended, in its own words (spawnDeathReason), never a bare EOF. A
// child from before says nothing until its final line: for it the wait is
// spawnHandshakeTimeout, as before.
//
// spawnHandshakeBound: two minutes. A start that has not got the relay to
// take it in that long is not on a slow link but a dead one (at 1.5 s each
// way with 7 s freezes it took under 10 s); past it the person is told it
// may still come up (`reminal list`) rather than kept waiting with no end.
var spawnHandshakeBound = 2 * time.Minute

// envHandshakeProgress, set by a parent that reads progress lines, is what
// lets a child say them (handshakeProgressAsked); unset in the child at once,
// so nothing it starts inherits it.
const envHandshakeProgress = "REMINAL_HS_PROGRESS"

// handshakeProgressAsked says whether this process's parent reads progress
// lines, once, and forgets the ask.
func handshakeProgressAsked() bool {
	asked := os.Getenv(envHandshakeProgress) == "1"
	_ = os.Unsetenv(envHandshakeProgress)
	return asked
}

// hsProgressOn: this process was asked (read as the package starts, before
// any shell is started, so none inherits the ask).
var hsProgressOn = handshakeProgressAsked()

// spawnProgressEvery is how often a connecting child says it still is.
var spawnProgressEvery = 5 * time.Second

// hsProgress is a line a child writes before its final one: alive, and where
// its start is ("connecting": to the relay). ID is its session's, for its
// own words should it end.
type hsProgress struct {
	Progress string `json:"progress"`
	ID       string `json:"id,omitempty"`
}

// parseProgress is line as a progress line, if it is one.
func parseProgress(line string) (hsProgress, bool) {
	var p hsProgress
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &p); err != nil || p.Progress == "" {
		return hsProgress{}, false
	}
	return p, true
}

// recvOpts are a recv's options: slow, called once when the wait goes past
// spawnHandshakeTimeout because the child says it is still connecting.
type recvOpts struct {
	slow func(id string)
}

type recvOpt func(*recvOpts)

// withSlowNote has recv say, once, that the start is taking longer: the
// caller's own place to say it (a CLI line, a step's line).
func withSlowNote(f func(id string)) recvOpt { return func(o *recvOpts) { o.slow = f } }

// The words: SpawnSlowWords while a new
// session is still connecting past spawnHandshakeTimeout; spawnDiedWords
// (then its reason) when it ended before it was ready; spawnGaveUpWords at
// spawnHandshakeBound.
const (
	SpawnSlowWords   = "Still connecting. The new session is running and waiting for the relay."
	spawnDiedWords   = "The new session ended before it was ready: "
	spawnGaveUpWords = "Still connecting after 2 minutes. It may still come up; check with: reminal list"
)

// spawnDeathReason is why session id's process ended before it was ready, in
// its own words: what it printed as it died (its crash file), else its last
// "ended" line; "" when it left none.
func spawnDeathReason(id string) string {
	if id == "" {
		return ""
	}
	if session.CrashLogSaysSomething(id) {
		if p, err := session.CrashLogPath(id); err == nil {
			if b, err := os.ReadFile(p); err == nil {
				var said []string
				for _, l := range strings.Split(string(b), "\n") {
					if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "# ") {
						said = append(said, l)
					}
				}
				if len(said) > 3 {
					said = said[:3]
				}
				return strings.Join(said, " | ")
			}
		}
	}
	return session.LastEndedLine(id)
}
