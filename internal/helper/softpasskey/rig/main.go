// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

// Command rig drives a Windows helper on a test machine the way the page
// does, with a software passkey (softpasskey) in place of a real one. It is
// a test tool, never shipped: pairing it still takes the code an
// administrator was shown on the helper's computer.
//
//	rig pair  <helper-id> <rp-id> <origin> <code> <passkey.json>
//	rig run   <helper-id> <passkey.json> step...      (starts a session, does the steps in it, ends it)
//	rig allow <helper-id> <passkey.json> <minutes> [noUV]
//	rig agent <helper-id> <name> step...               (steps as that agent, outside a session)
//
// Steps: hello  frame:<file.jpg>  click:<x>,<y>  key:<vk>  chord:<vk>+<vk>...  text:<text>  sas  end  wait:<ms>
//
// The owner device is this profile's (REMINAL_RELAY and USERPROFILE as for reminal).
package main

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"reminal/internal/client"
	"reminal/internal/helper"
	"reminal/internal/helper/softpasskey"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) < 3 {
		return errors.New("usage: rig pair|run|allow|agent ...")
	}
	id := args[1]
	hp, err := helper.ParseID(id)
	if err != nil {
		return err
	}
	device, err := client.HelperDevice()
	if err != nil {
		return err
	}
	c, err := client.DialHelper(id, func(n string) { fmt.Println("notice:", n) })
	if err != nil {
		return err
	}
	defer c.Close()
	switch args[0] {
	case "pair":
		if len(args) != 6 {
			return errors.New("rig pair <helper-id> <rp-id> <origin> <code> <passkey.json>")
		}
		a, err := softpasskey.New(args[2], args[3])
		if err != nil {
			return err
		}
		nonce, _ := helper.NewNonce()
		unix := time.Now().Unix()
		rc := helper.RegistrationChallenge(hp, helper.CmdPair, "", nonce, unix, device.Public().(ed25519.PublicKey))
		b, _ := json.Marshal(map[string]any{"code": args[4], "passkey": a.Create(rc)})
		r, err := c.Send(helper.SignAt(device, hp, helper.CmdPair, string(b), "", nonce, unix), "")
		if err := show("pair", r, err); err != nil {
			return err
		}
		raw, _ := a.Save()
		return os.WriteFile(args[5], raw, 0o600)
	case "run":
		a, err := loadAuth(args[2])
		if err != nil {
			return err
		}
		page, _ := ecdh.X25519().GenerateKey(rand.Reader)
		start, _ := client.SignHelperAct(id, helper.CmdStart, fmt.Sprintf(`{"session_key":%q}`, base64.StdEncoding.EncodeToString(page.PublicKey().Bytes())), "")
		if err := present(&start, a); err != nil {
			return err
		}
		r, err := c.Send(start, "")
		if err := show("start", r, err); err != nil {
			return err
		}
		if err := c.Open(r.Started, page); err != nil {
			return err
		}
		_ = saveAuth(args[2], a)
		for _, s := range args[3:] {
			if err := step(c, id, r.Started.ID, "", s); err != nil {
				return err
			}
		}
		return nil
	case "allow":
		a, err := loadAuth(args[2])
		if err != nil {
			return err
		}
		mins, err := strconv.Atoi(args[3])
		if err != nil {
			return err
		}
		if len(args) > 4 && args[4] == "noUV" {
			a.UV = false
		}
		act, _ := client.SignHelperAct(id, helper.CmdAgentAllow, fmt.Sprintf(`{"until":%d}`, time.Now().Add(time.Duration(mins)*time.Minute).Unix()), "")
		if err := present(&act, a); err != nil {
			return err
		}
		r, err := c.Send(act, "")
		_ = saveAuth(args[2], a)
		return show("agent_allow", r, err)
	case "agent":
		for _, s := range args[3:] {
			if err := step(c, id, "", helper.AgentActor(args[2]), s); err != nil {
				return err
			}
		}
		return nil
	}
	return errors.New("usage: rig pair|run|allow|agent ...")
}

func loadAuth(path string) (*softpasskey.Authenticator, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return softpasskey.Load(raw)
}

func saveAuth(path string, a *softpasskey.Authenticator) error {
	raw, err := a.Save()
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func present(act *helper.Act, a *softpasskey.Authenticator) error {
	ch, err := act.Challenge()
	if err != nil {
		return err
	}
	b, _ := json.Marshal(a.Get(ch))
	var as helper.Assertion
	if err := json.Unmarshal(b, &as); err != nil {
		return err
	}
	act.Presence = &as
	return nil
}

func show(what string, r helper.Reply, err error) error {
	if err != nil {
		return err
	}
	if r.Frame != "" {
		r.Frame = fmt.Sprintf("(%d bytes)", len(r.Frame))
	}
	if r.Started != nil {
		s := *r.Started // a copy: the caller opens the session from the real one
		s.Wrap = "(wrapped key)"
		r.Started = &s
	}
	b, _ := json.Marshal(r)
	fmt.Printf("%s %s -> %s\n", time.Now().Format("15:04:05.000"), what, b)
	if !r.OK {
		return errors.New("refused: " + r.Error)
	}
	return nil
}

// step does one step; refusals are shown and the run goes on.
func step(c *client.HelperConn, id, session, actor, s string) error {
	name, arg, _ := strings.Cut(s, ":")
	send := func(cmd, args string) (helper.Reply, error) {
		a, err := client.SignHelperAct(id, cmd, args, actor)
		if err != nil {
			return helper.Reply{}, err
		}
		return c.Send(a, session)
	}
	var (
		r   helper.Reply
		err error
	)
	switch name {
	case "wait":
		ms, _ := strconv.Atoi(arg)
		time.Sleep(time.Duration(ms) * time.Millisecond)
		return nil
	case "hello", "sas", "end":
		r, err = send(name, "")
	case "frame":
		r, err = send(helper.CmdFrame, `{"max_width":1280}`)
		if err == nil && r.OK {
			jpg, _ := base64.StdEncoding.DecodeString(r.Frame)
			_ = os.WriteFile(arg, jpg, 0o644)
		}
	case "click":
		x, y, _ := strings.Cut(arg, ",")
		for _, act := range []string{"move", "down", "up"} {
			if r, err = send(helper.CmdPointer, fmt.Sprintf(`{"x":%s,"y":%s,"act":%q}`, x, y, act)); err != nil || !r.OK {
				break
			}
		}
	case "key":
		if r, err = send(helper.CmdKey, fmt.Sprintf(`{"vk":%s}`, arg)); err == nil && r.OK {
			r, err = send(helper.CmdKey, fmt.Sprintf(`{"vk":%s,"up":true}`, arg))
		}
	case "chord":
		r, err = send(helper.CmdKey, fmt.Sprintf(`{"chord":[%s]}`, strings.ReplaceAll(arg, "+", ",")))
	case "text":
		b, _ := json.Marshal(map[string]string{"text": arg})
		r, err = send(helper.CmdText, string(b))
	default:
		return fmt.Errorf("unknown step %q", s)
	}
	_ = show(s, r, err)
	return err
}
