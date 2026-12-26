// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"reminal/internal/client"
	"reminal/internal/helper"
)

const helperUsage = `usage:
  reminal helper act <helper-id> <command> [args-json | @file] [--agent <name>] [--out <file.jpg>]
  reminal helper sign <helper-id> <command> [args-json] [--agent <name>]   (prints the signed act)
  reminal helper send <helper-id> <act.json>                               (sends a signed act as it is)

Commands: hello, frame {"max_width":N}, pointer {"x","y","act","button","delta"},
key {"vk","up"} or {"chord":[vk,...]}, text {"text"}, sas, end,
agent_allow {"until":<unix seconds, at most 24 h ahead>}, agent_end.
The helper id is what reminal helper status shows on the Windows machine.
Acts are signed with this device's owner key: any program running as you on
this device (an agent included) can sign them as you, agent_allow too.`

// runHelper is the owner's side of the Windows helper: every act is signed
// with this device's owner key; the helper takes it only if that key was
// pinned when it was installed.
func runHelper(args []string) error {
	if len(args) > 0 && helperSetupVerbs[args[0]] {
		return runHelperSetup(args)
	}
	if len(args) < 3 {
		return errors.New(helperSetupUsage + "\n\n" + helperUsage)
	}
	verb, id := args[0], args[1]
	switch verb {
	case "act", "sign":
		cmd, rest := args[2], args[3:]
		actArgs, agent, out := "", "", ""
		for i := 0; i < len(rest); i++ {
			switch {
			case rest[i] == "--agent" && i+1 < len(rest):
				i++
				agent = helper.AgentActor(rest[i])
			case rest[i] == "--out" && i+1 < len(rest) && verb == "act":
				i++
				out = rest[i]
			case actArgs == "":
				actArgs = rest[i]
			default:
				return errors.New(helperUsage)
			}
		}
		if name, ok := strings.CutPrefix(actArgs, "@"); ok { // args from a file: no shell quoting
			b, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			actArgs = strings.TrimSpace(string(b))
		}
		a, err := client.SignHelperAct(id, cmd, actArgs, agent)
		if err != nil {
			return err
		}
		if verb == "sign" {
			return json.NewEncoder(os.Stdout).Encode(a)
		}
		return sendHelper(id, a, out)
	case "send":
		b, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}
		var a helper.Act
		if err := json.Unmarshal(b, &a); err != nil {
			return fmt.Errorf("%s: %v", args[2], err)
		}
		return sendHelper(id, a, "")
	}
	return errors.New(helperUsage)
}

func sendHelper(id string, a helper.Act, out string) error {
	rs, err := client.SendHelperActs(id, []helper.Act{a}, func(n string) { fmt.Println("notice:", n) })
	if err != nil {
		return err
	}
	r := rs[0]
	if r.Frame != "" {
		jpg, err := base64.StdEncoding.DecodeString(r.Frame)
		if err != nil {
			return err
		}
		if out != "" {
			if err := os.WriteFile(out, jpg, 0o600); err != nil {
				return err
			}
		}
		r.Frame = fmt.Sprintf("(%d bytes)", len(jpg))
	}
	if err := json.NewEncoder(os.Stdout).Encode(r); err != nil {
		return err
	}
	if !r.OK {
		return errors.New("the helper refused: " + r.Error)
	}
	return nil
}
