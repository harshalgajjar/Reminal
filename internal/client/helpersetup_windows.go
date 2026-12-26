// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"reminal/internal/helper"
	"reminal/internal/updater"
)

func helperSystem() (helperDeps, error) {
	return helperDeps{
		lock:      lockMachineWide,
		owners:    machineOwnerArgs,
		fetch:     fetchHelperExe,
		signer:    authenticodeSigner,
		self:      selfExe,
		userSID:   currentUserSID,
		elevate:   runAsAdmin,
		inPlace:   RunHelperElevated,
		writeUser: helper.WriteUserFile,
		findSetup: helper.FindSetupDir,
	}, nil
}

// ProcessElevated: this process runs with an administrator's full token.
func ProcessElevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

// HelperInstalledID is the full-control helper's id this computer records
// (HKLM, written by its install), "" when it is not set up.
func HelperInstalledID() string { return windowsHelperID() }

func selfExe() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p, nil
}

// lockMachineWide: one setup at a time in this process, and on this
// computer (a named mutex every session agent and CLI sees; Windows frees it
// when its holder exits, so a crash never leaves it held).
func lockMachineWide() (func(), bool) {
	unlock, ok := lockInProcess()
	if !ok {
		return nil, false
	}
	name, _ := windows.UTF16PtrFromString(`Global\reminal-helper-setup`)
	h, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		if h != 0 {
			windows.CloseHandle(h)
		}
		unlock()
		return nil, false // ERROR_ALREADY_EXISTS: another setup holds it
	}
	return func() { windows.CloseHandle(h); unlock() }, true
}

// fetchHelperExe is this release's helper (or a test build's, --from), in
// dir.
func fetchHelperExe(ctx context.Context, o HelperSetupOptions, dir string) (string, error) {
	if o.From != "" {
		if strings.HasSuffix(strings.ToLower(o.From), ".tar.gz") {
			return updater.UnpackHelper(o.From, dir)
		}
		src, err := os.Open(o.From)
		if err != nil {
			return "", err
		}
		defer src.Close()
		dst := filepath.Join(dir, updater.HelperExe)
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
		if err != nil {
			return "", err
		}
		_, err = io.Copy(f, src)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return dst, err
	}
	if u := rigHelperArchive(); u != "" {
		b, err := updater.HelperBuildAt(ctx, u)
		if err != nil {
			return "", err
		}
		return updater.FetchHelper(b, dir)
	}
	if !isReleaseBuild(buildVersion) {
		return "", errors.New("this reminal is a test build, with no release to take full control from: give its helper with --from <reminal-helper.exe>")
	}
	b, err := updater.HelperBuild(ctx, "v"+strings.TrimPrefix(buildVersion, "v"), runtime.GOARCH)
	if err != nil {
		return "", err
	}
	return updater.FetchHelper(b, dir)
}

// ---------------------------------------------------------------- elevation

var (
	shell32             = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = shell32.NewProc("ShellExecuteExW")
)

// shellExecuteInfo is SHELLEXECUTEINFOW.
type shellExecuteInfo struct {
	cbSize       uint32
	fMask        uint32
	hwnd         windows.Handle
	verb         *uint16
	file         *uint16
	parameters   *uint16
	directory    *uint16
	show         int32
	instApp      windows.Handle
	idList       uintptr
	class        *uint16
	keyClass     windows.Handle
	hotKey       uint32
	iconOrMonitr windows.Handle
	process      windows.Handle
}

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoAsync        = 0x00000100
	swShowNormal          = 1
)

// runAsAdmin starts this very reminal.exe elevated with args, so the
// administrator prompt names reminal, and waits for it.
func runAsAdmin(ctx context.Context, args []string) error {
	self, err := selfExe()
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(self)
	params, _ := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(self))
	sei := shellExecuteInfo{fMask: seeMaskNoCloseProcess | seeMaskNoAsync, verb: verb, file: file, parameters: params, directory: dir, show: swShowNormal}
	sei.cbSize = uint32(unsafe.Sizeof(sei))
	if r, _, e := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei))); r == 0 {
		if errors.Is(e, windows.ERROR_CANCELLED) {
			return errElevationDeclined
		}
		return fmt.Errorf("could not ask for an administrator: %v", e)
	}
	if sei.process == 0 {
		return errors.New("the elevated step did not start")
	}
	defer windows.CloseHandle(sei.process)
	for {
		ev, err := windows.WaitForSingleObject(sei.process, 500)
		if err != nil {
			return err
		}
		if ev == windows.WAIT_OBJECT_0 {
			break
		}
		if ctx.Err() != nil {
			return fmt.Errorf("gave up waiting for the administrator step: %w", ctx.Err())
		}
	}
	var code uint32
	if err := windows.GetExitCodeProcess(sei.process, &code); err != nil {
		return err
	}
	if code == statusControlCExit {
		return errSetupWindowClosed
	}
	if code != 0 {
		return fmt.Errorf("the administrator step ended with code %d", code)
	}
	return nil
}

// RunHelperElevated is `reminal helper elevated`: the step a setup starts
// elevated. It runs the helper (a download it holds and checks, or the
// installed one) and leaves what happened in the result file, which only
// the person who started it may read (and delete). Both it and the install's
// pairing code go in the step's own setup folder, which it makes here as an
// administrator (helper.SetupDir, named by the nonce it was given), after
// removing the stale ones earlier steps left.
func RunHelperElevated(args []string) error {
	e, err := parseElevatedStep(args)
	if err != nil {
		return err
	}
	helper.CleanSetupDirs()
	dir, err := helper.SetupDir(e.Result)
	if err != nil {
		fmt.Fprintln(os.Stdout, "error:", err)
		return err
	}
	var buf stepOutput
	err = runElevatedStep(e, dir, io.MultiWriter(os.Stdout, &buf))
	if err != nil {
		fmt.Fprintln(os.Stdout, "error:", err)
	}
	if werr := helper.WriteUserFile(filepath.Join(dir, setupResultName), e.SID, resultBytes(buf.String(), err)); werr != nil && err == nil {
		err = werr
	}
	return err
}

func runElevatedStep(e elevatedStep, dir string, out io.Writer) error {
	if keepLog, ok := e.uninstallHere(); ok {
		return helper.Uninstall(keepLog, out)
	}
	exe := e.Exe
	if exe == "" {
		p, err := helper.SystemPaths()
		if err != nil {
			return err
		}
		if _, err := os.Stat(p.Exe()); err != nil {
			return errors.New("full control is not set up on this computer")
		}
		exe = p.Exe()
	} else {
		// Held, shared for reading only, from here until the install has
		// copied it: nobody can change or replace what was checked.
		h, final, err := holdFile(exe)
		if err != nil {
			return fmt.Errorf("cannot hold the downloaded helper: %v", err)
		}
		defer windows.CloseHandle(h)
		self, err := selfExe()
		if err != nil {
			return err
		}
		if err := verifyHelper(authenticodeSigner, self, final, e.Unsigned); err != nil {
			return err
		}
		if err := verifyHelperIdentity(authenticodeSigner, self, final, e.Unsigned); err != nil {
			return err
		}
		exe = final
	}
	var lines lastLines
	cmd := exec.Command(exe, e.childArgs(dir)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = io.MultiWriter(out, &lines)
	cmd.Stderr = cmd.Stdout
	if err := cmd.Run(); err != nil {
		if l := strings.TrimPrefix(lines.last(), "error: "); l != "" {
			return errors.New(l)
		}
		return err
	}
	return nil
}

// holdFile opens path shared for reading only (no writes, no rename, no
// delete while it is open) and gives its real path, with no link in it.
func holdFile(path string) (windows.Handle, string, error) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, "", err
	}
	h, err := windows.CreateFile(p16, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return 0, "", err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil || int(n) >= len(buf) {
		windows.CloseHandle(h)
		return 0, "", fmt.Errorf("its path: %v", err)
	}
	final := windows.UTF16ToString(buf[:n])
	if rest, ok := strings.CutPrefix(final, `\\?\`); ok && len(rest) > 2 && rest[1] == ':' {
		final = rest
	}
	return h, final, nil
}

// stepOutput keeps the first 64 KB an elevated step writes.
type stepOutput struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (c *stepOutput) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := 64<<10 - c.b.Len(); room > 0 {
		c.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func (c *stepOutput) String() string { c.mu.Lock(); defer c.mu.Unlock(); return c.b.String() }

// lastLines keeps the last non-empty line written to it.
type lastLines struct {
	mu   sync.Mutex
	tail string
}

func (l *lastLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tail += string(p)
	if len(l.tail) > 4096 {
		l.tail = l.tail[len(l.tail)-4096:]
	}
	return len(p), nil
}

func (l *lastLines) last() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	ls := strings.Split(strings.TrimSpace(l.tail), "\n")
	return strings.TrimSpace(ls[len(ls)-1])
}

// ---------------------------------------------------------------- Authenticode

var (
	crypt32              = windows.NewLazySystemDLL("crypt32.dll")
	procCryptMsgGetParam = crypt32.NewProc("CryptMsgGetParam")
	procCryptMsgClose    = crypt32.NewProc("CryptMsgClose")
)

const (
	certQueryObjectFile               = 1
	certQueryContentFlagPKCS7SignedEm = 1 << 10
	certQueryFormatFlagBinary         = 1 << 1
	cmsgSignerCertInfoParam           = 7
	encodingX509PKCS7                 = 0x00010001
	certFindSubjectCert               = 11 << 16
	certNameRDNType                   = 2
	certX500NameStr                   = 3
)

// authenticodeSigner is what path's Authenticode signature says:
// WinVerifyTrust's verdict (the policy Windows itself applies), and, when it
// verifies, the signer's subject as an X.500 name.
func authenticodeSigner(path string) (signerInfo, error) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return signerInfo{}, err
	}
	fi := windows.WinTrustFileInfo{FilePath: p16}
	fi.Size = uint32(unsafe.Sizeof(fi))
	td := windows.WinTrustData{
		UIChoice:                        windows.WTD_UI_NONE,
		RevocationChecks:                windows.WTD_REVOKE_NONE,
		UnionChoice:                     windows.WTD_CHOICE_FILE,
		StateAction:                     windows.WTD_STATEACTION_VERIFY,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&fi),
	}
	td.Size = uint32(unsafe.Sizeof(td))
	verr := windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &td)
	td.StateAction = windows.WTD_STATEACTION_CLOSE
	_ = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &td)
	if verr != nil {
		return signerInfo{}, nil // not signed, or not by anyone Windows trusts
	}
	subject, err := signerSubject(p16)
	if err != nil {
		return signerInfo{}, fmt.Errorf("%s: its signer: %v", filepath.Base(path), err)
	}
	return signerInfo{Signed: true, Subject: subject}, nil
}

// signerSubject is the subject of the certificate that signed the file.
func signerSubject(p16 *uint16) (string, error) {
	var enc, ctype, ftype uint32
	var store, msg windows.Handle
	if err := windows.CryptQueryObject(certQueryObjectFile, unsafe.Pointer(p16), certQueryContentFlagPKCS7SignedEm, certQueryFormatFlagBinary, 0, &enc, &ctype, &ftype, &store, &msg, nil); err != nil {
		return "", err
	}
	defer windows.CertCloseStore(store, 0)
	defer procCryptMsgClose.Call(uintptr(msg))
	var size uint32
	if r, _, e := procCryptMsgGetParam.Call(uintptr(msg), cmsgSignerCertInfoParam, 0, 0, uintptr(unsafe.Pointer(&size))); r == 0 {
		return "", e
	}
	info := make([]byte, size)
	if r, _, e := procCryptMsgGetParam.Call(uintptr(msg), cmsgSignerCertInfoParam, 0, uintptr(unsafe.Pointer(&info[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
		return "", e
	}
	cert, err := windows.CertFindCertificateInStore(store, encodingX509PKCS7, 0, certFindSubjectCert, unsafe.Pointer(&info[0]), nil)
	if err != nil {
		return "", err
	}
	defer windows.CertFreeCertificateContext(cert)
	strType := uint32(certX500NameStr)
	n := windows.CertGetNameString(cert, certNameRDNType, 0, unsafe.Pointer(&strType), nil, 0)
	if n <= 1 {
		return "", errors.New("no subject")
	}
	name := make([]uint16, n)
	windows.CertGetNameString(cert, certNameRDNType, 0, unsafe.Pointer(&strType), &name[0], n)
	return windows.UTF16ToString(name), nil
}
