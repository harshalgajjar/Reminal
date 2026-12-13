// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"reminal/internal/crypto"
	"reminal/internal/protocol"
)

// setWindowsHome mirrors the HOME override onto USERPROFILE, which spawnHome
// reads on Windows.
func setWindowsHome(t *testing.T, home string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	}
}

// A requested cwd under home: ~/a exists, b and c do not. The missing names are
// reported outermost first, and under is the deepest folder that exists, spelled
// as it was given; a trailing separator is kept out of it, and a path whose only
// existing part is home gives "~".
func TestMissingSpawnDirsNamesTheMissing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	setWindowsHome(t, home)
	if err := os.Mkdir(filepath.Join(home, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, given := range []string{"~/a/b/c", "~/a/b/c/"} {
		under, names, err := missingSpawnDirs(given)
		if err != nil {
			t.Fatalf("%q: %v", given, err)
		}
		if under != "~/a" {
			t.Fatalf("%q: under = %q, want ~/a", given, under)
		}
		if strings.Join(names, "/") != "b/c" {
			t.Fatalf("%q: names = %v, want [b c]", given, names)
		}
	}
	under, names, err := missingSpawnDirs("~/x")
	if err != nil || under != "~" || strings.Join(names, "/") != "x" {
		t.Fatalf("~/x: under=%q names=%v err=%v, want ~ [x] nil", under, names, err)
	}
}

// Paths that are not under home are refused outright, with no names (so a page
// never offers to make them): absolute paths elsewhere, a sibling of home, and
// paths that climb out with "..".
func TestMissingSpawnDirsRefusesOutsideHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	setWindowsHome(t, home)
	elsewhere := "/etc/x"
	if runtime.GOOS == "windows" {
		elsewhere = `C:\x`
	}
	for _, given := range []string{elsewhere, home + "-other" + string(filepath.Separator) + "x", "~/../x", "~/a/../../x"} {
		under, names, err := missingSpawnDirs(given)
		if err == nil {
			t.Fatalf("%q: expected a refusal, got under=%q names=%v", given, under, names)
		}
		if len(names) != 0 {
			t.Fatalf("%q: a refused path must carry no names, got %v", given, names)
		}
	}
}

// A symlink in the path is never offered — the make descends with O_NOFOLLOW, so
// a link is refused whether it leaves home or stays inside it.
func TestMissingSpawnDirsRefusesALink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	setWindowsHome(t, home)
	outside := t.TempDir() // a different temp root, not under home
	if err := os.Symlink(outside, filepath.Join(home, "out")); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	if _, names, err := missingSpawnDirs("~/out/new"); err == nil || len(names) != 0 {
		t.Fatalf("~/out/new via a link out should be refused, got names=%v err=%v", names, err)
	}
	// A link that stays in home, onto a real folder, is refused too: a make
	// won't follow it, so an offer must not promise it.
	if err := os.Mkdir(filepath.Join(home, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "real"), filepath.Join(home, "in")); err != nil {
		t.Fatal(err)
	}
	if _, names, err := missingSpawnDirs("~/in/new"); err == nil || len(names) != 0 {
		t.Fatalf("~/in/new via a link in home should be refused, got names=%v err=%v", names, err)
	}
}

// A file where a folder is expected is refused, saying so.
func TestMissingSpawnDirsRefusesAFileInTheWay(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	setWindowsHome(t, home)
	if err := os.WriteFile(filepath.Join(home, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, names, err := missingSpawnDirs("~/f/new")
	if err == nil || !strings.Contains(err.Error(), "is a file, not a folder") || len(names) != 0 {
		t.Fatalf("~/f/new should be refused as a file in the way, got names=%v err=%v", names, err)
	}
}

// makeSpawnDir creates the missing folders in order, each a real folder with the
// same mode a plain os.Mkdir(…, 0755) gets here; an already-existing path makes
// nothing and errors not.
func TestMakeSpawnDirMakesInOrderWithNormalMode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	setWindowsHome(t, home)
	if err := os.Mkdir(filepath.Join(home, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := makeSpawnDir("~/a/b/c"); err != nil {
		t.Fatal(err)
	}
	// A baseline folder made the ordinary way, to compare the mode against
	// without reaching for the umask (which this all-platforms file cannot).
	probe := filepath.Join(home, "probe")
	if err := os.Mkdir(probe, 0o755); err != nil {
		t.Fatal(err)
	}
	wantMode := statMode(t, probe)
	for _, p := range []string{filepath.Join(home, "a", "b"), filepath.Join(home, "a", "b", "c")} {
		fi, err := os.Lstat(p)
		if err != nil || !fi.IsDir() {
			t.Fatalf("%s should be a folder: %v", p, err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != wantMode {
			t.Fatalf("%s mode %v, want %v", p, fi.Mode().Perm(), wantMode)
		}
	}
	// An existing target: nothing to do, no error.
	if err := makeSpawnDir("~/a/b/c"); err != nil {
		t.Fatalf("re-making an existing folder: %v", err)
	}
}

// Every refusal missingSpawnDirs can give leaves the disk untouched.
func TestMakeSpawnDirMakesNothingWhenRefused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	setWindowsHome(t, home)
	if err := os.WriteFile(filepath.Join(home, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	elsewhere := "/etc/reminal-should-not-make"
	if runtime.GOOS == "windows" {
		elsewhere = `C:\reminal-should-not-make`
	}
	for _, given := range []string{elsewhere, home + "-other/x", "~/../climb", "~/f/new"} {
		before := treeOf(t, home)
		if err := makeSpawnDir(given); err == nil {
			t.Fatalf("%q should have been refused", given)
		}
		if after := treeOf(t, home); after != before {
			t.Fatalf("%q changed the tree:\n before %v\n after  %v", given, before, after)
		}
	}
}

// resolveSpawnDir's missing-folder error keeps its plain words for every caller,
// and errors.As pulls the names/under out; a refused path carries none.
func TestResolveSpawnDirMissingCarriesNames(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	setWindowsHome(t, home)
	_, err := resolveSpawnDir("~/a/b")
	if err == nil || !strings.HasSuffix(err.Error(), ": there's no folder there") {
		t.Fatalf("missing folder error = %v, want the plain words", err)
	}
	var m *missingDirError
	if !errors.As(err, &m) || strings.Join(m.names, "/") != "a/b" || m.under != "~" {
		t.Fatalf("missing names/under not carried: %+v (err %v)", m, err)
	}
	// A path outside home: still an error, but no names to offer.
	_, err = resolveSpawnDir("~/../out")
	if err == nil {
		t.Fatal("a path outside home should error")
	}
	if errors.As(err, &m) && len(m.names) > 0 {
		t.Fatalf("a refused path must carry no names, got %v", m.names)
	}
}

// TestNewSessionMakesOnlyWithTheOwnersYes drives handleNewSession end to end:
// a missing start folder is made, and a session started there, ONLY on a valid
// owner proof for that exact path. Without mkdir the reply names the missing
// folders and makes nothing; mkdir with no proof, a proof for another path, a
// non-owner's proof, and a replayed proof are each refused, nothing made.
func TestNewSessionMakesOnlyWithTheOwnersYes(t *testing.T) {
	newAgent := func(t *testing.T) (*Agent, *crypto.Box, *string) {
		box, err := crypto.NewBox(mustSessionKey(t))
		if err != nil {
			t.Fatal(err)
		}
		spawnedCwd := new(string)
		a := &Agent{sessionID: "DIRCHAN1", box: box, machine: true, dirLimits: newDirLimits()}
		a.spawn = func(name, cwd string) (*SpawnedSession, error) {
			// Faithful to real Spawn: the same folder check runs (so the
			// missing-folder error is produced), but no shell is forked.
			if _, derr := resolveSpawnDir(cwd); derr != nil {
				return nil, derr
			}
			*spawnedCwd = cwd
			return &SpawnedSession{ID: "NEWSESS1", PIN: "4242"}, nil
		}
		return a, box, spawnedCwd
	}
	send := func(t *testing.T, a *Agent, box *crypto.Box, body map[string]any) newSessionReply {
		enc, err := box.Encrypt(mustJSON(t, body))
		if err != nil {
			t.Fatal(err)
		}
		return captureNewSession(t, a, box, enc)
	}

	t.Run("without mkdir names the missing and makes nothing", func(t *testing.T) {
		home := isolateHome(t)
		a, box, spawned := newAgent(t)
		got := send(t, a, box, map[string]any{"cwd": "~/proj/app", "req_id": "a"})
		if got.ID != "" || !strings.HasSuffix(got.Error, "there's no folder there") {
			t.Fatalf("want a missing-folder error, got %+v", got)
		}
		if strings.Join(got.Missing, "/") != "proj/app" || got.MissingUnder != "~" {
			t.Fatalf("missing/under not reported: %+v", got)
		}
		if *spawned != "" || dirExists(filepath.Join(home, "proj")) {
			t.Fatalf("nothing should have been made (spawned=%q)", *spawned)
		}
	})

	t.Run("mkdir without a proof is refused", func(t *testing.T) {
		home := isolateHome(t)
		a, box, spawned := newAgent(t)
		got := send(t, a, box, map[string]any{"cwd": "~/proj/app", "req_id": "b", "mkdir": true})
		if got.ID != "" || got.Error == "" {
			t.Fatalf("mkdir with no proof should be refused: %+v", got)
		}
		if *spawned != "" || dirExists(filepath.Join(home, "proj")) {
			t.Fatal("a refused mkdir made a folder")
		}
	})

	t.Run("a proof for another path is refused", func(t *testing.T) {
		home := isolateHome(t)
		priv := enrolOwner(t)
		a, box, spawned := newAgent(t)
		proof := signAction(t, priv, "DIRCHAN1", SpawnMkdirAction("~/other"), time.Now().Unix())
		got := send(t, a, box, map[string]any{"cwd": "~/proj/app", "req_id": "c", "mkdir": true, "proof": proof})
		if got.ID != "" || got.Error == "" {
			t.Fatalf("a proof for another path should be refused: %+v", got)
		}
		if *spawned != "" || dirExists(filepath.Join(home, "proj")) {
			t.Fatal("a mis-signed mkdir made a folder")
		}
	})

	t.Run("a non-owner's proof is refused", func(t *testing.T) {
		home := isolateHome(t)
		_ = enrolOwner(t)
		_, stranger, _ := ed25519.GenerateKey(rand.Reader)
		a, box, spawned := newAgent(t)
		proof := signAction(t, stranger, "DIRCHAN1", SpawnMkdirAction("~/proj/app"), time.Now().Unix())
		got := send(t, a, box, map[string]any{"cwd": "~/proj/app", "req_id": "d", "mkdir": true, "proof": proof})
		if got.ID != "" || got.Error == "" {
			t.Fatalf("a non-owner's proof should be refused: %+v", got)
		}
		if *spawned != "" || dirExists(filepath.Join(home, "proj")) {
			t.Fatal("a non-owner made a folder")
		}
	})

	t.Run("a valid proof makes it, a replay does not", func(t *testing.T) {
		home := isolateHome(t)
		priv := enrolOwner(t)
		a, box, spawned := newAgent(t)
		proof := signAction(t, priv, "DIRCHAN1", SpawnMkdirAction("~/proj/app"), time.Now().Unix())
		got := send(t, a, box, map[string]any{"cwd": "~/proj/app", "req_id": "e", "mkdir": true, "proof": proof})
		if got.Error != "" || got.ID != "NEWSESS1" {
			t.Fatalf("a valid proof should make and spawn: %+v", got)
		}
		if *spawned != "~/proj/app" || !dirExists(filepath.Join(home, "proj", "app")) {
			t.Fatalf("the folder should exist and the session start there (spawned=%q)", *spawned)
		}
		*spawned = ""
		// The same proof again: a replay, refused — even though the folder now
		// exists, the proof's nonce is spent.
		got = send(t, a, box, map[string]any{"cwd": "~/proj/app", "req_id": "f", "mkdir": true, "proof": proof})
		if got.ID != "" || got.Error == "" {
			t.Fatalf("a replayed proof should be refused: %+v", got)
		}
	})
}

// --- helpers ---

type newSessionReply struct {
	ReqID        string   `json:"req_id"`
	ID           string   `json:"id"`
	PIN          string   `json:"pin"`
	Error        string   `json:"error"`
	Missing      []string `json:"missing"`
	MissingUnder string   `json:"missing_under"`
}

func captureNewSession(t *testing.T, a *Agent, box *crypto.Box, enc string) newSessionReply {
	t.Helper()
	got := make(chan protocol.Message, 4)
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			var m protocol.Message
			if err := c.ReadJSON(&m); err != nil {
				return
			}
			got <- m
		}
	}))
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	a.handleNewSession(conn, enc)
	var msg protocol.Message
	select {
	case msg = <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("no reply written")
	}
	if msg.Type != protocol.TypeNewSession {
		t.Fatalf("reply type %q", msg.Type)
	}
	pt, err := box.Decrypt(msg.Data)
	if err != nil {
		t.Fatal(err)
	}
	var reply newSessionReply
	if err := json.Unmarshal(pt, &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

// enrolOwner enrols a fresh owner of this (isolated) machine and returns its
// signing key. isolateHome must already have run.
func enrolOwner(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	if _, _, err := AddOwner(ownerID(pub), "test device"); err != nil {
		t.Skipf("cannot enrol an owner here: %v", err)
	}
	return priv
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func statMode(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func dirExists(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.IsDir()
}

// treeOf is a stable listing of everything under root, to prove a refusal
// changed nothing.
func treeOf(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err == nil {
			b.WriteString(p)
			b.WriteByte('\n')
		}
		return nil
	})
	return b.String()
}
