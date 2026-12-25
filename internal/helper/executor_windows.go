// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package helper

// The service's side of the session worker. The worker is this same
// program, run as SYSTEM in the console session on WinSta0\Winlogon: the
// service's own token, duplicated and moved to that session, the way
// remote-control services reach the secure desktop. It is (re)started when
// it has ended or the console session has changed, and its only link to the
// service is a pair of anonymous pipes whose worker ends are the only
// handles it inherits.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

const tokenSessionID = 12 // TOKEN_INFORMATION_CLASS TokenSessionId

// workerWait bounds one request to the worker.
const workerWait = 10 * time.Second

type winExec struct {
	exe string // the helper's own path, in the admin-only program folder
	sas bool   // install set the policy that lets this service send Ctrl+Alt+Del

	mu      sync.Mutex
	proc    windows.Handle
	session uint32
	in      *os.File
	lines   chan []byte
}

// NewExecutor is the machine side the service gives its Host.
func NewExecutor(sas bool) (Executor, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if err := enablePrivileges("SeTcbPrivilege", "SeAssignPrimaryTokenPrivilege", "SeIncreaseQuotaPrivilege"); err != nil {
		return nil, err
	}
	return &winExec{exe: exe, sas: sas}, nil
}

func (e *winExec) Do(r Request) (Result, error) {
	session := windows.WTSGetActiveConsoleSessionId()
	if r.Command == CmdSAS {
		res := Result{Session: session}
		if !e.sas {
			return res, errors.New("Ctrl+Alt+Del was turned off at setup")
		}
		// SendSAS says nothing when it does nothing, and it does nothing
		// unless the policy lets services send it: read the policy now (it
		// may have been changed since install) rather than claim success.
		if v, err := readSAS(); err != nil || v == nil || (*v != 1 && *v != 3) {
			return res, errors.New("Ctrl+Alt+Del is not allowed by this computer's policy (SoftwareSASGeneration)")
		}
		if err := procSendSAS.Find(); err != nil {
			return res, err
		}
		_, _, _ = procSendSAS.Call(0) // FALSE: as a service
		return res, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ensure(session); err != nil {
		return Result{Session: session}, err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return Result{}, err
	}
	if _, err := e.in.Write(append(b, '\n')); err != nil {
		e.stop()
		return Result{Session: session}, fmt.Errorf("worker: %v", err)
	}
	select {
	case line, ok := <-e.lines:
		if !ok {
			e.stop()
			return Result{Session: session}, errors.New("worker ended")
		}
		var rep workerReply
		if err := json.Unmarshal(line, &rep); err != nil {
			e.stop()
			return Result{Session: session}, errors.New("worker answered garbage")
		}
		if r.Command == CmdHello {
			rep.SignedIn = signedIn(session)
		}
		if rep.Error != "" {
			return rep.Result, errors.New(rep.Error)
		}
		return rep.Result, nil
	case <-time.After(workerWait):
		e.stop()
		return Result{Session: session}, errors.New("worker did not answer")
	}
}

// ensure has a live worker in session; called with e.mu held.
func (e *winExec) ensure(session uint32) error {
	if session == 0xFFFFFFFF {
		return errors.New("no console session")
	}
	if e.proc != 0 {
		if ev, _ := windows.WaitForSingleObject(e.proc, 0); ev == uint32(windows.WAIT_TIMEOUT) && e.session == session {
			return nil
		}
		e.stop()
	}
	return e.start(session)
}

// stop ends the worker; called with e.mu held.
func (e *winExec) stop() {
	if e.proc != 0 {
		_ = windows.TerminateProcess(e.proc, 1)
		_ = windows.CloseHandle(e.proc)
		e.proc = 0
	}
	if e.in != nil {
		_ = e.in.Close()
		e.in = nil
	}
}

// start starts the worker in session, the way the banner is started
// (startInSession, banner_windows.go).
func (e *winExec) start(session uint32) error {
	proc, in, out, err := startInSession(e.exe, "worker", session, false)
	if err != nil {
		return err
	}
	e.proc, e.session, e.in = proc, session, in
	lines := make(chan []byte, 1)
	e.lines = lines
	go func() {
		defer out.Close()
		defer close(lines)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 2<<20), 2<<20)
		for sc.Scan() {
			lines <- append([]byte(nil), sc.Bytes()...)
		}
	}()
	return nil
}

// signedIn says whether someone is signed in to session: only then does it
// have a user token. The token is closed at once; nothing runs with it.
func signedIn(session uint32) bool {
	var t windows.Token
	if err := windows.WTSQueryUserToken(session, &t); err != nil {
		return false
	}
	t.Close()
	return true
}

func enablePrivileges(names ...string) error {
	var t windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &t); err != nil {
		return err
	}
	defer t.Close()
	for _, n := range names {
		var luid windows.LUID
		p, _ := windows.UTF16PtrFromString(n)
		if err := windows.LookupPrivilegeValue(nil, p, &luid); err != nil {
			return err
		}
		tp := windows.Tokenprivileges{PrivilegeCount: 1}
		tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
		if err := windows.AdjustTokenPrivileges(t, false, &tp, 0, nil, nil); err != nil {
			return fmt.Errorf("%s: %v", n, err)
		}
	}
	return nil
}
