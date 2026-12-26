// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"

	"reminal/internal/client"
)

// Full control of a Windows computer is set up, paired and removed through
// reminal: `reminal helper <verb>`. reminal downloads this release's helper,
// checks it, and runs it with one administrator prompt (client.HelperSetup);
// the helper's own program is internal.
const helperSetupUsage = `usage (Windows):
  reminal helper install [--sas] [--owner <device id>[=<label>]]... [--relay <ws url>] [--origin <page>] [--pair <device id>]
  reminal helper pair [--owner <device id>] [--no-wait]   (a new code for a device's first passkey)
  reminal helper passkeys [--remove <pk_... | dv_...>]
  reminal helper uninstall [--keep-log]
  reminal helper status

install sets up full control: every screen of this computer, including the
sign-in and lock screens and administrator prompts, for this computer's owner
devices (--owner names them instead). Windows asks an administrator once.
It ends with a code: type it into Full control in the Host menu on your device.`

// helperCmd is one parsed `reminal helper` setup verb.
type helperCmd struct {
	verb  string
	setup client.HelperSetupOptions
	admin []string // the helper's own arguments, for its administrator verbs
}

// helperSetupVerbs are the verbs parseHelperSetup takes (the rest of
// `reminal helper` is act, sign and send).
var helperSetupVerbs = map[string]bool{"install": true, "uninstall": true, "status": true, "pair": true, "passkeys": true, "elevated": true}

// parseHelperSetup reads a setup verb's arguments, refusing what the verb
// does not take, without doing anything.
func parseHelperSetup(args []string) (helperCmd, error) {
	bad := errors.New(helperSetupUsage)
	if len(args) == 0 || !helperSetupVerbs[args[0]] {
		return helperCmd{}, bad
	}
	c := helperCmd{verb: args[0]}
	rest := args[1:]
	switch c.verb {
	case "elevated":
		c.admin = rest // checked by the elevated step itself
	case "status":
		if len(rest) != 0 {
			return helperCmd{}, bad
		}
	case "uninstall":
		if len(rest) > 1 || (len(rest) == 1 && rest[0] != "--keep-log") {
			return helperCmd{}, bad
		}
		c.admin = args
	case "passkeys":
		if !(len(rest) == 0 || (len(rest) == 2 && rest[0] == "--remove")) {
			return helperCmd{}, bad
		}
		c.admin = args
	case "pair":
		for i := 0; i < len(rest); i++ {
			switch {
			case rest[i] == "--owner" && i+1 < len(rest):
				i++
			case rest[i] == "--no-wait":
			default:
				return helperCmd{}, bad
			}
		}
		c.admin = args
	case "install":
		o := &c.setup
		for i := 0; i < len(rest); i++ {
			val := func() bool {
				if i+1 >= len(rest) {
					return false
				}
				i++
				return true
			}
			switch rest[i] {
			case "--sas":
				o.SAS = true
			case "--owner":
				if !val() {
					return helperCmd{}, bad
				}
				o.Owners = append(o.Owners, rest[i])
			case "--relay":
				if !val() {
					return helperCmd{}, bad
				}
				o.Relay = rest[i]
			case "--origin":
				if !val() {
					return helperCmd{}, bad
				}
				o.Origin = rest[i]
			case "--pair":
				if !val() {
					return helperCmd{}, bad
				}
				o.Pair = rest[i]
			case "--from": // a test build's helper, on this computer
				if !val() {
					return helperCmd{}, bad
				}
				o.From = rest[i]
			case "--allow-unsigned":
				o.AllowUnsigned = true
			case "--no-wait", "--yes":
				// Taken as the helper's install takes them: the code is
				// shown here, and the administrator prompt is the yes.
			default:
				return helperCmd{}, bad
			}
		}
	}
	return c, nil
}

// ownerFullControl is what `reminal add owner` asks of the machine to set up
// full control along with the owner; a test swaps it.
var ownerFullControl = struct {
	windows, elevated func() bool
	installed         func() bool
	setup             func(ctx context.Context, owner string) (string, error) // owner: the code is for it
}{
	windows:   func() bool { return runtime.GOOS == "windows" },
	elevated:  client.ProcessElevated,
	installed: func() bool { return client.HelperInstalledID() != "" },
	setup: func(ctx context.Context, owner string) (string, error) {
		return client.HelperSetupInPlace(ctx, true, owner)
	},
}

// setUpFullControlWithOwner: `reminal add owner` in an administrator
// terminal on Windows is the one administrator step a new owner takes, so
// it sets full control up too (no second prompt: this process is already
// elevated), pinning the owners with the one just added, and making the
// pairing code for that one. Optional: skipped with --no-full-control or
// REMINAL_NO_HELPER=1, and nothing here ever fails the owner add.
func setUpFullControlWithOwner(args []string) {
	for _, a := range args {
		if a == "--no-full-control" {
			return
		}
	}
	owner, _, _ := parseAddOwnerArgs(args)
	f := ownerFullControl
	if owner == "" || os.Getenv("REMINAL_NO_HELPER") == "1" || !f.windows() || !f.elevated() || f.installed() {
		return
	}
	fmt.Println()
	fmt.Println("Setting up full control: getting it from this release and checking its signature...")
	code, err := f.setup(context.Background(), owner)
	if errors.Is(err, client.ErrHelperSetupNoCode) {
		fmt.Println("Full control is set up. Its pairing code shows only at the computer itself: there, run reminal helper pair.")
		return
	}
	if err != nil {
		fmt.Printf("Full control wasn't set up: %s. You can set it up from the Host panel.\n", strings.TrimRight(err.Error(), ". "))
		return
	}
	fmt.Println("Full control is set up. Your browser will finish pairing; or type this code there: " + code)
}

// runHelperSetup runs a parsed setup verb.
func runHelperSetup(args []string) error {
	c, err := parseHelperSetup(args)
	if err != nil {
		return err
	}
	if c.verb == "elevated" {
		return client.RunHelperElevated(c.admin)
	}
	if runtime.GOOS != "windows" {
		fmt.Println(client.ErrHelperWindowsOnly.Error())
		return nil
	}
	ctx := context.Background()
	prompt := func() { fmt.Println("Windows is asking for an administrator's yes on this computer now.") }
	switch c.verb {
	case "status":
		fmt.Println(client.HelperStatusLine(client.HelperInstalledID()))
		return nil
	case "install":
		fmt.Println("Setting up full control: getting it from this release and checking its signature...")
		r, err := client.HelperSetupWith(ctx, c.setup, prompt)
		if r.Output != "" {
			fmt.Print(r.Output)
		}
		if err != nil {
			return err
		}
		computer, _ := os.Hostname()
		fmt.Printf("\nFull control is set up. Pairing code: %s\nType it into Full control in the Host menu on your device (\"Code from %s\").\n", r.Code, computer)
		return nil
	default:
		out, err := client.HelperAdmin(ctx, c.admin, prompt)
		if out != "" {
			fmt.Print(out)
			if !strings.HasSuffix(out, "\n") {
				fmt.Println()
			}
		}
		return err
	}
}
