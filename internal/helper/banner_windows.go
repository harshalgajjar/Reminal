// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package helper

// The banner on the Windows screen. The service starts `reminal-helper
// banner` as SYSTEM in the console session, the way it starts the worker,
// while a control session is on. That process puts one always-on-top strip
// on the user's desktop (Default) and one on the secure desktop (Winlogon:
// sign-in, lock and administrator prompts), so whichever has input shows
// it. It reads its words, one JSON string a line, from an anonymous pipe
// on its standard input and ends when that pipe closes; its Stop button
// writes "stop" on standard output, which the service takes as the person
// at the computer ending the session. It never takes focus, so it does not
// get in the way of typing, and it has no close: only the session ending
// takes it down. If it is ended while the session is on, the service
// starts it again.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// bannerProc is the service's side: the Banner the Host is given.
type bannerProc struct {
	exe    string
	log    func(Entry)
	onStop func() // Host.StopLocal

	mu      sync.Mutex
	want    string // what it should say; "" = down
	proc    windows.Handle
	session uint32
	in      *os.File
	gen     int  // which process a "stop" came from
	failing bool // the last start failed (logged once)
}

func newBannerProc(exe string, log func(Entry)) *bannerProc {
	return &bannerProc{exe: exe, log: log}
}

func (b *bannerProc) Show(text string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	changed := text != b.want
	b.want = text
	started, err := b.ensure()
	b.report(err)
	if err == nil && changed && !started {
		b.say()
	}
}

// note logs a line of the banner's own.
func (b *bannerProc) note(text string) { b.log(Entry{Note: text}) }

// report logs a failure to start the banner once, not on every act; b.mu
// held.
func (b *bannerProc) report(err error) {
	if err != nil && !b.failing {
		b.note("banner could not be shown: " + err.Error())
	}
	b.failing = err != nil
}

func (b *bannerProc) Hide() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.want = ""
	b.stop()
}

// watch starts the banner again when it has ended, or the console session
// has changed, while it should be up.
func (b *bannerProc) watch() {
	for range time.Tick(2 * time.Second) {
		b.mu.Lock()
		if b.want != "" {
			wasUp := b.proc != 0
			started, err := b.ensure()
			if started && wasUp {
				b.note("banner ended during a control session, or the console session changed: shown again")
			}
			b.report(err)
		}
		b.mu.Unlock()
	}
}

// alive: the banner runs in session; b.mu held.
func (b *bannerProc) alive(session uint32) bool {
	if b.proc == 0 || b.session != session {
		return false
	}
	ev, _ := windows.WaitForSingleObject(b.proc, 0)
	return ev == uint32(windows.WAIT_TIMEOUT)
}

// ensure has the banner up in the console session, saying b.want, and says
// whether it had to start it; b.mu held.
func (b *bannerProc) ensure() (bool, error) {
	session := windows.WTSGetActiveConsoleSessionId()
	if b.alive(session) {
		return false, nil
	}
	b.stop()
	if session == 0xFFFFFFFF {
		return false, fmt.Errorf("no console session")
	}
	proc, in, out, err := startInSession(b.exe, "banner", session, true)
	if err != nil {
		return false, err
	}
	b.gen++
	b.proc, b.session, b.in = proc, session, in
	gen := b.gen
	go func() {
		defer out.Close()
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			if sc.Text() != "stop" {
				continue
			}
			b.mu.Lock()
			current := gen == b.gen && b.want != ""
			b.mu.Unlock()
			if current && b.onStop != nil {
				b.onStop()
			}
		}
	}()
	b.say()
	return true, nil
}

// say writes b.want to the banner; b.mu held.
func (b *bannerProc) say() {
	if b.in == nil {
		return
	}
	line, _ := json.Marshal(b.want)
	if _, err := b.in.Write(append(line, '\n')); err != nil {
		b.stop()
	}
}

// stop takes the banner down; b.mu held.
func (b *bannerProc) stop() {
	if b.in != nil {
		_ = b.in.Close() // the banner ends when its input closes
		b.in = nil
	}
	if b.proc != 0 {
		_ = windows.TerminateProcess(b.proc, 0) // and at once, whatever it is doing
		_ = windows.CloseHandle(b.proc)
		b.proc = 0
	}
}

var procCreateRestrictedToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")

// disableMaxPrivilege is CreateRestrictedToken's DISABLE_MAX_PRIVILEGE:
// every privilege but SeChangeNotify removed.
const disableMaxPrivilege = 0x1

// restrict is tok with every privilege removed (same user, same session).
func restrict(tok windows.Token) (windows.Token, error) {
	var out windows.Token
	r, _, err := procCreateRestrictedToken.Call(uintptr(tok), disableMaxPrivilege, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&out)))
	if r == 0 {
		return 0, fmt.Errorf("restricted token: %v", err)
	}
	return out, nil
}

// startInSession starts this program with verb as SYSTEM in session, on
// WinSta0\Winlogon, its standard input and output anonymous pipes whose
// far ends are the only handles it inherits. It returns the process and
// the service's ends of the pipes. With noPrivileges (the banner) its
// token has every privilege removed. That is not least privilege: the
// token keeps SYSTEM's identity and groups (it could still write what
// SYSTEM can, the state folder among them), as drawing on the Winlogon
// desktop needs SYSTEM. What the banner can be made to do is its window
// procedure, which acts on nothing but a click on Stop, and its pipe.
func startInSession(exe, verb string, session uint32, noPrivileges bool) (windows.Handle, *os.File, *os.File, error) {
	var self windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &self); err != nil {
		return 0, nil, nil, fmt.Errorf("own token: %v", err)
	}
	defer self.Close()
	var tok windows.Token
	if err := windows.DuplicateTokenEx(self, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &tok); err != nil {
		return 0, nil, nil, fmt.Errorf("duplicate token: %v", err)
	}
	defer tok.Close()
	s := session
	if err := windows.SetTokenInformation(tok, tokenSessionID, (*byte)(unsafe.Pointer(&s)), 4); err != nil {
		return 0, nil, nil, fmt.Errorf("token session: %v", err)
	}
	if noPrivileges {
		r, err := restrict(tok)
		if err != nil {
			return 0, nil, nil, err
		}
		defer r.Close()
		tok = r
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, sa, 0); err != nil {
		return 0, nil, nil, err
	}
	if err := windows.CreatePipe(&outR, &outW, sa, 0); err != nil {
		windows.CloseHandle(inR)
		windows.CloseHandle(inW)
		return 0, nil, nil, err
	}
	_ = windows.SetHandleInformation(inW, windows.HANDLE_FLAG_INHERIT, 0)
	_ = windows.SetHandleInformation(outR, windows.HANDLE_FLAG_INHERIT, 0)
	defer windows.CloseHandle(inR)
	defer windows.CloseHandle(outW)
	fail := func(err error) (windows.Handle, *os.File, *os.File, error) {
		windows.CloseHandle(inW)
		windows.CloseHandle(outR)
		return 0, nil, nil, err
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return fail(err)
	}
	defer attrs.Delete()
	handles := []windows.Handle{inR, outW}
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0])); err != nil {
		return fail(err)
	}
	desk, _ := windows.UTF16PtrFromString(`WinSta0\Winlogon`)
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = desk
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = inR, outW, outW
	app, _ := windows.UTF16PtrFromString(exe)
	cmd, _ := windows.UTF16PtrFromString(windows.EscapeArg(exe) + " " + verb)
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(tok, app, cmd, nil, nil, true,
		windows.CREATE_NO_WINDOW|windows.EXTENDED_STARTUPINFO_PRESENT, nil, dir, &si.StartupInfo, &pi); err != nil {
		return fail(fmt.Errorf("start %s: %v", verb, err))
	}
	_ = windows.CloseHandle(pi.Thread)
	return pi.Process, os.NewFile(uintptr(inW), verb+"-in"), os.NewFile(uintptr(outR), verb+"-out"), nil
}

// The banner process.

var (
	procOpenDesktopW     = user32.NewProc("OpenDesktopW")
	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procShowWindow       = user32.NewProc("ShowWindow")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procSetTimer         = user32.NewProc("SetTimer")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procBeginPaint       = user32.NewProc("BeginPaint")
	procEndPaint         = user32.NewProc("EndPaint")
	procFillRect         = user32.NewProc("FillRect")
	procFrameRect        = user32.NewProc("FrameRect")
	procDrawTextW        = user32.NewProc("DrawTextW")
	procInvalidateRect   = user32.NewProc("InvalidateRect")
	procLoadCursorW      = user32.NewProc("LoadCursorW")

	procCreateSolidBrush = gdi32.NewProc("CreateSolidBrush")
	procCreateFontW      = gdi32.NewProc("CreateFontW")
	procSetBkMode        = gdi32.NewProc("SetBkMode")
	procSetTextColor     = gdi32.NewProc("SetTextColor")
)

const (
	wsPopup         = 0x80000000
	wsExTopmost     = 0x00000008
	wsExToolWindow  = 0x00000080
	wsExNoActivate  = 0x08000000
	swShowNoActive  = 4
	swpNoActivate   = 0x0010
	swpShowWindow   = 0x0040
	hwndTopmost     = ^uintptr(0) // (HWND)-1
	wmPaint         = 0x000F
	wmClose         = 0x0010
	wmTimer         = 0x0113
	wmLButtonUp     = 0x0202
	wmMouseActivate = 0x0021
	maNoActivate    = 3
	smCXScreen      = 0
	idcArrow        = 32512
	dtCenter        = 0x0001
	dtVCenter       = 0x0004
	dtSingleLine    = 0x0020
	dtNoPrefix      = 0x0800
	dtEndEllipsis   = 0x8000
	bkTransparent   = 1

	// Sizes in 96-dpi pixels (the process is not DPI aware, so Windows
	// scales it), colours as 0x00BBGGRR.
	bannerMaxWidth = 760
	bannerHeight   = 40
	bannerButton   = 76
	bannerPad      = 6
	bannerBack     = 0x0000B0FF // amber
	bannerInk      = 0x00201A14 // near black
	bannerButtonBg = 0x00FFFFFF
)

type rect struct{ Left, Top, Right, Bottom int32 }

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	X, Y    int32
	Private uint32
}

type paintStruct struct {
	Hdc       uintptr
	Erase     int32
	Paint     rect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

// bannerWords is what the banner says now; bannerOut guards its one
// line out.
var (
	bannerWords atomic.Value // string
	bannerOut   sync.Mutex
	bannerClass *uint16
	bannerFont  uintptr
)

// RunBanner is `reminal-helper banner`: draw until standard input closes.
func RunBanner() error {
	bannerWords.Store("")
	in := bufio.NewScanner(os.Stdin)
	if !in.Scan() {
		return in.Err()
	}
	setWords(in.Bytes())
	if err := registerBanner(); err != nil {
		return err
	}
	for _, desk := range []string{"Default", "Winlogon"} {
		go bannerOn(desk)
	}
	for in.Scan() {
		setWords(in.Bytes())
	}
	os.Exit(0) // the service closed the pipe: the session is over
	return nil
}

func setWords(line []byte) {
	var s string
	if json.Unmarshal(line, &s) == nil {
		bannerWords.Store(s)
	}
}

func registerBanner() error {
	var inst windows.Handle
	if err := windows.GetModuleHandleEx(0, nil, &inst); err != nil {
		return err
	}
	bannerClass, _ = windows.UTF16PtrFromString("reminal-helper-banner")
	cur, _, _ := procLoadCursorW.Call(0, idcArrow)
	wc := wndClassEx{WndProc: windows.NewCallback(bannerProcFn), Instance: inst, Cursor: windows.Handle(cur), ClassName: bannerClass}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if a, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); a == 0 {
		return fmt.Errorf("register the banner: %v", err)
	}
	face, _ := windows.UTF16PtrFromString("Segoe UI")
	bannerFont, _, _ = procCreateFontW.Call(^uintptr(15), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	return nil
}

// bannerOn draws the banner on one desktop, on a thread of its own that
// is moved there before it owns a window.
func bannerOn(desk string) {
	runtime.LockOSThread() // never unlocked: the thread lives as long as the banner
	name, _ := windows.UTF16PtrFromString(desk)
	d, _, _ := procOpenDesktopW.Call(uintptr(unsafe.Pointer(name)), 0, 0, genericAll)
	if d == 0 {
		return
	}
	if ok, _, _ := procSetThreadDesktop.Call(d); ok == 0 {
		return
	}
	var inst windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &inst)
	x, w := bannerPlace()
	hwnd, _, _ := procCreateWindowExW.Call(wsExTopmost|wsExToolWindow|wsExNoActivate,
		uintptr(unsafe.Pointer(bannerClass)), uintptr(unsafe.Pointer(bannerClass)), wsPopup,
		uintptr(x), 0, uintptr(w), bannerHeight, 0, 0, uintptr(inst), 0)
	if hwnd == 0 {
		return
	}
	procShowWindow.Call(hwnd, swShowNoActive)
	procSetTimer.Call(hwnd, 1, 500, 0)
	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// bannerPlace is the banner's left edge and width: top centre of the
// primary screen.
func bannerPlace() (x, w int) {
	sw := metric(smCXScreen)
	w = min(bannerMaxWidth, max(200, sw-2*bannerPad))
	return max(0, (sw-w)/2), w
}

// buttonRect is the Stop button's place in a banner w wide.
func buttonRect(w int) rect {
	return rect{int32(w - bannerPad - bannerButton), bannerPad, int32(w - bannerPad), bannerHeight - bannerPad}
}

var bannerDrawn sync.Map // hwnd -> the words it last drew

func bannerProcFn(hwnd, m, wp, lp uintptr) uintptr {
	switch uint32(m) {
	case wmTimer:
		// Back on top, and in place, twice a second, whatever else has
		// asked to be topmost since.
		x, w := bannerPlace()
		procSetWindowPos.Call(hwnd, hwndTopmost, uintptr(x), 0, uintptr(w), bannerHeight, swpNoActivate|swpShowWindow)
		if old, _ := bannerDrawn.Load(hwnd); old != bannerWords.Load() {
			procInvalidateRect.Call(hwnd, 0, 1)
		}
		return 0
	case wmPaint:
		paintBanner(hwnd)
		return 0
	case wmMouseActivate:
		return maNoActivate
	case wmLButtonUp:
		x, y := int32(int16(lp&0xFFFF)), int32(int16((lp>>16)&0xFFFF))
		_, w := bannerPlace()
		if b := buttonRect(w); x >= b.Left && x < b.Right && y >= b.Top && y < b.Bottom {
			bannerOut.Lock()
			fmt.Fprintln(os.Stdout, "stop")
			bannerOut.Unlock()
			os.Exit(0) // gone at once; the service ends the session
		}
		return 0
	case wmClose:
		return 0 // it has no close
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, m, wp, lp)
	return r
}

func paintBanner(hwnd uintptr) {
	var ps paintStruct
	dc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if dc == 0 {
		return
	}
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	words, _ := bannerWords.Load().(string)
	bannerDrawn.Store(hwnd, words)
	_, w := bannerPlace()
	back, _, _ := procCreateSolidBrush.Call(bannerBack)
	defer procDeleteObject.Call(back)
	whole := rect{0, 0, int32(w), bannerHeight}
	procFillRect.Call(dc, uintptr(unsafe.Pointer(&whole)), back)
	if bannerFont != 0 {
		old, _, _ := procSelectObject.Call(dc, bannerFont)
		defer procSelectObject.Call(dc, old)
	}
	procSetBkMode.Call(dc, bkTransparent)
	procSetTextColor.Call(dc, bannerInk)
	b := buttonRect(w)
	text := rect{12, 0, b.Left - 8, bannerHeight}
	t16, _ := windows.UTF16FromString(words)
	procDrawTextW.Call(dc, uintptr(unsafe.Pointer(&t16[0])), ^uintptr(0), uintptr(unsafe.Pointer(&text)), dtSingleLine|dtVCenter|dtNoPrefix|dtEndEllipsis)
	bg, _, _ := procCreateSolidBrush.Call(bannerButtonBg)
	defer procDeleteObject.Call(bg)
	ink, _, _ := procCreateSolidBrush.Call(bannerInk)
	defer procDeleteObject.Call(ink)
	procFillRect.Call(dc, uintptr(unsafe.Pointer(&b)), bg)
	procFrameRect.Call(dc, uintptr(unsafe.Pointer(&b)), ink)
	s16, _ := windows.UTF16FromString(BannerStop)
	procDrawTextW.Call(dc, uintptr(unsafe.Pointer(&s16[0])), ^uintptr(0), uintptr(unsafe.Pointer(&b)), dtSingleLine|dtVCenter|dtCenter|dtNoPrefix)
}
