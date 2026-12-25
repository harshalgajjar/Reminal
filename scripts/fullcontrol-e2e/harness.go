// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build ignore

// The other end of the page's full control, for check.mjs: this binary's own
// relay serving the page as it is built (client.RunRelay, :8099), and a
// full-control service (helper.Host: its real gate, owner handshake,
// passkeys, pairing and control sessions) whose machine is stood in for.
//
//	POST /start?pub=<device key, base64>  starts the service with that
//	     device pinned (its passkeys made for http://localhost:8099); answers its id
//	POST /pair?pub=<device key>  opens a pairing code for that device, as
//	     reminal-helper pair does; answers it
//	POST /second-act  a hello signed by the other pinned device ("Old
//	     phone"), as the service answers it
//	POST /stoplocal  the banner's Stop, pressed at the computer
//	POST /desktop?d=<name>  the desktop the machine is on
//	GET  /log  what reached the machine, in order
//
// Nothing of the Windows side runs here.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"log"
	"net/http"
	"sync"
	"time"

	"reminal/internal/client"
	"reminal/internal/helper"
)

type machine struct {
	mu      sync.Mutex
	got     []helper.Request
	desktop string
}

// Do stands in for the Windows machine: a 1600x900 screen someone is
// signed in to, a frame of it scaled as the page asked, every request kept.
func (m *machine) Do(r helper.Request) (helper.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.got = append(m.got, r)
	res := helper.Result{Desktop: m.desktop, Session: 1, SignedIn: true}
	if r.Command == helper.CmdFrame {
		img := image.NewRGBA(image.Rect(0, 0, 1600, 900))
		for y := 0; y < 900; y++ {
			for x := 0; x < 1600; x++ {
				img.Set(x, y, color.RGBA{uint8(x / 7), uint8(y / 4), 120, 255})
			}
		}
		f, err := helper.EncodeFrame(img, r.MaxWidth)
		if err != nil {
			return res, err
		}
		res.Frame, res.Width, res.Height = f, 1600, 900
	}
	return res, nil
}

func devicePub(r *http.Request) (ed25519.PublicKey, bool) {
	pub, err := base64.StdEncoding.DecodeString(r.URL.Query().Get("pub"))
	return ed25519.PublicKey(pub), err == nil && len(pub) == ed25519.PublicKeySize
}

func main() {
	go func() { _ = client.RunRelay("8099") }()
	m := &machine{desktop: "Default"}
	pairs := helper.OpenPairBook("")
	var once sync.Once
	var id string
	var host *helper.Host
	var second ed25519.PrivateKey // another owner device, pinned too ("Old phone")
	http.HandleFunc("POST /start", func(w http.ResponseWriter, r *http.Request) {
		pub, ok := devicePub(r)
		if !ok {
			http.Error(w, "pub", http.StatusBadRequest)
			return
		}
		once.Do(func() {
			_, key, _ := ed25519.GenerateKey(rand.Reader)
			hp := key.Public().(ed25519.PublicKey)
			id = helper.ID(hp)
			_, second, _ = ed25519.GenerateKey(rand.Reader)
			secondPub := second.Public().(ed25519.PublicKey)
			pks, err := helper.OpenPasskeys("")
			if err != nil {
				log.Fatal(err)
			}
			h := &helper.Host{
				Key:      key,
				Gate:     helper.NewGate(hp, []ed25519.PublicKey{pub, secondPub}, time.Now().Add(-time.Second)),
				Exec:     m,
				Passkeys: pks,
				Pairs:    pairs,
				RP:       helper.RP{ID: "localhost", Origin: "http://localhost:8099"},
				Relay:    "ws://127.0.0.1:8099/ws",
				Hostname: "winbox",
				Version:  "e2e",
				SAS:      true,
				Labels:   map[string]string{helper.Fingerprint(pub): "Test browser", helper.Fingerprint(secondPub): "Old phone"},
				// A revoke keeps what is left: here, in memory only.
				SaveOwners: func(left []ed25519.PublicKey) error { return nil },
				Log:        func(e helper.Entry) { log.Println(e.String()) },
			}
			host = h
			go func() { _ = h.Run(make(chan struct{})) }()
		})
		_ = json.NewEncoder(w).Encode(map[string]string{"id": id})
	})
	http.HandleFunc("POST /pair", func(w http.ResponseWriter, r *http.Request) {
		pub, ok := devicePub(r)
		if !ok {
			http.Error(w, "pub", http.StatusBadRequest)
			return
		}
		code, err := pairs.Open(helper.ID(pub), time.Now())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"code": code})
	})
	// An act of the other owner device's (a hello), as the service takes
	// it: its answer's error, "" when taken.
	http.HandleFunc("POST /second-act", func(w http.ResponseWriter, r *http.Request) {
		if host == nil {
			http.Error(w, "not started", http.StatusConflict)
			return
		}
		hp, _ := helper.ParseID(id)
		a, err := helper.Sign(second, hp, helper.CmdHello, "", "", time.Now())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		rep := host.Handle(a, "")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": rep.OK, "error": rep.Error})
	})
	// The banner's Stop, pressed at the computer.
	http.HandleFunc("POST /stoplocal", func(w http.ResponseWriter, r *http.Request) {
		if host != nil {
			host.StopLocal()
		}
	})
	http.HandleFunc("POST /desktop", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.desktop = r.URL.Query().Get("d")
		m.mu.Unlock()
	})
	http.HandleFunc("GET /log", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(m.got)
	})
	log.Fatal(http.ListenAndServe("127.0.0.1:8098", nil))
}
