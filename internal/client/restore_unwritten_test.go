// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"reminal/internal/session"
)

// The record a session saves for a Claude Code left at its prompt, never sent
// anything, exactly as 3.2.30 to 3.2.34 wrote it: a conversation id (Claude Code
// has one from its start) and no no_turn. Claude Code writes the conversation
// only on its first message, so there is none on disk. After a reboot the
// restore typed `claude --resume <that id>`, which Claude Code answers "No
// conversation found" and exits: the session came back a bare shell, saying
// nothing.
const unwrittenRecord = `{"id":"8XL5JSF6","name":"noturn","cwd":"/root/h/w/noturn","headless":true,"fg":"claude","fg_args":["claude"],"conv":"7458276c-a263-465b-9479-c572d7bbec4a","saved_at":"2026-12-17T16:42:42.607537087Z"}`

// claudeProjects makes Claude Code's conversation folder under home, with one
// other conversation in it (someone's turn elsewhere), so it is there to look in.
func claudeProjects(t *testing.T, home string) string {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := filepath.Join(home, ".claude", "projects")
	other := filepath.Join(dir, "-root-h-w-turn", "5e34fecd-3a9c-41be-8ce4-7f6aea2ac1c0.jsonl")
	if err := os.MkdirAll(filepath.Dir(other), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAConversationNeverWrittenIsStartedAfreshNotResumed(t *testing.T) {
	home := isolateHome(t)
	projects := claudeProjects(t, home)
	var r session.Restore
	if err := json.Unmarshal([]byte(unwrittenRecord), &r); err != nil {
		t.Fatalf("the record those versions wrote does not read: %v", err)
	}
	if r.NoTurn || r.Fg != "claude" || r.Conv == "" {
		t.Fatalf("fixture read as %+v", r)
	}
	argv, note := resumePlan(r, []session.Restore{r})
	if !reflect.DeepEqual(argv, []string{"claude"}) {
		t.Errorf("restore types %q: a conversation that was never written can't be resumed (Claude Code exits, a bare shell is left); want a fresh claude", argv)
	}
	if want := "Started afresh: claude's conversation was never saved (nothing had been sent yet). If it is saved somewhere else, run: claude --resume " + r.Conv; note != want {
		t.Errorf("note %q, want %q: the person must be told why it was not resumed, in the signed words", note, want)
	}
	// Control: the same record, its conversation on disk (a turn ran): resumed
	// by its id, as before.
	conv := filepath.Join(projects, "-root-h-w-noturn", r.Conv+".jsonl")
	if err := os.MkdirAll(filepath.Dir(conv), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conv, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if argv, note := resumePlan(r, []session.Restore{r}); !reflect.DeepEqual(argv, []string{"claude", "--resume", r.Conv}) || note != "" {
		t.Errorf("a written conversation: got %q, note %q; want it resumed by id", argv, note)
	}
}

// Where the conversations are kept is not there to look in (another
// CLAUDE_CONFIG_DIR, a folder this process can't see): nothing is known, so
// the record is resumed as it always was.
func TestAConversationThatCannotBeLookedForIsResumedAsBefore(t *testing.T) {
	isolateHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	var r session.Restore
	if err := json.Unmarshal([]byte(unwrittenRecord), &r); err != nil {
		t.Fatal(err)
	}
	if argv, _ := resumePlan(r, []session.Restore{r}); !reflect.DeepEqual(argv, []string{"claude", "--resume", r.Conv}) {
		t.Errorf("got %q: with nowhere to look, the record should be resumed as before", argv)
	}
}

// What marks a turn on the session side: Claude Code's start, read as
// "working" on screen (no hook to say otherwise), or an earlier record that
// already said turn (the same mistake carried from save to save), must not
// make a conversation that is not on disk resumable. Once it is written, they
// count as before.
func TestATurnIsNotSeenInAConversationNotOnDisk(t *testing.T) {
	home := isolateHome(t)
	projects := claudeProjects(t, home)
	const id, conv = "NMXGC6WH", "0553259a-fbb4-4ff6-bb11-08a48eb3c1d2"
	r := session.Restore{ID: id, Fg: "claude", FgArgs: []string{"claude"}, Conv: conv}
	front := time.Now().Add(-time.Minute)
	a := &Agent{sessionID: id, attnFGAt: front, attnTurnAt: front.Add(time.Second)}
	if a.turnSeenIn(r) {
		t.Error("the agent's start read as working made a conversation never written resumable")
	}
	if err := session.WriteRestore(session.Restore{ID: id, Fg: "claude", FgArgs: []string{"claude"}, Conv: conv, SavedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	b := &Agent{sessionID: id, attnFGAt: time.Now()}
	if b.turnSeenIn(r) {
		t.Error("an earlier record's turn carried over to a conversation never written")
	}
	p := filepath.Join(projects, "-root-h-w-noturn", conv+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !a.turnSeenIn(r) || !b.turnSeenIn(r) {
		t.Error("written, its turn was not counted: it would be started afresh, its conversation left")
	}
	if !strings.HasPrefix(projects, home) {
		t.Fatal("projects outside the test's home")
	}
}
