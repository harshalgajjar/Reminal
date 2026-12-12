// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Versions of the command tests that need no execute bits or chmod, so they
// run on Windows too.

// copySink copies this test binary (the request_secret helper) to a folder
// of its own and returns the copy's path.
func copySink(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	prog := filepath.Join(t.TempDir(), "sink"+filepath.Ext(exe))
	if err := os.WriteFile(prog, b, 0o755); err != nil {
		t.Fatal(err)
	}
	return prog
}

// The program gone by the time the answer comes: failed, "start".
func TestSecretDoneSaysTheCommandDidNotStartWhenItIsGone(t *testing.T) {
	r := newSecretRig(t)
	prog := copySink(t)
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToCommand: []string{prog, "secret-sink", "hello"}, Wait: 30})
	ask := r.v.nextAsk()
	if err := os.Remove(prog); err != nil {
		t.Fatal(err)
	}
	r.answer(r.v, ask, []byte("v"))
	res := waitResult(t, ch)
	if res.Status != "failed" || res.Failed != "start" || res.Reason == "" {
		t.Fatalf("result %+v", res)
	}
	d, ok := r.v.nextDone(5 * time.Second)
	if !ok || d.Outcome != "failed" || d.Failed != "start" || d.Exit != nil {
		t.Fatalf("secret_done %+v", d)
	}
}

// The program rewritten after the ask (its bytes and its time): not run.
func TestSecretHardenProgramRewrittenAfterTheAskIsNotRun(t *testing.T) {
	r := newSecretRig(t)
	prog := copySink(t)
	marker := filepath.Join(t.TempDir(), "ran")
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToCommand: []string{prog, "secret-sink", "marker", marker}, Wait: 30})
	ask := r.v.nextAsk()
	b, err := os.ReadFile(prog)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prog, append(b, 0), 0o755); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(prog, later, later); err != nil {
		t.Fatal(err)
	}
	r.answer(r.v, ask, []byte("v"))
	res := waitResult(t, ch)
	if res.Status != "failed" || res.Failed != "start" {
		t.Errorf("result %+v", res)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a program rewritten after the ask ran")
	}
	// control: the same program, left alone, runs.
	r.a.secrets.mu.Lock()
	r.a.secrets.made = nil
	r.a.secrets.mu.Unlock()
	ch = r.ask(SecretReq{Name: "K", Why: "To test.", ToCommand: []string{prog, "secret-sink", "marker", marker}, Wait: 30})
	r.answer(r.v, r.v.nextAsk(), []byte("v"))
	if res := waitResult(t, ch); res.Status != "ran" {
		t.Fatalf("the program left alone: %+v", res)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("the program left alone did not run: the check above proves nothing")
	}
}
