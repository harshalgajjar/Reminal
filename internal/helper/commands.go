// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
	"unicode"
	"unicode/utf8"
)

// The closed list. Nothing outside it exists: no command starts a program,
// reads or writes a file, changes a setting, ends a process, or reaches
// another machine.
const (
	CmdHello      = "hello"       // what the helper sees: version, session, desktop, agent allow
	CmdFrame      = "frame"       // one picture of the desktop that has input now
	CmdPointer    = "pointer"     // move, press, release, wheel
	CmdKey        = "key"         // one virtual key down or up, or a chord pressed and let go
	CmdText       = "text"        // text typed as key presses
	CmdSAS        = "sas"         // Ctrl+Alt+Del
	CmdEnd        = "end"         // end the live control session
	CmdAgentAllow = "agent_allow" // owner only, with a passkey: agents may act until a time
	CmdAgentEnd   = "agent_end"   // owner only: agents may no longer act
	CmdStart      = "start"       // owner only, with a passkey: start full control with a session key
	CmdPair       = "pair"        // owner only: register the device's first passkey, with the code from the computer
	CmdPasskeyAdd = "passkey_add" // owner only, with an existing passkey: register another
	CmdRevoke     = "revoke"      // owner only, with a passkey: unpin one owner device for good
)

// ownerOnly are the commands an agent can never have done for it, even
// while agents are allowed: who may act, and who may start control, is
// the owner's alone to say.
var ownerOnly = map[string]bool{CmdAgentAllow: true, CmdAgentEnd: true, CmdStart: true, CmdPair: true, CmdPasskeyAdd: true, CmdRevoke: true}

// needsPresence are the acts that also carry an assertion from one of the
// device's passkeys: a person, not only the device key, asks for them.
// Revoke among them: unpinning the other owners is not for whatever else
// holds a device key.
var needsPresence = map[string]bool{CmdStart: true, CmdAgentAllow: true, CmdPasskeyAdd: true, CmdRevoke: true}

// inSession are the acts on the machine itself: an owner's need the
// session key of a control session that owner started (with a passkey).
var inSession = map[string]bool{CmdFrame: true, CmdPointer: true, CmdKey: true, CmdText: true, CmdSAS: true}

// Limits on arguments.
const (
	MaxFrameWidth = 4096
	MaxCoord      = 32767
	MaxWheel      = 2400
	MaxTextRunes  = 512
	MaxChord      = 4
	// MaxAllow is how far ahead an agent allow may end.
	MaxAllow = 24 * time.Hour
)

// Request is a command with its arguments checked. Only the fields of its
// command are set.
type Request struct {
	Command  string
	MaxWidth int    // frame: scale to at most this width; 0 = as is
	X, Y     int    // pointer: screen pixels from the top-left (a frame's width and height)
	Act      string // pointer: move | down | up | wheel
	Button   string // pointer: left | right | middle (down, up)
	Delta    int    // pointer: wheel amount (120 = one notch)
	VK       int    // key: a virtual-key code
	Up       bool   // key: release rather than press
	Chord    []int  // key: these pressed in order, then let go in reverse (Win, Alt+Tab, Esc)
	Text     string // text
	Until    int64  // agent_allow: unix seconds agents may act until (checked against now by the gate)

	SessionKey []byte      // start: the X25519 public key the page made for this session alone
	Code       string      // pair: the code shown on the computer
	Prereg     *Prereg     // pair: the passkey was made before the helper (HelperPreregChallenge)
	Passkey    *NewPasskey // pair, passkey_add: the credential to register
	Target     string      // revoke: the device to unpin, its id (IDPrefix...) as ID writes it
}

// ParseRequest checks a command and its arguments: a command not in the
// list, a field it does not take, or a value out of range is refused.
func ParseRequest(command, args string) (Request, error) {
	r := Request{Command: command}
	switch command {
	case CmdHello, CmdSAS, CmdEnd, CmdAgentEnd:
		return r, strictArgs(args, &struct{}{})
	case CmdFrame:
		var a struct {
			MaxWidth int `json:"max_width"`
		}
		if err := strictArgs(args, &a); err != nil {
			return r, err
		}
		if a.MaxWidth < 0 || a.MaxWidth > MaxFrameWidth {
			return r, fmt.Errorf("max_width must be 0..%d", MaxFrameWidth)
		}
		r.MaxWidth = a.MaxWidth
	case CmdPointer:
		var a struct {
			X      int    `json:"x"`
			Y      int    `json:"y"`
			Act    string `json:"act"`
			Button string `json:"button"`
			Delta  int    `json:"delta"`
		}
		if err := strictArgs(args, &a); err != nil {
			return r, err
		}
		if a.X < 0 || a.X > MaxCoord || a.Y < 0 || a.Y > MaxCoord {
			return r, fmt.Errorf("x and y must be 0..%d", MaxCoord)
		}
		switch a.Act {
		case "move":
		case "down", "up":
			if a.Button == "" {
				a.Button = "left"
			}
			if a.Button != "left" && a.Button != "right" && a.Button != "middle" {
				return r, fmt.Errorf("button must be left, right or middle")
			}
		case "wheel":
			if a.Delta == 0 || a.Delta < -MaxWheel || a.Delta > MaxWheel {
				return r, fmt.Errorf("delta must be non-zero and within %d", MaxWheel)
			}
		default:
			return r, fmt.Errorf("act must be move, down, up or wheel")
		}
		r.X, r.Y, r.Act, r.Button, r.Delta = a.X, a.Y, a.Act, a.Button, a.Delta
	case CmdKey:
		var a struct {
			VK    int   `json:"vk"`
			Up    bool  `json:"up"`
			Chord []int `json:"chord"`
		}
		if err := strictArgs(args, &a); err != nil {
			return r, err
		}
		if a.Chord != nil {
			if a.VK != 0 || a.Up {
				return r, fmt.Errorf("a chord takes no vk or up")
			}
			if len(a.Chord) < 1 || len(a.Chord) > MaxChord {
				return r, fmt.Errorf("a chord is 1..%d keys", MaxChord)
			}
			seen := map[int]bool{}
			for _, vk := range a.Chord {
				if vk < 1 || vk > 254 || seen[vk] {
					return r, fmt.Errorf("chord keys must be distinct, 1..254")
				}
				seen[vk] = true
			}
			r.Chord = a.Chord
			return r, nil
		}
		if a.VK < 1 || a.VK > 254 {
			return r, fmt.Errorf("vk must be 1..254")
		}
		r.VK, r.Up = a.VK, a.Up
	case CmdText:
		var a struct {
			Text string `json:"text"`
		}
		if err := strictArgs(args, &a); err != nil {
			return r, err
		}
		if err := checkText(a.Text); err != nil {
			return r, err
		}
		r.Text = a.Text
	case CmdAgentAllow:
		var a struct {
			Until int64 `json:"until"`
		}
		if err := strictArgs(args, &a); err != nil {
			return r, err
		}
		if a.Until <= 0 {
			return r, fmt.Errorf("until must be a time")
		}
		r.Until = a.Until
	case CmdStart:
		var a struct {
			SessionKey string `json:"session_key"`
		}
		if err := strictArgs(args, &a); err != nil {
			return r, err
		}
		k, err := base64.StdEncoding.DecodeString(a.SessionKey)
		if err != nil || len(k) != 32 || base64.StdEncoding.EncodeToString(k) != a.SessionKey {
			return r, fmt.Errorf("session_key must be an X25519 public key")
		}
		r.SessionKey = k
	case CmdPair, CmdPasskeyAdd:
		var a struct {
			Code    string      `json:"code"`
			Passkey *NewPasskey `json:"passkey"`
			Prereg  *Prereg     `json:"prereg"`
		}
		if err := strictArgs(args, &a); err != nil {
			return r, err
		}
		if a.Passkey == nil {
			return r, fmt.Errorf("passkey is needed")
		}
		if a.Prereg != nil {
			if command != CmdPair {
				return r, errBadArgs
			}
			n, err := base64.StdEncoding.DecodeString(a.Prereg.Nonce)
			if err != nil || len(n) < 16 || base64.StdEncoding.EncodeToString(n) != a.Prereg.Nonce {
				return r, fmt.Errorf("prereg nonce must be at least 16 bytes, base64")
			}
			r.Prereg = a.Prereg
		}
		if command == CmdPair && (a.Code == "" || len(a.Code) > 32) {
			return r, fmt.Errorf("code is needed")
		}
		if command == CmdPasskeyAdd && a.Code != "" {
			return r, errBadArgs
		}
		r.Code, r.Passkey = a.Code, a.Passkey
	case CmdRevoke:
		var a struct {
			Device string `json:"device"`
		}
		if err := strictArgs(args, &a); err != nil {
			return r, err
		}
		k, err := ParseID(a.Device)
		if err != nil {
			return r, fmt.Errorf("device must be a device id")
		}
		r.Target = ID(k)
	default:
		return r, fmt.Errorf("unknown command")
	}
	return r, nil
}

var errBadArgs = errors.New("the arguments are not those of this command")

// strictArgs decodes args into v, refusing a field v does not have, a
// second value after the object, or anything that is not an object.
func strictArgs(args string, v any) error {
	if args == "" {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader([]byte(args)))
	d.DisallowUnknownFields()
	// Fixed words: the decoder's own would repeat what came off the wire.
	if err := d.Decode(v); err != nil {
		return errBadArgs
	}
	if err := d.Decode(new(json.RawMessage)); err != io.EOF {
		return errBadArgs
	}
	return nil
}

// checkText takes what a person types: printable text, tabs and new lines.
func checkText(s string) error {
	if s == "" || !utf8.ValidString(s) {
		return fmt.Errorf("text must be non-empty UTF-8")
	}
	if utf8.RuneCountInString(s) > MaxTextRunes {
		return fmt.Errorf("text must be at most %d characters", MaxTextRunes)
	}
	for _, r := range s {
		if r != '\t' && r != '\n' && unicode.IsControl(r) {
			return fmt.Errorf("text holds a control character")
		}
	}
	return nil
}
