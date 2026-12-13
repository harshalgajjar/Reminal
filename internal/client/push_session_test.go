// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"testing"
	"time"

	"reminal/internal/session"
)

// A tap on a machine's alert opens that machine: the alert carries the
// address of its session in use most recently (a terminal, never a port
// forward), in the one form the page's service worker opens (sw.js
// notificationURL); with no session running it opens home.
func TestAMachineAlertOpensItsSession(t *testing.T) {
	isolateHome(t)
	var got [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		p, _ := base64.StdEncoding.DecodeString(body["payload"].(string))
		got = append(got, p)
		_ = json.NewEncoder(w).Encode(map[string]int{"status": 201})
	}))
	defer srv.Close()
	old := pushURL
	pushURL = func() string { return srv.URL + "/push" }
	defer func() { pushURL = old }()

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, _, err := AddOwner(ownerID(pub), "phone"); err != nil {
		t.Fatal(err)
	}
	sub, priv, auth := newTestSub(t, "https://fcm.googleapis.com/fcm/send/s")
	e := pushEntry{DevicePub: base64.StdEncoding.EncodeToString(pub), Sub: sub, Token: testPushToken}
	urlOf := func() string {
		t.Helper()
		got = nil
		deliverPush(e, pushMessage{Title: "host", Body: "Battery at 9%", Tag: "battery"})
		if len(got) != 1 {
			t.Fatalf("%d alerts sent, want 1", len(got))
		}
		var m pushMessage
		if err := json.Unmarshal(openPush(t, priv, auth, got[0]), &m); err != nil {
			t.Fatal(err)
		}
		return m.URL
	}

	if u := urlOf(); u != "/" {
		t.Errorf("no session running: url %q, want /", u)
	}

	pid, now := os.Getpid(), time.Now()
	for _, a := range []session.Active{
		{ID: "ABCD2345", PID: pid, LastActivity: now.Add(-time.Hour)},
		{ID: "WXYZ6789", PID: pid, LastActivity: now.Add(-time.Minute)},
		{ID: "PQRS2345", PID: pid, Kind: session.KindPort, Port: 3000, LastActivity: now},
	} {
		if err := session.WriteActive(a); err != nil {
			t.Fatal(err)
		}
	}
	u := urlOf()
	if u != "/?s=WXYZ6789" {
		t.Errorf("url %q, want the session in use most recently, /?s=WXYZ6789", u)
	}
	// The service worker's own check (sw.js notificationURL) lets it through.
	if !regexp.MustCompile(`^/\?s=[A-HJ-NP-Z2-9]{8}$`).MatchString(u) {
		t.Errorf("url %q is not a form the page opens", u)
	}
}
