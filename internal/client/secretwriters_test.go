// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Programs that write what they read on stdin wherever their arguments say
// are refused as the command, by name and by what a link resolves to.
func TestSecretHardenWriteAnywhereToolsAreRefused(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"dd", "cp", "mv", "install", "rsync", "ln", "cat", "truncate", "split", "csplit", "shred", "sftp", "tee"} {
		p := fakeProgram(t, t.TempDir(), n)
		if _, err := secretCommandDest([]string{p, "/tmp/x"}, dir); err == nil {
			t.Errorf("%s was taken as the command", n)
		}
		if runtime.GOOS != "windows" {
			link := filepath.Join(t.TempDir(), "harmless")
			if err := os.Symlink(p, link); err != nil {
				t.Fatal(err)
			}
			if _, err := secretCommandDest([]string{link, "/tmp/x"}, dir); err == nil {
				t.Errorf("a link named harmless to %s was taken", n)
			}
		}
	}
	// control: an ordinary program is taken.
	if _, err := secretCommandDest([]string{fakeProgram(t, t.TempDir(), "gh"), "secret", "set", "X"}, dir); err != nil {
		t.Fatalf("an ordinary program was refused: %v", err)
	}
}

// The folder a command runs in is part of what the machine signs: an ask
// that differs only in it has another askHash, so a proof for one is no
// proof for the other.
func TestSecretCommandCwdIsSigned(t *testing.T) {
	dir := t.TempDir()
	w, err := secretCommandDest([]string{fakeProgram(t, t.TempDir(), "gh"), "secret", "set", "X"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if w.dest.Cwd != dir {
		t.Fatalf("dest.cwd %q, want %q", w.dest.Cwd, dir)
	}
	r := newSecretRig(t)
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToCommand: sinkArgv(t, "hello", ""), Cwd: dir, Wait: 1})
	ask := r.v.nextAsk()
	h := r.checkAsk(ask) // the machine signature verifies over it
	waitResult(t, ch)
	if ask.Dest.Cwd != dir {
		t.Fatalf("the ask's dest.cwd %q, want %q", ask.Dest.Cwd, dir)
	}
	b, _ := canonicalJSON(ask)
	enc, _ := json.Marshal(dir) // as JSON writes it (a Windows path's \ escaped)
	if !bytes.Contains(b, append([]byte(`"cwd":`), enc...)) {
		t.Errorf("cwd is not in the hashed form: %s", b)
	}
	other := ask
	other.Dest.Cwd = dir + "-elsewhere"
	oh, _ := secretAskHash(other)
	if bytes.Equal(oh, h) {
		t.Error("an ask with another cwd has the same askHash")
	}
}
