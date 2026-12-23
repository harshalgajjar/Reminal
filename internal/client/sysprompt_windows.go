// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package client

// Finding Windows' blocking prompts from an ordinary (Medium) process.
//
// What is drawing the prompt is found by process: consent.exe for an
// administrator prompt, CredentialUIBroker.exe for a "Windows Security" box or
// a passkey dialog. The process list is open to us whichever desktop the
// prompt is on, so this works on the secure desktop too, where none of its
// windows can be seen. Who asked is the dialog's owner window: a browser
// asking for a passkey hands Windows its own window, so the box is owned by
// that browser's process, and that process has the WebAuthn library loaded.
// Neither consent.exe (started by a service) nor a box raised with no parent
// window has an owner, and then the app is unknown; the process that started
// the broker is DCOM's service host, which says nothing about who asked.
//
// When: a window coming to the foreground and the desktop switching (to the
// secure desktop and back) are heard as they happen and scanned at once; a
// one-second scan catches any prompt that came up with neither.

import (
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	w32ProcGetWindow                 = w32User32.NewProc("GetWindow")
	w32ProcOpenInputDesktop          = w32User32.NewProc("OpenInputDesktop")
	w32ProcGetThreadDesktop          = w32User32.NewProc("GetThreadDesktop")
	w32ProcCloseDesktop              = w32User32.NewProc("CloseDesktop")
	w32ProcGetUserObjectInformationW = w32User32.NewProc("GetUserObjectInformationW")
	w32ProcSetWinEventHook           = w32User32.NewProc("SetWinEventHook")
	w32ProcGetMessageW               = w32User32.NewProc("GetMessageW")
)

const (
	w32GWOwner               = 4      // GetWindow: the owner window
	w32UOIName               = 2      // GetUserObjectInformation: the object's name
	w32DesktopReadObjects    = 0x0001 // DESKTOP_READOBJECTS
	w32EventSystemForeground = 0x0003
	w32EventDesktopSwitch    = 0x0020
	w32WinEventOutOfContext  = 0x0000
	w32WinEventSkipOwnProc   = 0x0002
)

// systemPromptSource is the Windows scan plus the window-event kick.
func systemPromptSource() promptSource {
	return promptSource{scan: w32ScanPrompts, kick: w32PromptKick()}
}

// promptOwner is who a prompt was raised for, read once per prompt: reading a
// process's module list is the one costly step, and the answer does not change.
type promptOwner struct {
	exe      string
	webAuthn bool
}

var (
	w32PromptMu     sync.Mutex
	w32PromptOwners = map[uint32]promptOwner{}
)

// w32ScanPrompts is every blocking prompt up now.
func w32ScanPrompts() []sysPrompt {
	hosts := w32PromptHosts()
	w32PromptMu.Lock()
	defer w32PromptMu.Unlock()
	for pid := range w32PromptOwners {
		if _, alive := hosts[pid]; !alive {
			delete(w32PromptOwners, pid)
		}
	}
	if len(hosts) == 0 {
		return nil // the common case: one process snapshot, nothing more
	}
	shown := map[uint32]uintptr{} // host pid -> its first visible top-level window
	for _, hwnd := range w32TopLevelWindows() {
		var pid uint32
		_, _, _ = w32ProcGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if _, isHost := hosts[pid]; !isHost || shown[pid] != 0 {
			continue
		}
		if r, _, _ := w32ProcIsWindowVisible.Call(hwnd); r != 0 {
			shown[pid] = hwnd
		}
	}
	var out []sysPrompt
	for pid, exe := range hosts {
		h := promptHost{PID: pid, Exe: exe, Window: shown[pid] != 0}
		if !h.Window {
			h.OtherDesktop = w32InputDesktopElsewhere()
		} else {
			o, ok := w32PromptOwners[pid]
			if !ok {
				o = w32OwnerOf(shown[pid])
				w32PromptOwners[pid] = o
			}
			h.OwnerExe, h.OwnerWebAuthn = o.exe, o.webAuthn
		}
		if p, ok := classifyPrompt(h); ok {
			out = append(out, p)
		}
	}
	return out
}

// w32PromptHosts is every running consent.exe and CredentialUIBroker.exe, by
// pid.
func w32PromptHosts() map[uint32]string {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var hosts map[uint32]string
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err := windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		exe := windows.UTF16ToString(pe.ExeFile[:])
		if strings.EqualFold(exe, "consent.exe") || strings.EqualFold(exe, "CredentialUIBroker.exe") {
			if hosts == nil {
				hosts = map[uint32]string{}
			}
			hosts[pe.ProcessID] = exe
		}
	}
	return hosts
}

// w32OwnerOf names the process that owns dialog's owner window, and whether it
// has the WebAuthn library loaded (it asked for a passkey).
func w32OwnerOf(dialog uintptr) promptOwner {
	owner, _, _ := w32ProcGetWindow.Call(dialog, w32GWOwner)
	if owner == 0 {
		return promptOwner{}
	}
	var pid uint32
	_, _, _ = w32ProcGetWindowThreadProcessId.Call(owner, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return promptOwner{}
	}
	return promptOwner{exe: w32ProcessPath(pid), webAuthn: w32HasModule(pid, "webauthn.dll")}
}

// w32HasModule reports whether process pid has module name loaded. Readable for
// the user's own processes, which a browser asking for a passkey is.
func w32HasModule(pid uint32, name string) bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPMODULE|windows.TH32CS_SNAPMODULE32, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)
	var me windows.ModuleEntry32
	me.Size = uint32(unsafe.Sizeof(me))
	for err := windows.Module32First(snap, &me); err == nil; err = windows.Module32Next(snap, &me) {
		if strings.EqualFold(windows.UTF16ToString(me.Module[:]), name) {
			return true
		}
	}
	return false
}

// w32OwnDesktop is the name of the desktop this process draws on and injects
// into ("" when it cannot be read: then no desktop is called another).
var w32OwnDesktop = sync.OnceValue(func() string {
	h, _, _ := w32ProcGetThreadDesktop.Call(uintptr(windows.GetCurrentThreadId()))
	if h == 0 {
		return ""
	}
	return w32DesktopName(h) // a thread's desktop handle is not closed
})

func w32DesktopName(h uintptr) string {
	var buf [256]uint16
	var need uint32
	r, _, _ := w32ProcGetUserObjectInformationW.Call(h, w32UOIName,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), uintptr(unsafe.Pointer(&need)))
	if r == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

// w32InputDesktopElsewhere reports whether input has gone to a desktop other
// than ours: the secure desktop refuses to be opened by us at all.
func w32InputDesktopElsewhere() bool {
	own := w32OwnDesktop()
	if own == "" {
		return false
	}
	h, _, _ := w32ProcOpenInputDesktop.Call(0, 0, w32DesktopReadObjects)
	if h == 0 {
		return true
	}
	defer w32ProcCloseDesktop.Call(h)
	return !strings.EqualFold(w32DesktopName(h), own)
}

// w32PromptKick starts, once per process, a thread that hears foreground and
// desktop switches, and returns the channel it pokes. A burst of events is one
// poke: the channel holds one and the rest are dropped.
var w32PromptKick = sync.OnceValue(func() <-chan struct{} {
	kick := make(chan struct{}, 1)
	go func() {
		// A WinEvent hook calls back on the thread that set it, from that
		// thread's message loop: the goroutine keeps that thread for good.
		runtime.LockOSThread()
		cb := syscall.NewCallback(func(_, _, _, _, _, _, _ uintptr) uintptr {
			select {
			case kick <- struct{}{}:
			default:
			}
			return 0
		})
		hooked := false
		for _, ev := range []uintptr{w32EventSystemForeground, w32EventDesktopSwitch} {
			h, _, _ := w32ProcSetWinEventHook.Call(ev, ev, 0, cb, 0, 0,
				w32WinEventOutOfContext|w32WinEventSkipOwnProc)
			hooked = hooked || h != 0
		}
		if !hooked {
			return // the one-second scan still runs
		}
		var msg struct {
			hwnd    uintptr
			message uint32
			wParam  uintptr
			lParam  uintptr
			time    uint32
			x, y    int32
			private uint32
		}
		for {
			r, _, _ := w32ProcGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			if int32(r) <= 0 {
				return
			}
		}
	}()
	return kick
})
