// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeOpencode stands in for `opencode` (or `kilo`): its sessions, listed by
// `session list --format json` and each printed by `export <id>`, as
// opencode 1.19.6 and Kilo Code CLI 7.9.0 print them (fields this does not
// read among them). It lists every folder's sessions, as both do outside a
// git repository. It counts what it was asked.
type fakeOpencode struct {
	mu    sync.Mutex
	sess  []fakeSession
	asked []string
}

type fakeSession struct {
	id, dir string
	created time.Time
	said    []storedSaid
}

func (f *fakeOpencode) add(id, dir string, created time.Time, said ...storedSaid) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sess = append(f.sess, fakeSession{id, dir, created, said})
}

func (f *fakeOpencode) runs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

func (s fakeSession) updated() time.Time {
	if n := len(s.said); n > 0 {
		return s.said[n-1].At.Add(2 * time.Second)
	}
	return s.created
}

func (f *fakeOpencode) run(agent, dir string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, agent+" "+strings.Join(args, " ")+" @"+dir)
	ms := func(t time.Time) int64 { return t.UnixMilli() }
	switch {
	case slices.Equal(args, []string{"session", "list", "--format", "json"}):
		var list []map[string]any
		for i := len(f.sess) - 1; i >= 0; i-- {
			s := f.sess[i]
			list = append(list, map[string]any{"id": s.id, "title": "New session", "updated": ms(s.updated()), "created": ms(s.created),
				"projectId": "global", "directory": s.dir, "status": map[string]any{"type": "idle"}})
		}
		return json.MarshalIndent(list, "", "  ")
	case len(args) == 2 && args[0] == "export":
		for _, s := range f.sess {
			if s.id != args[1] {
				continue
			}
			var msgs []any
			for i, m := range s.said {
				mid := fmt.Sprintf("msg_%d", i)
				msgs = append(msgs,
					map[string]any{"info": map[string]any{"role": "user", "time": map[string]any{"created": ms(m.At)}, "agent": "build", "id": mid, "sessionID": s.id},
						"parts": []any{
							map[string]any{"type": "text", "text": m.Text, "id": "prt_a"},
							map[string]any{"type": "text", "text": "a file it read for the person", "synthetic": true, "id": "prt_b"},
							map[string]any{"type": "file", "mime": "text/plain", "url": "file:///x", "id": "prt_c"},
						}},
					map[string]any{"info": map[string]any{"role": "assistant", "parentID": mid, "time": map[string]any{"created": ms(m.At), "completed": ms(m.At)}},
						"parts": []any{
							map[string]any{"type": "reasoning", "text": "thinking"},
							map[string]any{"type": "text", "text": "Got it."},
						}})
			}
			return json.MarshalIndent(map[string]any{
				"info":     map[string]any{"id": s.id, "slug": "calm-panda", "directory": s.dir, "version": "1.19.6", "time": map[string]any{"created": ms(s.created), "updated": ms(s.updated())}},
				"messages": msgs,
			}, "", "  ")
		}
		return nil, errors.New("Session not found: " + args[1])
	}
	return nil, errors.New("unknown command")
}

// useFakeOpencode puts f in place of the agents' commands, and a clock the
// test moves, for this test.
func useFakeOpencode(t *testing.T) (*fakeOpencode, *time.Time) {
	t.Helper()
	f := &fakeOpencode{}
	now := time.Now()
	oldAsk, oldNow := agentAsk, askedNow
	agentAsk, askedNow = f.run, func() time.Time { return now }
	forgetAsked()
	t.Cleanup(func() { agentAsk, askedNow = oldAsk, oldNow; forgetAsked() })
	return f, &now
}

const (
	ocA = "ses_d77fcbad7ffegu7kFMjv9I9RKC"
	ocB = "ses_d77fca9c4ffeLqrXn4pkGfPVCi"
	ocC = "ses_d77fc9a13ffeYpXz8p2n1u13XT"
	ocD = "ses_d77fc3779ffegvJvNiPQdzRXrm"
	ocE = "ses_d77fbbe10ffe66i6weJWLN1Hp1"
)

// opencode's store, read through its own commands: `session list --format
// json` (id, directory, updated) in the folder, then `export <id>` for each
// of the folder's sessions written to since; the person's words are a user
// message's text parts with their times, not a part opencode added itself
// (synthetic), a file, or the agent's own. Another folder's sessions, and
// one not written to since, are not read. A session unchanged since it was
// last exported is not exported again.
func TestOpencodeStoreReadsItsSessions(t *testing.T) {
	for _, agent := range []string{"opencode", "kilo"} {
		t.Run(agent, func(t *testing.T) {
			f, _ := useFakeOpencode(t)
			t0 := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
			f.add(ocA, "/q", t0, storedSaid{At: t0.Add(10 * time.Second), Text: "my number is 101"}, storedSaid{At: t0.Add(11 * time.Second), Text: "and more"})
			f.add(ocB, "/q", t0, storedSaid{At: t0.Add(20 * time.Second), Text: "my number is 102"})
			f.add(ocC, "/elsewhere", t0, storedSaid{At: t0.Add(5 * time.Second), Text: "my number is 101"})
			f.add(ocD, "/q", t0.Add(-48*time.Hour), storedSaid{At: t0.Add(-48 * time.Hour), Text: "long ago"})
			store := convStores[agent]
			if store == nil {
				t.Fatalf("%s's store is not registered", agent)
			}
			got := store("/q", t0.Add(-time.Minute))
			if len(got) != 2 {
				t.Fatalf("got %d conversations: %+v", len(got), got)
			}
			for _, c := range got {
				if c.ID != ocA && c.ID != ocB || c.Cwd != "/q" || !c.Start.Equal(t0) {
					t.Fatalf("read %+v", c)
				}
				for _, s := range c.Said {
					if s.Text != "my number is 101" && s.Text != "my number is 102" && s.Text != "and more" {
						t.Fatalf("not the person's words: %+v", c)
					}
				}
				if c.ID == ocA && (len(c.Said) != 2 || !c.Said[0].At.Equal(t0.Add(10*time.Second))) {
					t.Fatalf("read %+v", c)
				}
			}
			want := []string{agent + " session list --format json @/q", agent + " export " + ocB + " @/q", agent + " export " + ocA + " @/q"}
			if runs := f.runs(); !slices.Equal(runs, want) {
				t.Fatalf("asked %q, want %q", runs, want)
			}
			store("/q", t0.Add(-time.Minute))
			if runs := f.runs(); len(runs) != 4 {
				t.Errorf("exported again what had not changed: %q", runs)
			}
		})
	}
}

// Three opencode (or Kilo) sessions in one folder each get their own
// conversation by the words sent in it; one that switched (/new, then
// words) gets the new one; one never sent anything gets none and asks
// nothing; one in another folder never gets this folder's. The commands run
// at most once a minute for a session, and not at all once the newest line
// sent there has its conversation.
func TestOpencodeReaderGivesEachSessionItsOwn(t *testing.T) {
	for _, agent := range []string{"opencode", "kilo"} {
		t.Run(agent, func(t *testing.T) {
			f, now := useFakeOpencode(t)
			t0 := now.Add(-time.Hour).Truncate(time.Millisecond)
			for i, id := range []string{ocA, ocB, ocC} {
				n := i + 1
				f.add(id, "/q", t0.Add(time.Duration(n)*time.Second),
					storedSaid{At: t0.Add(time.Duration(10*n) * time.Second), Text: fmt.Sprintf("my number is 10%d", n)})
			}
			f.add(ocE, "/elsewhere", t0, storedSaid{At: t0.Add(9 * time.Second), Text: "the other folder"})
			live := liveConvs[agent]
			if live == nil {
				t.Fatalf("%s has no reader", agent)
			}
			sent := func(n int) []typedLine {
				return []typedLine{newTypedLine(t0.Add(time.Duration(10*n-1)*time.Second), fmt.Sprintf("my number is 10%d", n))}
			}
			for i, want := range []string{ocA, ocB, ocC} {
				n := i + 1
				if got, _ := live(liveProc{pid: 840 + n, cwd: "/q", started: t0, sent: sent(n)}); got != want {
					t.Errorf("session %d: got %q, want %q", n, got, want)
				}
			}
			if got, _ := live(liveProc{pid: 900, cwd: "/q", started: t0}); got != "" {
				t.Errorf("never sent anything: got %q", got)
			}
			if got, _ := live(liveProc{pid: 901, cwd: "/elsewhere", started: t0, sent: sent(1)}); got != "" {
				t.Errorf("another folder: got %q", got)
			}
			// Known: asked again, nothing runs.
			before := len(f.runs())
			if got, _ := live(liveProc{pid: 842, cwd: "/q", started: t0, sent: sent(2)}); got != ocB {
				t.Errorf("again: got %q", got)
			}
			if runs := f.runs(); len(runs) != before {
				t.Errorf("ran again for a known conversation: %q", runs[before:])
			}
			// A switch: within the minute nothing runs yet; after it, the new one.
			f.add(ocD, "/q", t0.Add(40*time.Second), storedSaid{At: t0.Add(45 * time.Second), Text: "a fresh start"})
			switched := append(sent(2), newTypedLine(t0.Add(40*time.Second), "/new"), newTypedLine(t0.Add(44*time.Second), "a fresh start"))
			live(liveProc{pid: 842, cwd: "/q", started: t0, sent: switched})
			*now = now.Add(30 * time.Second)
			before = len(f.runs())
			live(liveProc{pid: 842, cwd: "/q", started: t0, sent: switched})
			if runs := f.runs(); len(runs) != before {
				t.Errorf("ran twice within a minute: %q", runs[before:])
			}
			*now = now.Add(time.Minute)
			if got, _ := live(liveProc{pid: 842, cwd: "/q", started: t0, sent: switched}); got != ocD {
				t.Errorf("switched: got %q, want %q", got, ocD)
			}
		})
	}
}
