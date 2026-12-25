// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package helper

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
)

// ServiceName is the Windows service, and its event log source.
const ServiceName = "reminal-helper"

func loadKey(p Paths) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(p.Key())
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(raw) != ed25519.PrivateKeySize {
		return nil, errors.New("the helper key is unreadable")
	}
	return ed25519.PrivateKey(raw), nil
}

// RunService is the service's entry, called by the service manager.
func RunService(version string) error {
	return svc.Run(ServiceName, &service{version: version})
}

type service struct{ version string }

// Execute runs the helper. When it cannot serve (no config, no key, a
// failure to start) it exits with a failure code, so the service manager's
// recovery restarts it rather than leaving it running and idle.
func (s *service) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	p, err := SystemPaths()
	if err != nil {
		return true, 1
	}
	// Before the log is opened or anything read: a link in the state folder
	// would have SYSTEM write where it points, a file someone else owns
	// could have been put there by them.
	if err := CheckState(p); err != nil {
		if el, e := eventlog.Open(ServiceName); e == nil {
			_ = el.Error(3, "not started: "+err.Error())
			el.Close()
		}
		return true, 1
	}
	logf := openLog(p)
	host, err := s.host(p, logf)
	if err != nil {
		logf(Entry{Note: "not started: " + err.Error()})
		return true, 1
	}
	// Kept before serving starts: every owner is sent it on connecting.
	host.Notice(EvAvailable)
	stop := make(chan struct{})
	ran := make(chan error, 1)
	go func() { ran <- host.Run(stop) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-ran:
			logf(Entry{Note: "stopped serving: " + errText(err)})
			return true, 2
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				// Kept for every owner, told now to those connected and to
				// the others when they next connect.
				host.Notice(EvHelperStopped)
				close(stop)
				select {
				case <-ran:
				case <-time.After(5 * time.Second):
				}
				return false, 0
			}
		}
	}
}

func (s *service) host(p Paths, logf func(Entry)) (*Host, error) {
	raw, err := trustedRead(p.Config())
	if err != nil || raw == nil {
		return nil, fmt.Errorf("config: %v", err)
	}
	cfg, err := ParseConfig(raw)
	if err != nil {
		return nil, err
	}
	key, err := loadKey(p)
	if err != nil {
		return nil, err
	}
	exec, err := NewExecutor(cfg.SAS)
	if err != nil {
		return nil, err
	}
	var devices []string
	for _, k := range cfg.OwnerKeys() {
		devices = append(devices, ID(k))
	}
	passkeys, err := OpenPasskeys(p.Passkeys())
	if err != nil {
		return nil, err
	}
	// A reinstall with fewer owners: their passkeys go with them.
	if err := passkeys.Keep(devices); err != nil {
		return nil, err
	}
	notices := OpenNotices(p.Notices(), devices)
	if notices.Restarted {
		logf(Entry{Note: "the notice book could not be read and was started again under a new id: owners may have missed notices (see this log)"})
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	banner := newBannerProc(self, logf)
	name, _ := os.Hostname()
	h := &Host{
		Key:        key,
		Gate:       NewGate(key.Public().(ed25519.PublicKey), cfg.OwnerKeys(), time.Now()),
		Exec:       exec,
		Notices:    notices,
		Passkeys:   passkeys,
		Pairs:      OpenPairBook(p.Pairing()),
		RP:         cfg.Site(),
		Relay:      cfg.Relay,
		Version:    s.version,
		Hostname:   name,
		SAS:        cfg.SAS,
		Log:        logf,
		Banner:     banner,
		Labels:     cfg.DeviceLabels(),
		SaveOwners: func(left []ed25519.PublicKey) error { return SaveOwners(p.Config(), left) },
	}
	banner.onStop = h.StopLocal
	go banner.watch()
	return h, nil
}

// openLog writes each entry to helper.log in the state folder (turned over
// at maxLogBytes), and notes and refusals to the Application event log too.
func openLog(p Paths) func(Entry) {
	var mu sync.Mutex
	el, _ := eventlog.Open(ServiceName)
	return func(e Entry) {
		if e.Time.IsZero() {
			e.Time = time.Now()
		}
		line := e.String()
		mu.Lock()
		defer mu.Unlock()
		_ = appendLog(p.Log(), line, maxLogBytes)
		if el == nil {
			return
		}
		switch {
		case e.Note != "":
			_ = el.Info(1, line)
		case e.Err != nil:
			_ = el.Warning(2, line)
		}
	}
}

// IsService says whether this process was started by the service manager.
func IsService() bool {
	ok, err := svc.IsWindowsService()
	return err == nil && ok
}

// elevated says whether this process runs with administrator rights.
func elevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}
