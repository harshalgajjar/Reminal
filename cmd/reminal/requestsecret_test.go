// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"reminal/internal/client"
)

// Exit codes: 0 done, 3 still waiting, 4 declined/expired/cancelled/ended,
// 1 anything else (a command that failed included).
func TestRequestSecretExitCodes(t *testing.T) {
	zero, one := 0, 1
	for _, c := range []struct {
		r    client.SecretResult
		want int
	}{
		{client.SecretResult{Status: "stored"}, 0},
		{client.SecretResult{Status: "ran", Exit: &zero}, 0},
		{client.SecretResult{Status: "ran", Exit: &one}, 1},
		{client.SecretResult{Status: "failed"}, 1},
		{client.SecretResult{Status: "waiting"}, 3},
		{client.SecretResult{Status: "declined"}, 4},
		{client.SecretResult{Status: "expired"}, 4},
		{client.SecretResult{Status: "cancelled"}, 4},
		{client.SecretResult{Status: "ended"}, 4},
		{client.SecretResult{Status: "something new"}, 1},
	} {
		if got := requestSecretExit(c.r); got != c.want {
			t.Errorf("%+v: exit %d, want %d", c.r, got, c.want)
		}
	}
}

// Outside a session: exit 1, one JSON line on stdout, the reason on stderr.
func TestRequestSecretOutsideASessionSaysSo(t *testing.T) {
	t.Setenv("REMINAL_SESSION", "")
	var out, errb bytes.Buffer
	code := runRequestSecret([]string{"--name", "K", "--why", "w", "--to-file", "k"}, &out, &errb)
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	var m map[string]string
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &m); err != nil || m["status"] != "error" {
		t.Fatalf("stdout %q", out.String())
	}
	if !strings.Contains(errb.String(), "inside a reminal session") {
		t.Fatalf("stderr %q", errb.String())
	}
}

// --to-cmd needs -- and then the command, taken exactly.
func TestRequestSecretToCmdNeedsTheSeparator(t *testing.T) {
	t.Setenv("REMINAL_SESSION", "ABCD2345")
	if _, err := requestSecretCall([]string{"--name", "K", "--why", "w", "--to-cmd", "gh", "secret"}); err == nil || !strings.Contains(err.Error(), "--to-cmd takes --") {
		t.Fatalf("no -- after --to-cmd: %v", err)
	}
}

// request_secret is listed, and is not one the harness may run unasked.
func TestRequestSecretToolIsListed(t *testing.T) {
	for _, tl := range mcpToolList() {
		if tl["name"] == "request_secret" {
			d, _ := tl["description"].(string)
			if !strings.Contains(d, "never the value") {
				t.Errorf("description: %s", d)
			}
			return
		}
	}
	t.Fatal("request_secret is not listed")
}
