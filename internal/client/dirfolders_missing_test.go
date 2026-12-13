// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"reminal/internal/crypto"
	"reminal/internal/protocol"
)

type dirFoldersReply struct {
	ReqID        string   `json:"req_id"`
	Folders      []string `json:"folders"`
	More         bool     `json:"more"`
	Error        string   `json:"error"`
	Missing      []string `json:"missing"`
	MissingUnder string   `json:"missing_under"`
}

func captureFoldersReply(t *testing.T, a *Agent, box *crypto.Box, path string) dirFoldersReply {
	t.Helper()
	body, err := json.Marshal(map[string]string{"path": path, "req_id": "r"})
	if err != nil {
		t.Fatal(err)
	}
	enc, err := box.Encrypt(body)
	if err != nil {
		t.Fatal(err)
	}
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
	a.handleDirFolders(conn, enc)
	var msg protocol.Message
	select {
	case msg = <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("no reply written")
	}
	if msg.Type != protocol.TypeDirFolders {
		t.Fatalf("reply type %q", msg.Type)
	}
	pt, err := box.Decrypt(msg.Data)
	if err != nil {
		t.Fatal(err)
	}
	var reply dirFoldersReply
	if err := json.Unmarshal(pt, &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

// The folder field's lookup names the folders a missing-but-makeable path could
// be made as (missing / missing_under), the same as a new-session spawn
// refusal, so a page can offer to make them before anything starts. A path that
// cannot be made (outside home) carries the plain error with no names, and an
// existing folder carries none.
func TestDirFoldersNamesTheMissing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	setWindowsHome(t, home)
	if err := os.Mkdir(filepath.Join(home, "Desktop"), 0o755); err != nil {
		t.Fatal(err)
	}
	box, err := crypto.NewBox(mustSessionKey(t))
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{sessionID: "DIRCHAN1", box: box, machine: true, dirLimits: newDirLimits()}

	// A missing folder right under home.
	r := captureFoldersReply(t, a, box, "~/Nope/x")
	if strings.Join(r.Missing, "/") != "Nope" || r.MissingUnder != "~" || r.Error == "" {
		t.Fatalf("~/Nope/x: want missing [Nope] under ~ with an error, got %+v", r)
	}
	// A missing folder under an existing one.
	r = captureFoldersReply(t, a, box, "~/Desktop/newapp/")
	if strings.Join(r.Missing, "/") != "newapp" || r.MissingUnder != "~/Desktop" || r.Error == "" {
		t.Fatalf("~/Desktop/newapp/: want missing [newapp] under ~/Desktop, got %+v", r)
	}
	// An existing folder: no missing.
	r = captureFoldersReply(t, a, box, "~/Desktop/")
	if len(r.Missing) != 0 || r.MissingUnder != "" || r.Error != "" {
		t.Fatalf("~/Desktop/: want no missing and no error, got %+v", r)
	}
	// A path outside home: an error, but nothing to offer.
	r = captureFoldersReply(t, a, box, "~/../out/x")
	if r.Error == "" || len(r.Missing) != 0 {
		t.Fatalf("~/../out/x: want an error and no missing, got %+v", r)
	}
}
