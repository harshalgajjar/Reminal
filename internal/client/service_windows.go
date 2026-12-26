// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package client

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"reminal/internal/proc"
)

// Windows background host: a per-user Run-key entry that launches
// `reminal daemon` at logon. Windows has no per-user service manager in the
// launchd/systemd sense (real Services need admin and run in session 0, cut off
// from the user's profile and keys), so the HKCU Run key is the idiomatic
// "start this for me at login" mechanism. It has no keep-alive, and it only
// fires at the NEXT logon — so install also starts the daemon immediately,
// detached, and liveness is tracked through the daemon's own pid file.
//
// Explorer (Win10 1703+) also gates Run-key apps through StartupApproved\Run.
// Writing only the Run value leaves reminal invisible to Task Manager → Startup
// and skipped at logon — which is why a reboot left this machine offline until
// `reminal new` spawned the daemon itself. install writes both.
//
// The sudo/target-user dance the other platforms do doesn't apply here: there's
// no SUDO_USER model on Windows and HKCU is by definition the current user's
// hive, so u is accepted for signature parity but the registry write always
// lands on whoever is running us.

const (
	runKeyPath   = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName = "reminal-daemon"
	// startupApprovedPath is Explorer's enable/disable list for HKCU Run values.
	// Same value name as the Run key. Missing = Explorer often skips the launch.
	startupApprovedPath = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
)

// filetimeEpochOffset is 100-ns ticks between 1601-01-01 and the Unix epoch.
const filetimeEpochOffset = 116444736000000000

// startupApprovedEnabled is the 12-byte REG_BINARY Explorer treats as "enabled":
// 02 00 00 00 + FILETIME of when we approved it. 03 00 00 00… is user-disabled.
func startupApprovedEnabled() []byte {
	b := make([]byte, 12)
	b[0] = 0x02
	ft := uint64(time.Now().UTC().UnixNano()/100 + filetimeEpochOffset)
	binary.LittleEndian.PutUint64(b[4:], ft)
	return b
}

func approveLogonStartup() error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, startupApprovedPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetBinaryValue(runValueName, startupApprovedEnabled())
}

func revokeLogonStartup() {
	k, err := registry.OpenKey(registry.CURRENT_USER, startupApprovedPath, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	_ = k.DeleteValue(runValueName)
}

// installService writes the Run-key entry (and Explorer's StartupApproved
// enable-bit) and starts the daemon now (the key alone would only take effect
// at next logon). Idempotent: re-writing the values is harmless and an
// already-live daemon (per its pid file) isn't double-spawned.
func installService(exe string, u *user.User) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	// Quote the path: Run-key values are parsed like command lines, and an
	// unquoted `C:\Program Files\…` splits at the space.
	if err := k.SetStringValue(runValueName, `"`+exe+`" daemon`); err != nil {
		return err
	}
	if err := approveLogonStartup(); err != nil {
		return err
	}

	if pid, ok := daemonPID(); ok && proc.Alive(pid) {
		return nil // already running; the Run key covers future logons
	}
	// A failure leaves the Run key in place: it starts the service at the next
	// logon, so the service is installed, not started (ServiceStartError).
	return daemonStartNow.start(exe)
}

// daemonStartNow starts the daemon as the signed-in user: the plain way, or,
// from an administrator terminal, with the user's non-elevated token.
var daemonStartNow = daemonStarter{
	elevated:   ProcessElevated,
	plain:      spawnDetachedDaemon,
	asSignedIn: spawnDetachedDaemonUnelevated,
}

// uninstallService deletes the Run-key entry (missing = already uninstalled)
// and best-effort stops the running daemon via its pid file.
func uninstallService(u *user.User) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err == nil {
		derr := k.DeleteValue(runValueName)
		k.Close()
		if derr != nil && !errors.Is(derr, registry.ErrNotExist) {
			return derr
		}
	} else if !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	revokeLogonStartup()

	// No service manager to stop it for us: kill the pid the daemon recorded.
	if pid, ok := daemonPID(); ok {
		_ = proc.Kill(pid)
	}
	if p, err := daemonPIDPath(); err == nil {
		_ = os.Remove(p)
	}
	return nil
}

// serviceInstalled reports whether the Run-key entry exists.
func serviceInstalled(u *user.User) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runValueName)
	return err == nil
}

// autoInstallDaemon gates EnsureDaemonInstalled on Windows: install the always-on
// presence + stats daemon for any real release, independent of ownership, so a
// machine reports its vitals from boot. Only an un-stamped "dev" build is held
// back, so development never writes a stray Run-key entry.
func autoInstallDaemon(version string) bool { return isReleaseBuild(version) }

// restartService kills the pid-file daemon (best-effort) and spawns a fresh one
// so it re-execs a newly-installed binary. The Run key has no keep-alive, so
// unlike launchd/systemd we must do the respawn ourselves. The exe comes from
// the installed Run-key value — that's the path a logon would launch — falling
// back to the current binary if the value doesn't parse. No-op (nil) when the
// service isn't installed.
func restartService(u *user.User) error {
	if !serviceInstalled(u) {
		return nil
	}
	exe := runKeyExe()
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	if pid, ok := daemonPID(); ok {
		_ = proc.Kill(pid)
	}
	// Heal machines that got the Run key from an older reminal but never
	// an Explorer approval — otherwise the next logon skips the daemon again.
	_ = approveLogonStartup()
	return daemonStartNow.launch(exe)
}

// spawnDetachedDaemon starts `exe daemon` fully detached: no console window, its
// own process group (console Ctrl+C never reaches it), stdio on NUL, and the
// handle released so we never hold a reference to it. The daemon writes its own
// pid file once up — we don't record anything here.
func spawnDetachedDaemon(exe string) error {
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer devnull.Close()

	args := daemonArgs(exe)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, devnull, devnull
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: daemonCreationFlags,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// daemonArgs is the daemon's command line: the binary, then `daemon`.
func daemonArgs(exe string) []string { return []string{exe, "daemon"} }

// daemonCreationFlags detach the daemon: detachedProcess (see
// spawnutil_windows.go) severs the console, and the new process group keeps a
// console Ctrl+C from ever reaching it.
const daemonCreationFlags = syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess

// procCreateProcessWithTokenW starts a process with a given primary token. It
// is not in golang.org/x/sys/windows.
var procCreateProcessWithTokenW = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateProcessWithTokenW")

// spawnDetachedDaemonUnelevated starts `exe daemon` like spawnDetachedDaemon
// (same command line, detached, hidden), but with the signed-in user's
// ordinary token instead of ours. Used when we run elevated: the token comes
// from the desktop shell (Explorer), which runs non-elevated. Any failure is
// returned as is; the caller never retries with our own elevated token.
func spawnDetachedDaemonUnelevated(exe string) error {
	tok, err := shellUserToken()
	if err != nil {
		return err
	}
	defer tok.Close()

	// The user's own environment, not this administrator terminal's.
	var env *uint16
	if err := windows.CreateEnvironmentBlock(&env, tok, false); err != nil {
		return fmt.Errorf("read the user's environment: %w", err)
	}
	defer windows.DestroyEnvironmentBlock(env)

	cmdLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(daemonArgs(exe)))
	if err != nil {
		return err
	}
	appName, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	desktop, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return err
	}
	si := windows.StartupInfo{
		Desktop:    desktop,
		Flags:      windows.STARTF_USESHOWWINDOW,
		ShowWindow: windows.SW_HIDE,
	}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	r, _, e := procCreateProcessWithTokenW.Call(
		uintptr(tok),
		0, // no logon flags: the profile is already loaded, the user is signed in
		uintptr(unsafe.Pointer(appName)),
		uintptr(unsafe.Pointer(cmdLine)),
		// CREATE_NO_WINDOW, not detachedProcess: this call turns
		// CREATE_NEW_CONSOLE on by itself, which detachedProcess conflicts with.
		uintptr(syscall.CREATE_NEW_PROCESS_GROUP|windows.CREATE_NO_WINDOW|windows.CREATE_UNICODE_ENVIRONMENT),
		uintptr(unsafe.Pointer(env)),
		0, // our current directory, as spawnDetachedDaemon does
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	if r == 0 {
		return fmt.Errorf("start as the signed-in user: %w", e)
	}
	// Release the handles, as spawnDetachedDaemon releases its process.
	windows.CloseHandle(pi.Thread)
	windows.CloseHandle(pi.Process)
	return nil
}

// shellUserToken is a primary token of the signed-in user who owns the desktop
// shell, taken from Explorer's process. It is an error when there is no shell
// (a service or remote console session) or when the shell itself runs
// elevated (UAC off), since the daemon would then be elevated anyway.
func shellUserToken() (windows.Token, error) {
	hwnd := windows.GetShellWindow()
	if hwnd == 0 {
		return 0, errors.New("no desktop shell is running for this user")
	}
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err != nil {
		return 0, fmt.Errorf("find the desktop shell's process: %w", err)
	}
	if pid == 0 {
		return 0, errors.New("find the desktop shell's process: no process id")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, fmt.Errorf("open the desktop shell's process: %w", err)
	}
	defer windows.CloseHandle(h)
	var shellTok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &shellTok); err != nil {
		return 0, fmt.Errorf("open the desktop shell's token: %w", err)
	}
	defer shellTok.Close()
	if shellTok.IsElevated() {
		return 0, errors.New("the desktop shell runs as administrator too")
	}
	var tok windows.Token
	const access = windows.TOKEN_QUERY | windows.TOKEN_DUPLICATE | windows.TOKEN_ASSIGN_PRIMARY |
		windows.TOKEN_IMPERSONATE | windows.TOKEN_ADJUST_DEFAULT | windows.TOKEN_ADJUST_SESSIONID
	if err := windows.DuplicateTokenEx(shellTok, access, nil, windows.SecurityImpersonation, windows.TokenPrimary, &tok); err != nil {
		return 0, fmt.Errorf("copy the desktop shell's token: %w", err)
	}
	return tok, nil
}

// daemonPID reads the recorded daemon pid. (0, false) when the file is missing
// or malformed — callers then treat the daemon as not running.
func daemonPID() (int, bool) {
	p, err := daemonPIDPath()
	if err != nil {
		return 0, false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

// runKeyExe extracts the executable path from the installed Run-key value —
// `"C:\path\reminal.exe" daemon` — or "" if the value is missing or doesn't
// look like our quoted form.
func runKeyExe() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	val, _, err := k.GetStringValue(runValueName)
	if err != nil || !strings.HasPrefix(val, `"`) {
		return ""
	}
	if end := strings.Index(val[1:], `"`); end >= 0 {
		return val[1 : 1+end]
	}
	return ""
}
