// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"reminal/internal/protocol"
)

// Hardening of request_secret. Each test here failed before its fix.

// fakeProgram makes an executable file named name in dir.
func fakeProgram(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/true\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A package runner's name does not exempt what it really is: a ./npx that
// is a link to a shell is refused.
func TestSecretHardenARunnerNameDoesNotHideAShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("making a symlink on Windows needs a privilege a test runner lacks; the resolved-program check is the same code on every OS")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	for _, n := range []string{"npx", "bunx", "pnpx"} {
		link := filepath.Join(dir, n)
		if err := os.Symlink(sh, link); err != nil {
			t.Fatal(err)
		}
		if _, err := secretCommandDest([]string{link, "-c", "echo hi"}, dir); err == nil {
			t.Errorf("%s, a link to sh, was taken as the command", n)
		}
	}
	// control: a real-looking npx (a plain program) is taken, with its warning.
	real := fakeProgram(t, t.TempDir(), "npx")
	w, err := secretCommandDest([]string{real, "wrangler"}, dir)
	if err != nil {
		t.Fatalf("a plain npx was refused: %v", err)
	}
	if !containsPrefix(w.warnings, "downloads:") {
		t.Errorf("npx without its warning: %v", w.warnings)
	}
}

func ecdhPub(b []byte) (*ecdh.PublicKey, error) { return ecdh.X25519().NewPublicKey(b) }

func containsPrefix(list []string, p string) bool {
	for _, s := range list {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// Programs whose arguments can run anything else, by name and by what a
// link resolves to, are refused.
func TestSecretHardenMoreProgramsAreRefused(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"awk", "gawk", "mawk", "sed", "find", "make", "git", "uvx", "pipx", "deno", "bun",
		"python3.12", "perl5.36", "ruby3.2", "node20", "xargs"} {
		p := fakeProgram(t, dir, n)
		if _, err := secretCommandDest([]string{p, "x"}, dir); err == nil {
			t.Errorf("%s was taken as the command", n)
		}
	}
	for _, argv := range [][]string{{"npm", "exec", "x"}, {"npm", "x", "y"}, {"bun", "x", "y"}} {
		p := fakeProgram(t, t.TempDir(), argv[0])
		if _, err := secretCommandDest(append([]string{p}, argv[1:]...), dir); err == nil {
			t.Errorf("%v was taken as the command", argv)
		}
	}
	if runtime.GOOS != "windows" {
		// A link with an innocent name to a refused program.
		target := fakeProgram(t, t.TempDir(), "gawk")
		link := filepath.Join(t.TempDir(), "mytool")
		_ = os.Symlink(target, link)
		if _, err := secretCommandDest([]string{link}, dir); err == nil {
			t.Error("a link named mytool to gawk was taken")
		}
	}
	// control: an ordinary program is taken.
	if _, err := secretCommandDest([]string{fakeProgram(t, t.TempDir(), "gh"), "secret", "set", "X"}, dir); err != nil {
		t.Fatalf("an ordinary program was refused: %v", err)
	}
}

// The ~/.ssh and ~/.reminal ban holds whatever the letter case, where the
// file system ignores it.
func TestSecretHardenBannedFoldersIgnoreCase(t *testing.T) {
	if !secretUnderFold("/home/u/.SSH/authorized_keys", "/home/u/.ssh", true) {
		t.Error("~/.SSH not taken for ~/.ssh with case folded")
	}
	// Without fold the comparison keeps case, except on Windows: there
	// filepath.Rel itself ignores case (NTFS keeps case in names but does
	// not tell names apart by it), so ~/.SSH is ~/.ssh either way.
	if got := secretUnderFold("/home/u/.SSH/x", "/home/u/.ssh", false); got != (runtime.GOOS == "windows") {
		t.Errorf("~/.SSH under ~/.ssh without fold = %v on %s", got, runtime.GOOS)
	}
	if secretUnderFold("/home/u/.sshx/k", "/home/u/.ssh", true) {
		t.Error("a sibling with a longer name taken as inside")
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		isolateHome(t)
		home, _ := os.UserHomeDir()
		_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
		if _, err := secretFileDest(filepath.Join(home, ".SSH", "authorized_keys"), false, ""); err == nil {
			t.Error("~/.SSH/authorized_keys was taken")
		}
	}
}

// The ban is by identity: the .reminal folder reminal really uses, reached
// by any path.
func TestSecretHardenBannedFoldersByIdentity(t *testing.T) {
	isolateHome(t)
	dir, err := reminalDir()
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(dir, 0o700)
	link := filepath.Join(t.TempDir(), "elsewhere")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(dir, link); err != nil {
			t.Fatal(err)
		}
		if _, err := secretFileDest(filepath.Join(link, "k"), false, ""); err == nil {
			t.Error("~/.reminal reached through a link was taken")
		}
	}
	if !secretInBanned(dir) {
		t.Error("the reminal folder is not banned by identity")
	}
	if secretInBanned(t.TempDir()) {
		t.Error("an ordinary folder is banned")
	}
}

// Command output and the failure reason reach only the device that
// answered, encrypted to it; the done is signed by the machine.
func TestSecretHardenOutputGoesOnlyToTheAnsweringDevice(t *testing.T) {
	r := newSecretRig(t)
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToCommand: sinkArgv(t, "hello", ""), Wait: 30})
	ask := r.v.nextAsk()
	r.answer(r.v, ask, []byte("value-1234"))
	res := waitResult(t, ch)
	if res.Status != "ran" || !strings.Contains(res.Output, "Set the secret") {
		t.Fatalf("the agent's result: %+v", res)
	}
	var raw []byte
	select {
	case raw = <-r.v.doneRaw:
	case <-time.After(5 * time.Second):
		t.Fatal("no secret_done")
	}
	if bytes.Contains(raw, []byte("Set the secret")) || bytes.Contains(raw, []byte(`"output"`)) {
		t.Fatalf("secret_done carries the output in the clear (every guest reads it): %s", raw)
	}
	var d protocol.SecretDone
	_ = json.Unmarshal(raw, &d)
	h := r.checkAsk(ask)
	// The answering device opens it, per WIRE.md.
	pub, _ := base64.StdEncoding.DecodeString(ask.Pub)
	peer, _ := ecdhPub(pub)
	shared, _ := r.lastEph.ECDH(peer)
	key, _ := hkdf.Key(sha256.New, shared, h, "reminal-secret-out-v1", 32)
	ct, _ := base64.StdEncoding.DecodeString(d.OutputCt)
	nonce, _ := base64.StdEncoding.DecodeString(d.OutputNonce)
	blk, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(blk)
	if len(nonce) != 12 || len(ct) < 16 {
		t.Fatalf("output_ct %q output_nonce %q", d.OutputCt, d.OutputNonce)
	}
	pt, err := gcm.Open(nil, nonce, ct, h)
	if err != nil {
		t.Fatalf("output_ct does not open for the answering device: %v", err)
	}
	if !strings.Contains(string(pt), "Set the secret") {
		t.Fatalf("output_ct holds %q", pt)
	}
	// Signed by the machine.
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	delete(m, "machine_sig")
	canon, _ := canonicalJSON(m)
	dh := sha256.Sum256(canon)
	msg := append(append([]byte("reminal-secret-done-v1"), r.a.sessionID...), dh[:]...)
	sig, _ := base64.StdEncoding.DecodeString(d.MachineSig)
	if !ed25519.Verify(r.machine, msg, sig) {
		t.Error("secret_done is not signed by the machine")
	}
}

// A command ask on Linux says so, signed in the ask.
func TestSecretHardenLinuxStdinNote(t *testing.T) {
	r := newSecretRig(t)
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToCommand: sinkArgv(t, "hello", ""), Wait: 1})
	ask := r.v.nextAsk()
	r.checkAsk(ask)
	waitResult(t, ch)
	if ask.LinuxStdinNote != (runtime.GOOS == "linux") {
		t.Errorf("linux_stdin_note %v on %s", ask.LinuxStdinNote, runtime.GOOS)
	}
}

// Redaction sees the value in more shapes.
func TestSecretHardenRedactionShapes(t *testing.T) {
	v := []byte("sk-live-0123456789abcdefghijklmnopqrstuvwxyz")
	wrap := func(s string, n int) string {
		var b strings.Builder
		for len(s) > n {
			b.WriteString(s[:n] + "\n")
			s = s[n:]
		}
		return b.String() + s
	}
	long := bytes.Repeat(v, 3)
	rev := func(b []byte) []byte {
		o := make([]byte, len(b))
		for i := range b {
			o[len(b)-1-i] = b[i]
		}
		return o
	}
	hx := hex.EncodeToString(v)
	var spaced, colons []string
	for i := 0; i < len(hx); i += 2 {
		spaced = append(spaced, hx[i:i+2])
	}
	colons = spaced
	for name, out := range map[string]string{
		"base64 at 76":     wrap(base64.StdEncoding.EncodeToString(long), 76),
		"base64 at 64":     wrap(base64.StdEncoding.EncodeToString(long), 64),
		"base32":           base32.StdEncoding.EncodeToString(v),
		"reversed":         string(rev(v)),
		"hex with spaces":  strings.Join(spaced, " "),
		"hex with colons":  strings.ToUpper(strings.Join(colons, ":")),
		"an 8-char part":   "token tail: " + string(v[10:18]),
		"a part at an end": "...jklmnopq",
	} {
		if !secretOutputHas([]byte(out), v) {
			t.Errorf("%s not caught", name)
		}
	}
	// control: unrelated output is passed on.
	if secretOutputHas([]byte("Set Actions secret GH_TOKEN for o/r\n"), v) {
		t.Error("unrelated output withheld")
	}
}

// The git check that runs at ask time does not run the project's own
// configured programs.
func TestSecretHardenGitCheckRunsNoProjectProgram(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("needs git and a #!/bin/sh fsmonitor hook; the git arguments and environment are the same code on every OS")
	}
	isolateHome(t)
	repo := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	hook := filepath.Join(t.TempDir(), "fsmon")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho x > "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"config", "core.fsmonitor", hook}} {
		if out, err := exec.Command(git, append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	_ = os.WriteFile(filepath.Join(repo, "tracked"), []byte("x"), 0o600)
	_ = exec.Command(git, "-C", repo, "add", "tracked").Run()
	_ = os.Remove(marker)
	w, err := secretFileDest(filepath.Join(repo, "new.key"), false, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the project's core.fsmonitor program ran at ask time")
	}
	if !w.confirm || !containsPrefix(w.warnings, "git_tracked") {
		t.Errorf("a file not ignored in a git project: %v", w.warnings)
	}
	// control: outside a project, no git warning.
	w, err = secretFileDest(filepath.Join(t.TempDir(), "k"), false, "")
	if err != nil || containsPrefix(w.warnings, "git_tracked") {
		t.Errorf("outside a project: %v %v", w, err)
	}
}

// A program changed in place after the ask (its ctime moves, as a chmod
// does) is not run.
func TestSecretHardenProgramChangedInPlaceIsNotRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod does not change a Windows file's ChangeTime reliably; TestSecretHardenProgramRewrittenAfterTheAskIsNotRun covers it there")
	}
	r := newSecretRig(t)
	exe, _ := os.Executable()
	prog := filepath.Join(t.TempDir(), "sink")
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prog, b, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "ran")
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToCommand: []string{prog, "secret-sink", "marker", marker}, Wait: 30})
	ask := r.v.nextAsk()
	time.Sleep(20 * time.Millisecond) // a ctime that can differ at coarse clocks
	if err := os.Chmod(prog, 0o700); err != nil {
		t.Fatal(err)
	}
	r.answer(r.v, ask, []byte("v"))
	res := waitResult(t, ch)
	if res.Status != "failed" || res.Failed != "start" {
		t.Errorf("result %+v", res)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a program changed after the ask ran")
	}
}

// The ask's private key bytes are zeroed when it ends, not only dropped.
func TestSecretHardenAskKeyIsZeroed(t *testing.T) {
	r := newSecretRig(t)
	ch := r.ask(SecretReq{Name: "K", Why: "To test.", ToFile: filepath.Join(t.TempDir(), "k"), Wait: 30})
	r.v.nextAsk()
	r.a.secrets.mu.Lock()
	s := r.a.secrets.open
	raw := s.privRaw
	r.a.secrets.mu.Unlock()
	if len(raw) != 32 {
		t.Fatalf("the ask keeps no raw key (%d bytes)", len(raw))
	}
	r.a.expireSecret(s)
	waitResult(t, ch)
	if !bytes.Equal(raw, make([]byte, 32)) {
		t.Error("the ask's private key bytes were not zeroed")
	}
}
