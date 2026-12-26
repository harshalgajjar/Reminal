// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

// reminal-helper is the opt-in Windows helper (internal/helper): a service,
// installed once by an administrator, that lets this machine's owners see
// and control every screen (sign-in, lock, administrator prompts) with acts
// signed by their own devices. It is a separate small program: no shell, no
// sessions, no local socket.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"reminal/internal/config"
	"reminal/internal/helper"
)

// version is set at build time (-ldflags "-X main.version=...").
var version = "dev"

const usage = `usage (in an administrator prompt):
  reminal helper install --owner <device id>[=<label>] [--owner ...]... [--relay <ws url>] [--origin <page>]
                         [--sas] [--pair <device id>] [--no-wait] [--yes]
  reminal helper pair [--owner <device id>] [--no-wait]   (a pairing code for a device's first passkey)
  reminal helper passkeys [--remove <pk_... | dv_...>]
  reminal helper uninstall [--keep-log]
  reminal helper status`

const explain = `This installs reminal's full-control service, a Windows service running as SYSTEM.
While installed, the owner devices pinned now can, from anywhere:
  - see every screen of this computer, including the sign-in and lock screens
    and administrator (UAC) prompts,
  - click and type into any of them, including passwords at the sign-in screen,
  - press Ctrl+Alt+Del (only with --sas).
Every act must be signed by one of those devices, and starting full control
or allowing agents needs that device's passkey too: install ends with a code
to pair the first one. Sessions and refusals are logged in
C:\ProgramData\reminal-helper\helper.log. While someone is in control, a
banner at the top of the screen says so; its Stop button ends it. Agents can
act only while an owner allows it, for a time the owner picks. Remove it
with: reminal helper uninstall`

func main() {
	if helper.IsService() {
		if err := helper.RunService(version); err != nil {
			os.Exit(1)
		}
		return
	}
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "worker":
		return helper.RunWorker()
	case "banner":
		return helper.RunBanner()
	case "install":
		// First: hold this program's own file so it cannot be swapped
		// before it is copied into Program Files.
		if err := helper.HoldSelf(); err != nil {
			return fmt.Errorf("cannot hold this program's own file: %v", err)
		}
		// The build's own relay unless --relay names one: never the
		// environment, which an elevated prompt takes from the user.
		o := helper.InstallOptions{Relay: config.DefaultCloudRelay}
		pair := helper.PairOptions{Wait: true}
		yes, enter := false, false
		for i := 1; i < len(args); i++ {
			switch {
			case args[i] == "--owner" && i+1 < len(args):
				i++
				// <device id>[=<label>]: the label is what the banner and
				// notices call the device (ids hold no "=").
				id, label, _ := strings.Cut(args[i], "=")
				o.Owners = append(o.Owners, id)
				if label != "" {
					if o.Labels == nil {
						o.Labels = map[string]string{}
					}
					o.Labels[id] = label
				}
			case args[i] == "--pair" && i+1 < len(args):
				i++
				pair.Owner = args[i]
			case args[i] == "--pair-cred" && i+1 < len(args):
				i++
				pair.Cred = args[i]
			case args[i] == "--no-wait":
				pair.Wait = false
			case args[i] == "--enter": // reminal's own setup: Enter is the yes
				enter = true
			case args[i] == "--relay" && i+1 < len(args):
				i++
				o.Relay = args[i]
			case args[i] == "--origin" && i+1 < len(args):
				i++
				o.Origin = args[i]
			case args[i] == "--sas":
				o.SAS = true
			case args[i] == "--yes":
				yes = true
			case args[i] == "--code-file" && i+1 < len(args): // reminal's own setup (client.HelperSetup)
				i++
				pair.CodeFile = args[i]
			case args[i] == "--code-sid" && i+1 < len(args):
				i++
				pair.CodeSID = args[i]
			default:
				return errors.New(usage)
			}
		}
		if err := o.Check(); err != nil {
			return err
		}
		fmt.Println(explain)
		fmt.Println("\nOwner devices to pin (check each against `reminal own` on that device):")
		for _, l := range o.OwnerLines() {
			fmt.Println("  " + l)
		}
		fmt.Println("Relay: " + o.Relay)
		fmt.Println("Page: " + o.Config().Origin + " (owners start full control there, with a passkey)")
		switch {
		case yes:
		case enter:
			if !confirmEnter() {
				return errNotConfirmed
			}
		case !confirm():
			return errNotConfirmed
		}
		if err := helper.Install(o, os.Stdout); err != nil {
			return err
		}
		// One trip to this computer: the first passkey's code now. Over a
		// remote session the install still stands, and says where to pair.
		if pair.Owner == "" {
			pair.Owner = o.Owners[0]
		}
		computer, _ := os.Hostname()
		return helper.FinishInstall(func() error { return helper.Pair(pair, os.Stdout) }, computer, os.Stdout)
	case "uninstall":
		keep := len(args) == 2 && args[1] == "--keep-log"
		if len(args) > 2 || (len(args) == 2 && !keep) {
			return errors.New(usage)
		}
		return helper.Uninstall(keep, os.Stdout)
	case "pair":
		pair := helper.PairOptions{Wait: true}
		for i := 1; i < len(args); i++ {
			switch {
			case args[i] == "--owner" && i+1 < len(args):
				i++
				pair.Owner = args[i]
			case args[i] == "--cred" && i+1 < len(args):
				i++
				pair.Cred = args[i]
			case args[i] == "--no-wait":
				pair.Wait = false
			default:
				return errors.New(usage)
			}
		}
		return helper.Pair(pair, os.Stdout)
	case "passkeys":
		switch {
		case len(args) == 1:
			return helper.PasskeyList("", os.Stdout)
		case len(args) == 3 && args[1] == "--remove":
			return helper.PasskeyList(args[2], os.Stdout)
		}
		return errors.New(usage)
	case "status":
		return helper.Status(os.Stdout)
	case "version":
		fmt.Println(version)
		return nil
	}
	return errors.New(usage)
}

func confirm() bool {
	fmt.Print("Type yes to install: ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.TrimSpace(strings.ToLower(line)) == "yes"
}

// errNotConfirmed: the administrator did not say yes (or closed the input).
var errNotConfirmed = errors.New("not installed: nothing was changed")

// confirmEnter is the yes of reminal's own setup (--enter): the window
// reminal opened elevated shows the devices above, and Enter gives them
// full control. Anything but a bare Enter, or the input closing, is a no.
func confirmEnter() bool {
	fmt.Print("\nPress Enter to give these devices full control, or close this window: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return err == nil && strings.TrimSpace(line) == ""
}
