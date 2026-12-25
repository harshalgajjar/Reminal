// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package helper

// The session worker: the service starts it (executor_windows.go) as
// SYSTEM in the console session, on WinSta0\Winlogon. It reads requests the
// gate has already taken, one JSON line at a time, from the anonymous pipe
// on its standard input, and answers on standard output. Nothing else can
// write to that pipe: it has no name, and only the service holds its other
// end. Run by anyone else it only has that person's own rights.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"runtime"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// workerReply is one answer on the pipe.
type workerReply struct {
	Result
	Error string `json:"error,omitempty"`
}

// RunWorker serves requests until its standard input closes.
func RunWorker() error {
	// Physical pixels: frames and pointer positions in the same units on
	// every monitor scale. (-4 = per-monitor aware, v2.)
	if procSetProcessDpiAwarenessCtx.Find() == nil {
		_, _, _ = procSetProcessDpiAwarenessCtx.Call(^uintptr(3))
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64<<10), 64<<10)
	out := json.NewEncoder(os.Stdout)
	session := currentSession()
	for in.Scan() {
		var r Request
		rep := workerReply{}
		if err := json.Unmarshal(in.Bytes(), &r); err != nil {
			rep.Error = "unreadable request"
		} else if res, err := onInputDesktop(r); err != nil {
			rep.Result, rep.Error = res, err.Error()
		} else {
			rep.Result = res
		}
		rep.Session = session
		if err := out.Encode(rep); err != nil {
			return err
		}
	}
	return in.Err()
}

func currentSession() uint32 {
	var s uint32
	_ = windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &s)
	return s
}

// onInputDesktop does one request on whichever desktop has input now
// (Default, Winlogon for a secure prompt or the sign-in screen, the screen
// saver), on a fresh OS thread that owns no window, so SetThreadDesktop can
// move it there. The thread is never reused: a goroutine that exits locked
// takes its thread with it.
func onInputDesktop(r Request) (Result, error) {
	type answer struct {
		res Result
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		runtime.LockOSThread() // never unlocked: the thread ends with this goroutine
		var a answer
		a.res, a.err = func() (Result, error) {
			desk, _, err := procOpenInputDesktop.Call(0, 0, genericAll)
			if desk == 0 {
				return Result{}, fmt.Errorf("cannot open the input desktop: %v", err)
			}
			defer procCloseDesktop.Call(desk)
			if ok, _, err := procSetThreadDesktop.Call(desk); ok == 0 {
				return Result{}, fmt.Errorf("cannot move to the input desktop: %v", err)
			}
			res := Result{Desktop: desktopName(desk)}
			var err2 error
			switch r.Command {
			case CmdHello:
			case CmdFrame:
				err2 = capture(&res, r.MaxWidth)
			case CmdPointer:
				err2 = pointer(r)
			case CmdKey:
				if len(r.Chord) > 0 {
					err2 = chord(r.Chord)
				} else {
					err2 = key(r.VK, r.Up)
				}
			case CmdText:
				err2 = typeText(r.Text)
			default:
				err2 = fmt.Errorf("the worker does not do %s", r.Command)
			}
			return res, err2
		}()
		ch <- a
	}()
	a := <-ch
	return a.res, a.err
}

func desktopName(desk uintptr) string {
	var buf [64]uint16
	var n uint32
	ok, _, _ := procGetUserObjectInformationW.Call(desk, uoiName, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), uintptr(unsafe.Pointer(&n)))
	if ok == 0 {
		return "unknown"
	}
	return windows.UTF16ToString(buf[:])
}

func metric(i int) int {
	r, _, _ := procGetSystemMetrics.Call(uintptr(i))
	return int(int32(r))
}

// capture copies the whole virtual screen of the input desktop.
func capture(res *Result, maxWidth int) error {
	x, y := metric(smXVirtualScreen), metric(smYVirtualScreen)
	w, h := metric(smCXVirtualScreen), metric(smCYVirtualScreen)
	if w <= 0 || h <= 0 {
		return fmt.Errorf("no screen")
	}
	screen, _, _ := procGetDC.Call(0)
	if screen == 0 {
		return fmt.Errorf("cannot read the screen")
	}
	defer procReleaseDC.Call(0, screen)
	mem, _, _ := procCreateCompatibleDC.Call(screen)
	if mem == 0 {
		return fmt.Errorf("cannot read the screen")
	}
	defer procDeleteDC.Call(mem)
	bi := bitmapInfoHeader{Width: int32(w), Height: -int32(h), Planes: 1, BitCount: 32}
	bi.Size = uint32(unsafe.Sizeof(bi))
	var bits unsafe.Pointer // the section's pixels, owned by the bitmap
	bmp, _, _ := procCreateDIBSection.Call(mem, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return fmt.Errorf("cannot read the screen")
	}
	defer procDeleteObject.Call(bmp)
	old, _, _ := procSelectObject.Call(mem, bmp)
	defer procSelectObject.Call(mem, old)
	if ok, _, err := procBitBlt.Call(mem, 0, 0, uintptr(w), uintptr(h), screen, uintptr(x), uintptr(y), srcCopy|captureBlt); ok == 0 {
		return fmt.Errorf("screen copy failed: %v", err)
	}
	px := unsafe.Slice((*byte)(bits), w*h*4)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(px); i += 4 { // BGRA to RGBA
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = px[i+2], px[i+1], px[i], 255
	}
	frame, err := EncodeFrame(img, maxWidth)
	if err != nil {
		return err
	}
	res.Frame, res.Width, res.Height = frame, w, h
	return nil
}

func send(ins ...input) error {
	n, _, err := procSendInput.Call(uintptr(len(ins)), uintptr(unsafe.Pointer(&ins[0])), unsafe.Sizeof(ins[0]))
	if int(n) != len(ins) {
		return fmt.Errorf("input injected %d of %d: %v", n, len(ins), err)
	}
	return nil
}

// moveTo is an absolute move to screen pixel (x, y), from the virtual
// screen's top-left, on the 0..65535 grid SendInput takes.
func moveTo(x, y int) input {
	w, h := max(2, metric(smCXVirtualScreen)), max(2, metric(smCYVirtualScreen))
	nx := min(65535, max(0, x*65535/(w-1)))
	ny := min(65535, max(0, y*65535/(h-1)))
	return input{Type: inputMouse, Mi: mouseInput{Dx: int32(nx), Dy: int32(ny), Flags: mouseMove | mouseAbsolute | mouseVirtualDesk}}
}

func pointer(r Request) error {
	move := moveTo(r.X, r.Y)
	switch r.Act {
	case "move":
		return send(move)
	case "wheel":
		return send(move, input{Type: inputMouse, Mi: mouseInput{MouseData: uint32(int32(r.Delta)), Flags: mouseWheel}})
	}
	flags := map[string][2]uint32{
		"left":   {mouseLeftDown, mouseLeftUp},
		"right":  {mouseRightDown, mouseRightUp},
		"middle": {mouseMiddleDown, mouseMiddleUp},
	}[r.Button]
	f := flags[0]
	if r.Act == "up" {
		f = flags[1]
	}
	return send(move, input{Type: inputMouse, Mi: mouseInput{Flags: f}})
}

func keyInput(vk, scan uint16, flags uint32) input {
	in := input{Type: inputKeyboard}
	*(*keybdInput)(unsafe.Pointer(&in.Mi)) = keybdInput{Vk: vk, Scan: scan, Flags: flags}
	return in
}

// extendedKey: keys that need KEYEVENTF_EXTENDEDKEY to be told apart from
// their number-pad twins.
func extendedKey(vk int) bool {
	switch {
	case vk >= 0x21 && vk <= 0x28, vk == 0x2D, vk == 0x2E, vk == 0x5B, vk == 0x5C, vk == 0x5D, vk == 0x6F, vk == 0x90, vk == 0xA3, vk == 0xA5:
		return true
	}
	return false
}

func keyEvent(vk int, up bool) input {
	var f uint32
	if extendedKey(vk) {
		f |= keyExtended
	}
	if up {
		f |= keyUp
	}
	return keyInput(uint16(vk), 0, f)
}

func key(vk int, up bool) error { return send(keyEvent(vk, up)) }

// chord presses keys in order and lets them go in reverse, in one
// SendInput so nothing comes between them (the Windows key, Alt+Tab, Esc).
func chord(vks []int) error {
	var ins, ups []input
	for _, vk := range vks {
		ins = append(ins, keyEvent(vk, false))
	}
	for i := len(vks) - 1; i >= 0; i-- {
		ups = append(ups, keyEvent(vks[i], true))
	}
	return sendReleasing(append(ins, ups...), ups)
}

// sendReleasing sends ins; when only part of it went in (another desktop
// came up, a higher window took the input), it sends ups on their own, so
// no key is left held down.
func sendReleasing(ins, ups []input) error {
	err := send(ins...)
	if err != nil && len(ups) > 0 {
		_ = send(ups...)
	}
	return err
}

// typeText types text as Unicode key presses; tab and new line as the keys.
func typeText(s string) error {
	var ins, ups []input
	for _, r := range s {
		switch r {
		case '\n':
			ins = append(ins, keyInput(vkReturn, 0, 0), keyInput(vkReturn, 0, keyUp))
			ups = append(ups, keyInput(vkReturn, 0, keyUp))
			continue
		case '\t':
			ins = append(ins, keyInput(vkTab, 0, 0), keyInput(vkTab, 0, keyUp))
			ups = append(ups, keyInput(vkTab, 0, keyUp))
			continue
		}
		for _, u := range utf16.Encode([]rune{r}) {
			ins = append(ins, keyInput(0, u, keyUnicode), keyInput(0, u, keyUnicode|keyUp))
			ups = append(ups, keyInput(0, u, keyUnicode|keyUp))
		}
	}
	return sendReleasing(ins, ups)
}
