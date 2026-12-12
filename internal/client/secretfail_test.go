// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A failed delivery with no exit says which one it was (file, start,
// timeout) and the system's short reason, so the person is told the right
// line.

func TestSecretDoneSaysTheFileCouldNotBeWritten(t *testing.T) {
	r := newSecretRig(t)
	dir := filepath.Join(t.TempDir(), "keys")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToFile: filepath.Join(dir, "k"), Wait: 30})
	ask := r.v.nextAsk()
	// The folder is gone by the time the answer comes.
	if err := os.Rename(dir, dir+"-gone"); err != nil {
		t.Fatal(err)
	}
	r.answer(r.v, ask, []byte("v"))
	res := waitResult(t, ch)
	if res.Status != "failed" || res.Failed != "file" || res.Reason == "" || len(res.Reason) > 200 {
		t.Fatalf("result %+v", res)
	}
	d, ok := r.v.nextDone(5 * time.Second)
	if !ok || d.Outcome != "failed" || d.Failed != "file" || d.Exit != nil {
		t.Fatalf("secret_done %+v", d)
	}
	// The reason reaches the answering device only, encrypted to it.
	if d.ReasonCt == "" || d.ReasonNonce == "" {
		t.Fatalf("secret_done carries no reason for the answering device: %+v", d)
	}
}

func TestSecretDoneSaysTheCommandDidNotStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no execute bit to take away; TestSecretDoneSaysTheCommandDidNotStartWhenItIsGone covers it there")
	}
	r := newSecretRig(t)
	// A copy of the sink that will lose its execute bits after the ask (the
	// same file: its identity and mtime are unchanged).
	exe, _ := os.Executable()
	prog := filepath.Join(t.TempDir(), "sink")
	src, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := os.OpenFile(prog, os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(dst, src)
	src.Close()
	dst.Close()
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToCommand: []string{prog, "secret-sink", "hello"}, Wait: 30})
	ask := r.v.nextAsk()
	if err := os.Chmod(prog, 0o600); err != nil {
		t.Fatal(err)
	}
	r.answer(r.v, ask, []byte("v"))
	res := waitResult(t, ch)
	// A chmod moves the program's ctime, so it is caught as changed after
	// the ask (or, where ctime does not move, exec says permission denied).
	if res.Status != "failed" || res.Failed != "start" || res.Reason == "" {
		t.Fatalf("result %+v", res)
	}
	d, ok := r.v.nextDone(5 * time.Second)
	if !ok || d.Outcome != "failed" || d.Failed != "start" || d.Exit != nil || d.ReasonCt == "" {
		t.Fatalf("secret_done %+v", d)
	}
}

func TestSecretDoneSaysTheCommandTimedOut(t *testing.T) {
	r := newSecretRig(t)
	saved := secretCmdTimeout
	secretCmdTimeout = time.Second
	t.Cleanup(func() { secretCmdTimeout = saved })
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToCommand: sinkArgv(t, "sleep", ""), Wait: 30})
	r.answer(r.v, r.v.nextAsk(), []byte("v"))
	if res := waitResult(t, ch); res.Status != "failed" {
		t.Fatalf("result %+v", res)
	}
	d, ok := r.v.nextDone(5 * time.Second)
	if !ok || d.Outcome != "failed" || d.Failed != "timeout" || d.Exit != nil {
		t.Fatalf("secret_done %+v", d)
	}
}

// The reason is the system's words, capped, and dropped if it shows the
// value.
func TestSecretReasonIsCappedAndNeverTheValue(t *testing.T) {
	v := []byte("hunter2-secret")
	if got := secretReason(errors.New("bad "+string(v)), v); got != "" {
		t.Errorf("a reason with the value was kept: %q", got)
	}
	if got := secretReason(&os.PathError{Op: "open", Path: "/x", Err: syscall.ENOENT}, v); got != syscall.ENOENT.Error() {
		t.Errorf("reason %q, want the errno's words", got)
	}
	if got := secretReason(errors.New(strings.Repeat("x", 500)), v); len(got) > 200 {
		t.Errorf("reason is %d long", len(got))
	}
	if secretReason(nil, v) != "" {
		t.Error("a reason with no error")
	}
}
