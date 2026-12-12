// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"reminal/internal/session"
)

// The caller's half of request_secret (the MCP tool and `reminal
// request-secret`): find this session's process, send it the ask over its
// control socket, and read back the outcome. The value never comes here.

func secretSessionPID(sessionID string) (int, error) {
	if sessionID == "" {
		return 0, errors.New("request_secret works only inside a reminal session")
	}
	rec, err := session.ReadActiveByID(sessionID)
	if err != nil || rec.PID <= 0 {
		return 0, fmt.Errorf("this reminal session (%s) is not running", sessionID)
	}
	return rec.PID, nil
}

func secretCall(sessionID, line string, wait time.Duration) (SecretResult, error) {
	pid, err := secretSessionPID(sessionID)
	if err != nil {
		return SecretResult{}, err
	}
	reply, err := sendControlToDeadline(pid, line, wait+15*time.Second)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return SecretResult{Status: "ended", Message: "The session ended while waiting."}, nil
		}
		return SecretResult{}, errors.New(strings.TrimPrefix(err.Error(), "agent: "))
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(reply))
	if err != nil {
		return SecretResult{}, errors.New("this session's reminal cannot ask for keys (it was started before an update)")
	}
	var r SecretResult
	if err := json.Unmarshal(raw, &r); err != nil {
		return SecretResult{}, errors.New("bad answer from the session")
	}
	return r, nil
}

// RequestSecret asks, in session sessionID, and waits up to req.Wait
// seconds (default 100, at most 110) for the outcome.
func RequestSecret(sessionID string, req SecretReq) (SecretResult, error) {
	if req.Cwd == "" {
		req.Cwd, _ = os.Getwd()
	}
	b, err := json.Marshal(req)
	if err != nil {
		return SecretResult{}, err
	}
	return secretCall(sessionID, "secret "+base64.StdEncoding.EncodeToString(b), secretWaitFor(req.Wait))
}

// WaitSecret waits up to secs (0: the default) more for an ask.
func WaitSecret(sessionID, id string, secs int) (SecretResult, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, " \t\r\n") {
		return SecretResult{}, errors.New("which ask?")
	}
	return secretCall(sessionID, fmt.Sprintf("secret-wait %s %d", id, secs), secretWaitFor(secs))
}

// CancelSecret withdraws an open ask.
func CancelSecret(sessionID, id string) (SecretResult, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, " \t\r\n") {
		return SecretResult{}, errors.New("which ask?")
	}
	return secretCall(sessionID, "secret-cancel "+id, 0)
}

// SecretReport is the text the agent is given for a result (the MCP tool's
// answer): the JSON, and for some outcomes a line on what to do.
func SecretReport(r SecretResult) string {
	b, _ := json.Marshal(r)
	return string(b)
}
