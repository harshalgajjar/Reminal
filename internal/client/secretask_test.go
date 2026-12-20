// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"reminal/internal/protocol"
)

// secretSink is the command a test names as the destination. mode:
// "record" writes its argv, environment, its parent's, and the SHA-256 of
// stdin to out; "marker" writes out to say it ran; "echo" prints stdin;
// "echo64" prints stdin's base64; "hello" prints a fixed line.
func secretSink(mode string, rest []string) int {
	in, _ := io.ReadAll(os.Stdin)
	out := ""
	if len(rest) > 0 {
		out = rest[0]
	}
	switch mode {
	case "record":
		var b bytes.Buffer
		h := sha256.Sum256(in)
		fmt.Fprintf(&b, "stdin-sha256=%s\n", hex.EncodeToString(h[:]))
		fmt.Fprintf(&b, "args=%q\nenv=%q\n", os.Args, os.Environ())
		for _, p := range []string{"/proc/self/cmdline", "/proc/self/environ", fmt.Sprintf("/proc/%d/cmdline", os.Getppid()), fmt.Sprintf("/proc/%d/environ", os.Getppid())} {
			if c, err := os.ReadFile(p); err == nil {
				fmt.Fprintf(&b, "%s=%q\n", p, c)
			}
		}
		_ = os.WriteFile(out, b.Bytes(), 0o600)
	case "marker":
		_ = os.WriteFile(out, []byte("ran"), 0o600)
	case "echo":
		os.Stdout.Write(in)
	case "echo64":
		fmt.Println("token: " + base64.StdEncoding.EncodeToString(in))
	case "hello":
		fmt.Println("Set the secret")
	case "sleep":
		time.Sleep(30 * time.Second)
	}
	return 0
}

func sinkArgv(t *testing.T, mode, out string) []string {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return []string{exe, "secret-sink", mode, out}
}

// captureStd swaps the process's stdout and stderr (where a session prints
// its notices) for a file until the test ends; the returned func gives back
// what was written so far. Taken before the rig (newSecretRig), so the swap
// is in place before the session's reader starts and given back only after
// its cleanup stopped that reader: given back earlier (in the test, or by a
// cleanup that runs first), the reader's next notice ("Last viewer
// disconnected", as its viewer leaves) read os.Stdout as it was swapped
// back: a data race (CI, TestSecretCanaryReachesOnlyItsFile).
func captureStd(t *testing.T) func() []byte {
	f, err := os.CreateTemp(t.TempDir(), "std")
	if err != nil {
		t.Fatal(err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = f, f
	// Given back, and the file closed, as the test ends (registered after
	// its TempDir, so before it is removed: Windows cannot remove a file
	// that is still open).
	t.Cleanup(func() { os.Stdout, os.Stderr = oldOut, oldErr; _ = f.Close() })
	return func() []byte {
		b, _ := os.ReadFile(f.Name())
		return b
	}
}

// Test 1: a canary through a whole ask is found where it was sent (the
// file) and nowhere else: not in the result the agent gets (MCP and CLI
// print it as it is), the transcript and search answers, the scrollback,
// anything under ~/.reminal (secrets.log included), or the session's
// stdout/stderr. Built with -tags secretleakcontrol the delivery also
// prints the value, and this test must fail.
func TestSecretCanaryReachesOnlyItsFile(t *testing.T) {
	stdout := captureStd(t) // first: given back after the rig's reader stops
	r := newSecretRig(t)
	value := canary(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "gh_token")
	ch := r.ask(SecretReq{Name: "GH_TOKEN", Why: "To test.", ToFile: target, Wait: 30})
	ask := r.v.nextAsk()
	r.answer(r.v, ask, []byte(value+"\n"))
	res := waitResult(t, ch)
	std := stdout()
	if res.Status != "stored" || res.Length != len(value) {
		t.Fatalf("result %+v", res)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != value {
		t.Fatalf("file holds %q (%v), want the canary", got, err)
	}
	if st, _ := os.Stat(target); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", st.Mode())
	}
	if d, ok := r.v.nextDone(5 * time.Second); !ok || d.Outcome != "stored" {
		t.Fatalf("secret_done %+v %v", d, ok)
	}
	tr, _ := r.a.handleTranscriptControl()
	se, _ := r.a.handleSearchControl(regexp.QuoteMeta(value))
	places := map[string][]byte{
		"agent result":   []byte(SecretReport(res)),
		"transcript":     []byte(tr),
		"search":         []byte(se),
		"plain":          []byte(r.a.plaintextTranscript()),
		"stdout/stderr":  std,
		"wait result":    []byte(SecretReport(r.a.waitSecret(ask.ID, 0))),
		"waiting result": []byte(fmt.Sprint(res)),
	}
	home, _ := os.UserHomeDir()
	_ = filepath.WalkDir(filepath.Join(home, ".reminal"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, rerr := os.ReadFile(p); rerr == nil {
				places[p] = b
			}
		}
		return nil
	})
	if _, ok := places[filepath.Join(home, ".reminal", "secrets.log")]; !ok {
		t.Error("no audit line was written")
	}
	for where, b := range places {
		if bytes.Contains(b, []byte(value)) {
			t.Errorf("the value leaked into %s", where)
		}
	}
}

// Test 2: a command gets the value on stdin only: not in its argv or
// environment, nor its parent's. Everywhere the helper writes its own
// os.Args and environment; on Linux also what /proc says of it and of its
// parent.
func TestSecretCommandGetsItOnStdinOnly(t *testing.T) {
	r := newSecretRig(t)
	value := canary(t)
	rec := filepath.Join(t.TempDir(), "rec")
	ch := r.ask(SecretReq{Name: "T", Why: "To test.", ToCommand: sinkArgv(t, "record", rec), Wait: 30})
	r.answer(r.v, r.v.nextAsk(), []byte(value))
	res := waitResult(t, ch)
	if res.Status != "ran" || res.Exit == nil || *res.Exit != 0 {
		t.Fatalf("result %+v", res)
	}
	b, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte(value))
	if !bytes.Contains(b, []byte("stdin-sha256="+hex.EncodeToString(h[:]))) {
		t.Error("the command's stdin was not the value")
	}
	if bytes.Contains(b, []byte(value)) {
		t.Error("the value is in the command's argv or environment, or its parent's")
	}
	if bytes.Contains(b, []byte("REMINAL_")) {
		t.Error("the command was given REMINAL_ variables")
	}
}

// Test 3: file rules.
func TestSecretFileRules(t *testing.T) {
	isolateHome(t)
	home, _ := os.UserHomeDir()
	dir := t.TempDir()
	if runtime.GOOS != "windows" {
		// a symlink at the path: refused (it is "already there")
		_ = os.WriteFile(filepath.Join(dir, "real"), nil, 0o600)
		_ = os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link"))
		if _, err := secretFileDest(filepath.Join(dir, "link"), false, ""); err == nil {
			t.Error("a symlink at the path was taken")
		}
		if _, err := secretFileDest(filepath.Join(dir, "link"), true, ""); err == nil {
			t.Error("a symlink at the path was taken to replace")
		}
		// group-writable parent
		gw := filepath.Join(dir, "gw")
		_ = os.Mkdir(gw, 0o700)
		_ = os.Chmod(gw, 0o770)
		if _, err := secretFileDest(filepath.Join(gw, "k"), false, ""); err == nil {
			t.Error("a group-writable folder was taken")
		}
	}
	_ = os.WriteFile(filepath.Join(dir, "exists"), []byte("x"), 0o600)
	if _, err := secretFileDest(filepath.Join(dir, "exists"), false, ""); err == nil {
		t.Error("an existing file was taken without overwrite")
	}
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	for _, p := range []string{filepath.Join(home, ".ssh", "authorized_keys"), filepath.Join(home, ".bashrc"), filepath.Join(home, ".reminal", "x"), filepath.Join(dir, ".zshrc")} {
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if _, err := secretFileDest(p, false, ""); err == nil {
			t.Errorf("%s was taken", p)
		}
	}
	// control: a plain new file in a private folder is taken, and written 0600.
	w, err := secretFileDest(filepath.Join(dir, "ok"), false, "")
	if err != nil {
		t.Fatalf("a new file in a private folder was refused: %v", err)
	}
	if err := secretWriteFile(w, []byte("v")); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(filepath.Join(dir, "ok")); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	// the folder swapped after the ask: nothing written
	sub := filepath.Join(dir, "sub")
	_ = os.Mkdir(sub, 0o700)
	w, err = secretFileDest(filepath.Join(sub, "k"), false, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Rename(sub, filepath.Join(dir, "sub-old"))
	_ = os.Mkdir(sub, 0o700)
	if err := secretWriteFile(w, []byte("v")); err == nil {
		t.Error("written into a folder swapped after the ask")
	}
	// a name created after the ask: not written through
	w, _ = secretFileDest(filepath.Join(dir, "late"), false, "")
	_ = os.WriteFile(filepath.Join(dir, "late"), []byte("theirs"), 0o600)
	if err := secretWriteFile(w, []byte("v")); err == nil {
		t.Error("written over a file made after the ask")
	}
}

// Test 4: what must not be taken.
func TestSecretAnswersThatMustNotBeTaken(t *testing.T) {
	r := newSecretRig(t)
	target := filepath.Join(t.TempDir(), "k")
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToFile: target, Wait: 30})
	ask := r.v.nextAsk()
	h := r.checkAsk(ask)
	pub, _ := base64.StdEncoding.DecodeString(ask.Pub)
	mk := func(v string, priv ed25519.PrivateKey, hash []byte) protocol.SecretAnswer {
		epk, ct, _ := sealSecret(pub, h, []byte(v))
		a := protocol.SecretAnswer{ID: ask.ID, Epk: base64.StdEncoding.EncodeToString(epk), Ct: base64.StdEncoding.EncodeToString(ct)}
		if priv != nil {
			a.Proof = r.proof(priv, secretAnswerAction(ask.ID, hash, epk, ct))
		}
		return a
	}
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	other := sha256.Sum256([]byte("another ask"))
	r.v.send(protocol.TypeSecretAnswer, mk("nope1", nil, h), true)          // no proof (a PIN guest)
	r.v.send(protocol.TypeSecretAnswer, mk("nope2", stranger, h), true)     // not an owner
	r.v.send(protocol.TypeSecretAnswer, mk("nope3", r.dev, other[:]), true) // bound to another ask
	r.v.send(protocol.TypeSecretAnswer, mk("nope4", r.dev, h), false)       // unsealed
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(target); err == nil {
		t.Fatal("an answer that must be refused was taken")
	}
	// control: the owner's sealed answer is taken; then it and a second are not.
	good := mk("yes", r.dev, h)
	frame := r.v.send(protocol.TypeSecretAnswer, good, true)
	if res := waitResult(t, ch); res.Status != "stored" {
		t.Fatalf("the owner's answer: %+v", res)
	}
	_ = os.Remove(target)
	_ = r.v.conn.WriteMessage(1, frame)                              // the same frame again
	r.v.send(protocol.TypeSecretAnswer, good, true)                  // the same proof, a new frame
	r.v.send(protocol.TypeSecretAnswer, mk("again", r.dev, h), true) // a second valid answer
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(target); err == nil {
		t.Fatal("a replay or second answer was taken")
	}
}

// An ask past its time is not answered.
func TestSecretExpiredAskIsRefused(t *testing.T) {
	r := newSecretRig(t)
	target := filepath.Join(t.TempDir(), "k")
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToFile: target, Wait: 30})
	ask := r.v.nextAsk()
	r.a.secrets.mu.Lock()
	s := r.a.secrets.open
	r.a.secrets.mu.Unlock()
	r.a.expireSecret(s)
	if res := waitResult(t, ch); res.Status != "expired" {
		t.Fatalf("result %+v", res)
	}
	r.answer(r.v, ask, []byte("late"))
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(target); err == nil {
		t.Fatal("an expired ask was answered")
	}
}

// Test 5: an unapproved command never runs.
func TestSecretUnapprovedCommandNeverRuns(t *testing.T) {
	r := newSecretRig(t)
	for _, how := range []string{"decline", "cancel", "expire", "other-argv"} {
		marker := filepath.Join(t.TempDir(), "ran")
		ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToCommand: sinkArgv(t, "marker", marker), Wait: 30})
		ask := r.v.nextAsk()
		h := r.checkAsk(ask)
		switch how {
		case "decline":
			r.v.send(protocol.TypeSecretAnswer, protocol.SecretAnswer{ID: ask.ID, Decline: true, Proof: r.proof(r.dev, secretDeclineAction(ask.ID, h))}, true)
		case "cancel":
			if _, err := CancelSecret(r.a.sessionID, ask.ID); err != nil {
				t.Fatal(err)
			}
		case "expire":
			r.a.secrets.mu.Lock()
			s := r.a.secrets.open
			r.a.secrets.mu.Unlock()
			r.a.expireSecret(s)
		case "other-argv":
			changed := ask
			changed.Dest.Argv = append([]string{}, ask.Dest.Argv...)
			changed.Dest.Argv[len(changed.Dest.Argv)-1] = marker + "x"
			oh, _ := secretAskHash(changed)
			pub, _ := base64.StdEncoding.DecodeString(ask.Pub)
			epk, ct, _ := sealSecret(pub, oh, []byte("v"))
			r.v.send(protocol.TypeSecretAnswer, protocol.SecretAnswer{ID: ask.ID, Epk: base64.StdEncoding.EncodeToString(epk), Ct: base64.StdEncoding.EncodeToString(ct),
				Proof: r.proof(r.dev, secretAnswerAction(ask.ID, oh, epk, ct))}, true)
			time.Sleep(500 * time.Millisecond)
			_, _ = CancelSecret(r.a.sessionID, ask.ID)
		}
		res := waitResult(t, ch)
		time.Sleep(300 * time.Millisecond)
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("%s: the command ran", how)
		}
		if res.Status == "ran" || res.Status == "stored" {
			t.Errorf("%s: result %+v", how, res)
		}
		r.a.secrets.mu.Lock()
		r.a.secrets.made = nil // the hourly limit is not what this tests
		r.a.secrets.mu.Unlock()
	}
	for _, p := range []string{"bash", "env", "python3", "tee", "sh"} {
		if _, err := secretCommandDest([]string{p, "-c", "x"}, t.TempDir()); err == nil {
			t.Errorf("%s was taken as the command", p)
		}
	}
	// control: an approved command does run.
	marker := filepath.Join(t.TempDir(), "ran")
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToCommand: sinkArgv(t, "marker", marker), Wait: 30})
	r.answer(r.v, r.v.nextAsk(), []byte("v"))
	if res := waitResult(t, ch); res.Status != "ran" {
		t.Fatalf("approved: %+v", res)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("the approved command did not run: the checks above prove nothing")
	}
}

// Test 6: output that shows the value is withheld.
func TestSecretCommandOutputWithTheValueIsWithheld(t *testing.T) {
	r := newSecretRig(t)
	for _, c := range []struct {
		mode     string
		withheld bool
	}{{"echo", true}, {"echo64", true}, {"hello", false}} {
		value := canary(t)
		ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToCommand: sinkArgv(t, c.mode, ""), Wait: 30})
		r.answer(r.v, r.v.nextAsk(), []byte(value))
		res := waitResult(t, ch)
		if strings.Contains(SecretReport(res), value) {
			t.Errorf("%s: the value reached the agent", c.mode)
		}
		if (res.OutputWithheld != "") != c.withheld {
			t.Errorf("%s: withheld=%q output=%q", c.mode, res.OutputWithheld, res.Output)
		}
		r.a.secrets.mu.Lock()
		r.a.secrets.made = nil
		r.a.secrets.mu.Unlock()
	}
	for skip := 0; skip < 3; skip++ {
		v := []byte("sk-abcdefghijklmnop")
		pre := []byte("xyz"[:skip])
		out := []byte("data " + base64.StdEncoding.EncodeToString(append(pre, v...)))
		if !secretOutputHas(out, v) {
			t.Errorf("base64 at alignment %d not caught", skip)
		}
	}
	if !secretOutputHas([]byte(hex.EncodeToString([]byte("abcdef"))), []byte("abcdef")) {
		t.Error("hex not caught")
	}
}

// Test 7: a process that is not in this session is refused, whatever it
// says about itself.
func TestSecretCallerMustBeInTheSession(t *testing.T) {
	r := newSecretRig(t)
	saved := secretCallerOK
	t.Cleanup(func() { secretCallerOK = saved })
	secretCallerOK = func(int) bool { return false }
	if _, err := RequestSecret(r.a.sessionID, SecretReq{Name: "K", Why: "To test.", ToFile: filepath.Join(t.TempDir(), "k")}); err == nil || !strings.Contains(err.Error(), "only a program running in this session") {
		t.Fatalf("a caller outside the session was served: %v", err)
	}
	// control: the real check, this process being the session's.
	secretCallerOK = saved
	res, err := RequestSecret(r.a.sessionID, SecretReq{Name: "K", Why: "To test.", ToFile: filepath.Join(t.TempDir(), "k"), Wait: 1})
	if err != nil || res.Status != "waiting" {
		t.Fatalf("a caller in the session was refused: %+v %v", res, err)
	}
}

// Test 8: plumbing.
func TestSecretTypesStayOffTheMachineChannel(t *testing.T) {
	for _, mt := range []protocol.MessageType{protocol.TypeSecretAsk, protocol.TypeSecretSeen, protocol.TypeSecretAnswer, protocol.TypeSecretDone} {
		if machineAccepts[mt] {
			t.Errorf("the machine channel accepts %s: it has no session to deliver to", mt)
		}
		if !protocol.Sealable(mt) {
			t.Errorf("%s is not sealable", mt)
		}
	}
}

// The crypto round trip, and the canonical JSON the viewer recomputes.
func TestSecretCryptoAndCanonicalJSON(t *testing.T) {
	ask := protocol.SecretAsk{ID: "sk_x", Name: "N", Why: "w <&>", Dest: protocol.SecretDest{Kind: "file", Argv: []string{}}, Warnings: []string{}}
	b, _ := canonicalJSON(ask)
	want := `{"confirm":false,"dest":{"argv":[],"cwd":"","kind":"file","overwrite":false,"path":"","resolved":""},"expires":0,"harness":"","id":"sk_x","linux_stdin_note":false,"machine":"","max_len":0,"name":"N","pub":"","session":"","warnings":[],"why":"w <&>"}`
	if string(b) != want {
		t.Fatalf("canonical:\n%s\nwant\n%s", b, want)
	}
	priv, _ := ecdhGen()
	h := sha256.Sum256([]byte("h"))
	for _, n := range []int{1, 1024, 1025, 16384} {
		v := bytes.Repeat([]byte("a"), n)
		epk, ct, err := sealSecret(priv.PublicKey().Bytes(), h[:], v)
		if err != nil {
			t.Fatal(err)
		}
		got, err := openSecret(priv, h[:], epk, ct)
		if err != nil || !bytes.Equal(got, v) {
			t.Fatalf("%d: %v", n, err)
		}
	}
	if _, err := secretPad(make([]byte, 16385)); err == nil {
		t.Error("over 16 KiB padded")
	}
}
