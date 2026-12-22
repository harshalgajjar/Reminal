// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
	"reminal/internal/client"
	"reminal/internal/config"
	"reminal/internal/keepawake"
	"reminal/internal/proc"
	"reminal/internal/pty"
	"reminal/internal/session"
	"reminal/internal/subreap"
	"reminal/internal/updater"
	"reminal/internal/vtwasm"
)

// version, buildDate, and commit are stamped at build time via
//
//	-ldflags "-X main.version=… -X main.buildDate=… -X main.commit=…"
//
// in scripts/build.sh and the release workflow. Dev builds keep their
// placeholder values so the updater skips the upgrade prompt and version
// --verbose still shows something readable.
var (
	version   = "dev"
	buildDate = "unknown"
	commit    = "unknown"
)

func main() {
	client.SetBuildVersion(version)
	// Make the console render ANSI escapes (no-op outside Windows/conhost).
	enableVTConsole()
	if err := config.ValidateRelayURLs(); err != nil {
		fmt.Fprintf(os.Stderr, "configuration error: %v\n", err)
		os.Exit(2)
	}

	// Hot-restart resume path. The previous binary image hit
	// syscall.Exec on us with REMINAL_RESUME=1 + session credentials in
	// env + the PTY master inherited as fd 3. Take over without
	// spawning a new shell or generating a new session ID.
	if resume, err := client.LoadResumeState(); err != nil {
		fmt.Fprintf(os.Stderr, "resume error: %v\n", err)
		os.Exit(1)
	} else if resume != nil {
		agent, err := client.NewAgentWith(version, client.AgentOptions{Resume: resume, HandshakeAddr: resume.HandshakeAddr})
		if err != nil {
			fmt.Fprintf(os.Stderr, "resume error: %v\n", err)
			os.Exit(1)
		}
		// THIS is the path ReapOrphans was written for, and it was the one
		// path that never called it. A hot restart keeps our PID, so the old
		// image's inhibitors stay alive (their `-w <pid>` still resolves) with
		// nothing holding a handle on them — one leaked caffeinate per restart,
		// per agent, forever. The two cold-start call sites below can never
		// find anything: a genuinely new PID has no `-w <ourpid>` orphans.
		// Reap BEFORE Start/agent.Run so we kill the previous image's and not
		// our own fresh ones.
		keepawake.ReapOrphans()
		stopKeepAwake := keepawake.Start()
		defer stopKeepAwake()
		if err := agent.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if len(os.Args) > 1 {
		// Chrome starts a native messaging host as `<path> <origin>`, the
		// manifest giving no arguments of its own: reminal's extension
		// asking is `reminal chrome-extension://<id>/` (browser_host.go).
		if strings.HasPrefix(os.Args[1], "chrome-extension://") {
			os.Args = append([]string{os.Args[0], "browser-host"}, os.Args[1:]...)
		}
		// A command that does not read -h/--help itself would otherwise drop it
		// and act on the current session. Answer it with the command's usage.
		if guardHelp[os.Args[1]] && asksHelp(os.Args[2:]) {
			for _, r := range commandUsage(os.Args[1]) {
				fmt.Printf("usage: %s\n  %s\n", r.cmd, r.desc)
			}
			return
		}
		switch os.Args[1] {
		case "browser-host":
			// Hidden. Chrome's native messaging host for reminal's extension.
			if err := runBrowserHost(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "browser-host: %v\n", err)
				os.Exit(1)
			}
			return
		case "subreap":
			// Hidden: run a command as the parent of everything it starts,
			// collecting each process of its tree as it ends
			// (internal/subreap).
			code, err := subreap.Run(os.Args[2:])
			if err != nil {
				fmt.Fprintf(os.Stderr, "subreap: %v\n", err)
			}
			os.Exit(code)
		case "__ptyhold":
			// Hidden: the per-session ConPTY holder that owns the shell so hot
			// restart can swap the agent underneath it (Windows-only; see
			// internal/pty/holder_windows.go).
			if len(os.Args) < 4 {
				os.Exit(2)
			}
			// Optional trailing "<cols> <rows> <cursorRow> <cursorCol>": what
			// the agent measured about its console before spawning us, so the
			// pseudo console is built at the right size and starts below what
			// is already on screen instead of clearing it. Anything missing or
			// unparsable degrades to the 80x24 default with no cursor
			// inheritance — the pre-3.0.13 behaviour.
			var opts pty.HolderOpts
			dim := func(i int) uint16 {
				if i >= len(os.Args) {
					return 0
				}
				v, err := strconv.Atoi(os.Args[i])
				if err != nil || v <= 0 || v > math.MaxUint16 {
					return 0
				}
				return uint16(v)
			}
			opts.Cols, opts.Rows = dim(4), dim(5)
			opts.CursorRow, opts.CursorCol = dim(6), dim(7)
			if err := pty.RunHolder(os.Args[2], os.Args[3], opts); err != nil {
				fmt.Fprintf(os.Stderr, "ptyhold: %v\n", err)
				os.Exit(1)
			}
			return
		case "__engine-check":
			// Hidden: start the terminal engine, write a line into it and
			// read the screen back. build-app.sh runs it in the signed app:
			// the hardened runtime kills a build that may not run the
			// engine's compiled code, on its first session.
			t, err := vtwasm.New(80, 24, 100)
			if err == nil {
				_, err = t.Write([]byte("reminal\r\n"))
			}
			if err == nil {
				var scr string
				if scr, err = t.Screen(); err == nil && !strings.Contains(scr, "reminal") {
					err = fmt.Errorf("the screen does not show what was written")
				}
				t.Close()
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "engine-check: %v\n", err)
				os.Exit(1)
			}
			fmt.Println("engine ok")
			return
		case "relay":
			port := ""
			if len(os.Args) > 2 {
				port = os.Args[2]
			}
			if err := client.RunRelay(port); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "version", "-v", "--version":
			if len(os.Args) > 2 && os.Args[2] == "--json" {
				// What an upgrade asks a downloaded build before installing it
				// — which releases it follows — and a stable shape for scripts.
				out, _ := json.Marshal(map[string]string{
					"version": version, "channel": updater.ChannelName(),
					"commit": commit, "built": buildDate,
					"os": runtime.GOOS, "arch": runtime.GOARCH,
					// What a daemon re-exec'd onto this build may hand it
					// (client.execDaemonInPlace).
					"handover": "dirhost-lock-fd",
				})
				fmt.Println(string(out))
			} else if len(os.Args) > 2 && (os.Args[2] == "--verbose" || os.Args[2] == "-v") {
				printVersionInfo()
			} else {
				fmt.Println(version)
			}
			return
		case "upgrade":
			// Default: upgrade this machine. --machine <id|name> upgrades one you
			// own; --all-owned-machines upgrades the whole fleet (this machine last,
			// since upgrading ourselves re-execs the process running the fan-out).
			sc, serr := parseMachineScopeStrict(os.Args[2:])
			if errors.Is(serr, errScopeHelp) {
				fmt.Println("usage: reminal upgrade " + scopeUsage)
				return
			}
			if serr != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", serr)
				os.Exit(1)
			}
			var uerr error
			switch {
			case sc.allOwned:
				uerr = runUpgradeAllOwned()
			case strings.TrimSpace(sc.selector) != "":
				uerr = runUpgradeOnMachineSel(sc.selector)
			default:
				_, uerr = runUpgradeLocal()
			}
			if uerr != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", uerr)
				os.Exit(1)
			}
			return
		case "info":
			jsonOut, all, withQR, ports := false, false, false, false
			arg := ""
			for _, a := range os.Args[2:] {
				switch {
				case a == "--json" || a == "-j":
					jsonOut = true
				case a == "--all" || a == "-a":
					all = true
				case a == "--qr":
					withQR = true
				case a == "--ports":
					ports = true
				case !strings.HasPrefix(a, "-") && arg == "":
					arg = a
				}
			}
			if err := runInfo(arg, jsonOut, all, withQR, ports); err != nil {
				fmt.Fprintf(os.Stderr, "%v\n", err)
				os.Exit(1)
			}
			return
		case "doctor":
			if len(os.Args) > 2 && os.Args[2] == "--repair-key" {
				if err := client.RepairAtRestKey(); err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
					os.Exit(1)
				}
				return
			}
			if err := client.Doctor(version); err != nil {
				os.Exit(1)
			}
			return
		case "permissions", "permission":
			// If an older `reminal upgrade` left us a loose binary, heal into the
			// bundle first (and re-exec) — otherwise EnsurePermissions can only report
			// "this build isn't a bundle". This is the command users run right after
			// upgrading, so it must complete the upgrade, not dead-end.
			selfHealBundle()
			// macOS: surface all three TCC prompts (Screen Recording, Accessibility,
			// Automation) for the reminal.app identity so one grant of each covers
			// background ("+") sessions too.
			if err := client.EnsurePermissions(); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "__request-permissions":
			// Hidden: runs INSIDE the LaunchServices-launched reminal.app (see
			// `reminal permissions`) to trigger the TCC prompt(s) as sh.reminal. An
			// optional arg (screen|accessibility|automation) triggers just that one so
			// the guided flow can request them one at a time; no arg does all three.
			which := ""
			if len(os.Args) > 2 {
				which = os.Args[2]
			}
			_ = client.RequestPermission(which)
			return
		case "browser":
			// The browser_* tools from a session's shell (browser_cli.go).
			if err := runBrowserCLI(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "mcp":
			// Stdio MCP server. Speaks JSON-RPC on stdout, so nothing else may
			// print there — errors go to stderr and a non-zero exit.
			if err := runMCP(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "integrate":
			if err := runIntegrate(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "hook":
			// Hidden. The callback an integrated agent's lifecycle hook fires to
			// report its attention state (see `reminal integrate`).
			if err := runHook(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "settings":
			if err := runSettings(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "qr":
			arg := ""
			for _, a := range os.Args[2:] {
				if !strings.HasPrefix(a, "-") && arg == "" {
					arg = a
				}
			}
			if err := runQR(arg); err != nil {
				fmt.Fprintf(os.Stderr, "%v\n", err)
				os.Exit(1)
			}
			return
		case "completion":
			shell := ""
			if len(os.Args) > 2 {
				shell = os.Args[2]
			}
			if shell == "" {
				fmt.Fprintln(os.Stderr, "usage: reminal completion <bash|zsh|fish|powershell>")
				os.Exit(1)
			}
			if err := client.Completion(shell); err != nil {
				os.Exit(1)
			}
			return
		case "__complete":
			// Hidden helper the generated shell-completion scripts call to
			// list session id/name/port candidates for `attach`/`kill`/etc.
			// Best-effort and silent — completion must never print errors.
			client.CompleteSessions()
			return
		case "__complete-machines":
			// Hidden helper: owned-machine name/id candidates for `--machine`.
			client.CompleteMachines()
			return
		case "daemon":
			// `daemon --install` is in the help (messages tell a person to
			// run it when the background service is not running); the rest
			// is not. The always-on directory host: keeps an owned machine
			// reachable (listable + "+"-spawnable) even with no live session.
			// Installed as a login service when an owner is enrolled (see
			// runAddOwner); not a user-facing command. `--install`/`--uninstall`
			// manage that service; bare `daemon` runs the host in the foreground.
			if err := runDaemon(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "connect":
			if len(os.Args) < 3 {
				fmt.Fprintln(os.Stderr, "usage: reminal connect <session-id-or-url> [pin] [--owner]")
				os.Exit(1)
			}
			target := ""
			pinArg := ""
			owner := false
			for _, a := range os.Args[2:] {
				switch {
				case a == "--owner":
					owner = true
				case target == "":
					target = a
				case pinArg == "":
					pinArg = a
				}
			}
			if err := runConnect(target, pinArg, owner); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "attach":
			idArg := ""
			if len(os.Args) > 2 && !strings.HasPrefix(os.Args[2], "-") {
				idArg = os.Args[2]
			}
			if err := runAttach(idArg); err != nil {
				if errors.Is(err, errPickCancelled) {
					return // user backed out of the picker — not an error
				}
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "stop":
			idArg := ""
			machine := ""
			machineSeen := false
			yes := false
			for i := 2; i < len(os.Args); i++ {
				a := os.Args[i]
				switch {
				case a == "-y" || a == "--yes":
					yes = true
				case a == "--machine" || a == "-machine" || a == "-m":
					machineSeen = true
					if i+1 < len(os.Args) && !strings.HasPrefix(os.Args[i+1], "-") {
						machine = os.Args[i+1]
						i++
					}
				case strings.HasPrefix(a, "--machine="):
					machineSeen = true
					machine = strings.TrimPrefix(a, "--machine=")
				case !strings.HasPrefix(a, "-") && idArg == "":
					idArg = a
				}
			}
			if machineSeen && strings.TrimSpace(machine) == "" {
				fmt.Fprintln(os.Stderr, "error: --machine needs a machine name or id (see reminal machines)")
				os.Exit(1)
			}
			if strings.TrimSpace(machine) != "" {
				// A session on another machine can only be ended from afar (there's
				// no remote "keep the shell, stop broadcasting"), so --machine routes
				// stop to the same terminate as kill. On THIS machine it still does a
				// real local stop (runStop).
				if err := runKillOnMachine(idArg, machine, yes, runStop); err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
					os.Exit(1)
				}
				return
			}
			if err := runStop(idArg, yes); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "send":
			if len(os.Args) < 3 {
				fmt.Fprintln(os.Stderr, "usage: reminal send <file>")
				os.Exit(1)
			}
			if err := runSend(os.Args[2]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "copy":
			if err := runCopyCmd(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "paste":
			if err := runPasteCmd(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "request-secret":
			// Ask the person, in reminal, for a key the agent never sees
			// (requestsecret.go).
			requestSecretMain()
			return
		case "notify":
			if len(os.Args) < 3 {
				fmt.Fprintln(os.Stderr, "usage: reminal notify <message>")
				os.Exit(1)
			}
			msg := strings.Join(os.Args[2:], " ")
			if err := runNotify(msg); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "connections":
			if err := runConnections(); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "new":
			// Name may be given as `reminal new <name>` (positional) or
			// `reminal new --name <name>` / `--name=<name>`. First non-flag
			// arg wins for the positional form. `--machine <id|name>` starts the
			// session on another machine you own instead of this one; `--cwd`
			// picks the shell's starting directory (here or remote).
			name, machine, cwd := "", "", ""
			machineSeen := false
			for i := 2; i < len(os.Args); i++ {
				a := os.Args[i]
				switch {
				case a == "--name" || a == "-name":
					// Guard like --machine/--cwd: don't let a following flag become
					// the name (so `new --name --machine box` errors on the empty
					// --machine value instead of naming the session "--machine").
					if i+1 < len(os.Args) && !strings.HasPrefix(os.Args[i+1], "-") {
						name = os.Args[i+1]
						i++
					}
				case strings.HasPrefix(a, "--name="):
					name = strings.TrimPrefix(a, "--name=")
				case strings.HasPrefix(a, "-name="):
					name = strings.TrimPrefix(a, "-name=")
				case a == "--machine" || a == "-machine" || a == "-m":
					machineSeen = true
					// Only consume the next arg as the value if it isn't itself a
					// flag — so `--machine --cwd x` doesn't swallow `--cwd`, and a
					// bare `--machine` at the end is caught as a missing value.
					if i+1 < len(os.Args) && !strings.HasPrefix(os.Args[i+1], "-") {
						machine = os.Args[i+1]
						i++
					}
				case strings.HasPrefix(a, "--machine="):
					machineSeen = true
					machine = strings.TrimPrefix(a, "--machine=")
				case a == "--cwd":
					if i+1 < len(os.Args) && !strings.HasPrefix(os.Args[i+1], "-") {
						cwd = os.Args[i+1]
						i++
					}
				case strings.HasPrefix(a, "--cwd="):
					cwd = strings.TrimPrefix(a, "--cwd=")
				case !strings.HasPrefix(a, "-") && name == "":
					name = a
				}
			}
			if machineSeen && strings.TrimSpace(machine) == "" {
				fmt.Fprintln(os.Stderr, "error: --machine needs a machine name or id (see reminal machines)")
				os.Exit(1)
			}
			if strings.TrimSpace(machine) != "" {
				// Spawn on another owned machine over its directory channel.
				if err := runNewOnMachine(name, machine, cwd); err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
					os.Exit(1)
				}
				return
			}
			// Heal a loose post-upgrade install into the bundle first — a "+"
			// background session needs the daemon the bundle carries.
			selfHealBundle()
			if err := runNew(name, cwd); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "list", "ls":
			if err := runList(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "prune":
			idle := 30 * time.Minute
			yes := false
			parseIdle := func(s string) time.Duration {
				d, derr := parseDuration(s)
				if derr != nil {
					fmt.Fprintf(os.Stderr, "reminal prune: %v\n", derr)
					os.Exit(2)
				}
				return d
			}
			for i := 2; i < len(os.Args); i++ {
				a := os.Args[i]
				switch {
				case a == "-y" || a == "--yes":
					yes = true
				case a == "--idle":
					if i+1 < len(os.Args) {
						idle = parseIdle(os.Args[i+1])
						i++
					}
				case strings.HasPrefix(a, "--idle="):
					idle = parseIdle(strings.TrimPrefix(a, "--idle="))
				case !strings.HasPrefix(a, "-"):
					// Positional shorthand: `reminal prune 12h`, `reminal prune 1d`.
					idle = parseIdle(a)
				}
			}
			if err := runPrune(idle, yes); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "rename":
			target, newName, help, perr := parseRenameArgs(os.Args[2:])
			if help {
				fmt.Println("usage: reminal rename [id|name] <new-name>")
				fmt.Println("  Gives a session a new name. Inside a session, just: reminal rename <new-name>")
				return
			}
			if perr != nil {
				fmt.Fprintln(os.Stderr, "usage: reminal rename [id|name] <new-name>")
				fmt.Fprintln(os.Stderr, "  inside a session, just: reminal rename <new-name>")
				os.Exit(2)
			}
			if err := runRename(target, newName); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "repin":
			// reminal repin            the session you are in
			// reminal repin <id|name>  one session
			// reminal repin --all      every session on this machine
			var target string
			all := false
			for _, a := range os.Args[2:] {
				switch {
				case a == "--all" || a == "-a":
					all = true
				case a == "-h" || a == "--help":
					fmt.Println("usage: reminal repin [id|name] [--all]")
					fmt.Println("  Gives a session a new PIN. The old PIN and any link made with it stop working;")
					fmt.Println("  devices that own this machine keep connecting without one.")
					return
				case !strings.HasPrefix(a, "-") && target == "":
					target = a
				default:
					fmt.Fprintln(os.Stderr, "usage: reminal repin [id|name] [--all]")
					os.Exit(2)
				}
			}
			if all && target != "" {
				fmt.Fprintln(os.Stderr, "error: give a session or --all, not both")
				os.Exit(2)
			}
			var rerr error
			if all {
				rerr = runRepinAll()
			} else {
				rerr = runRepin(target)
			}
			if rerr != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", rerr)
				os.Exit(1)
			}
			return
		case "restart":
			// --machine <id|name> / --all-owned-machines restart the sessions on
			// machines you own, over their owner directory channel. Checked first:
			// the local flags below mean "which session on THIS machine".
			if sc, serr := parseMachineScope(os.Args[2:]); errors.Is(serr, errScopeHelp) {
				fmt.Println("usage: reminal restart [id|name] [--all] " + scopeUsage)
				return
			} else if serr != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", serr)
				os.Exit(1)
			} else if sc.remote() {
				var rerr error
				if sc.allOwned {
					rerr = runRestartAllOwned()
				} else {
					rerr = runRestartOnMachineSel(sc.selector)
				}
				if rerr != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", rerr)
					os.Exit(1)
				}
				return
			}
			// No arg → the current/active session. An id|name → that session.
			// --all → every shell session (handy after `reminal upgrade` to
			// roll the whole machine onto the new binary at once).
			target := ""
			all := false
			for _, a := range os.Args[2:] {
				switch a {
				case "-a", "--all":
					all = true
				default:
					if !strings.HasPrefix(a, "-") && target == "" {
						target = a
					}
				}
			}
			var rerr error
			if all {
				rerr = runRestartAll()
			} else {
				rerr = runRestart(target)
			}
			if rerr != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", rerr)
				os.Exit(1)
			}
			return
		case "expose":
			port, public, name, perr := parseExposeArgs(os.Args[2:])
			if perr != nil {
				fmt.Fprintln(os.Stderr, "reminal expose: "+perr.Error())
				os.Exit(2)
			}
			if err := runExpose(port, public, name); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "kill":
			idArg := ""
			machine := ""
			machineSeen := false
			yes := false
			for i := 2; i < len(os.Args); i++ {
				a := os.Args[i]
				switch {
				case a == "-y" || a == "--yes":
					yes = true
				case a == "--machine" || a == "-machine" || a == "-m":
					machineSeen = true
					if i+1 < len(os.Args) && !strings.HasPrefix(os.Args[i+1], "-") {
						machine = os.Args[i+1]
						i++
					}
				case strings.HasPrefix(a, "--machine="):
					machineSeen = true
					machine = strings.TrimPrefix(a, "--machine=")
				case !strings.HasPrefix(a, "-") && idArg == "":
					idArg = a
				}
			}
			if machineSeen && strings.TrimSpace(machine) == "" {
				fmt.Fprintln(os.Stderr, "error: --machine needs a machine name or id (see reminal machines)")
				os.Exit(1)
			}
			if strings.TrimSpace(machine) != "" {
				if err := runKillOnMachine(idArg, machine, yes, runKill); err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
					os.Exit(1)
				}
				return
			}
			if err := runKill(idArg, yes); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "sleep", "wake", "keep-awake":
			run := map[string]func([]string) error{"sleep": runSleep, "wake": runWake, "keep-awake": runKeepAwake}[os.Args[1]]
			if err := run(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "own":
			if err := runOwn(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "add":
			if len(os.Args) >= 3 && os.Args[2] == "owner" {
				if err := runAddOwner(os.Args[3:]); err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
					os.Exit(1)
				}
				return
			}
			fmt.Fprintln(os.Stderr, "usage: reminal add owner <id> [--label <name>] [-y]")
			os.Exit(1)
			return
		case "restore":
			if err := runRestore(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "issues":
			if err := runIssues(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "owners":
			if err := runOwners(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "machines":
			if err := runMachines(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		case "help", "-h", "--help":
			printHelp()
			return
		}
		// Anything that looks like a subcommand attempt (doesn't start
		// with "-") but didn't match any case is a typo. Bailing here
		// prevents the silent fall-through to agent mode that would
		// spawn a second agent on top of an existing one.
		if !strings.HasPrefix(os.Args[1], "-") {
			fmt.Fprintf(os.Stderr, "reminal: unknown command %q\nRun `reminal help` for available commands.\n", os.Args[1])
			os.Exit(2)
		}
	}

	connect := flag.String("connect", "", "session ID or full relay URL to connect to (URL may include #p=PIN)")
	pin := flag.String("pin", "", "PIN for the remote session (prompted if omitted)")
	ownerConnect := flag.Bool("owner", false, "connect PIN-free as an enrolled owner device")
	verbose := flag.Bool("v", false, "verbose mode — append raw error detail to status lines (same as REMINAL_DEBUG=1)")
	verboseLong := flag.Bool("verbose", false, "alias for -v")
	name := flag.String("name", "", "human-friendly label for this session, shown in `reminal list` and usable in place of the ID")
	headless := flag.Bool("headless", false, "run without owning the host terminal — for spawned background sessions; users normally invoke this via `reminal new`")
	handshakeFD := flag.Int("handshake-fd", 0, "fd inherited from `reminal new` for the credentials handshake (internal, Unix)")
	handshakeAddr := flag.String("handshake-addr", "", "loopback address to report the credentials handshake to (internal, Windows)")
	exposeHeadless := flag.Bool("expose-headless", false, "run as a headless port-forwarder; users normally invoke this via `reminal expose <port>`")
	exposePort := flag.Int("expose-port", 0, "local TCP port to forward (used with --expose-headless)")
	exposePublic := flag.Bool("expose-public", false, "skip PIN gate on the port forward (used with --expose-headless)")
	exposeName := flag.String("expose-name", "", "human-friendly name for the port forward (used with --expose-headless)")
	flag.Parse()

	if *verbose || *verboseLong {
		os.Setenv("REMINAL_DEBUG", "1")
	}

	// Headless port-forwarder path. Like the shell --headless path
	// below, but spins up a Tunnel instead of an Agent. Internal flag —
	// users invoke this indirectly via `reminal expose <port>`.
	if *exposeHeadless {
		tun, err := client.NewTunnel(client.TunnelOptions{
			Port:          *exposePort,
			Public:        *exposePublic,
			Name:          *exposeName,
			HandshakeFD:   *handshakeFD,
			HandshakeAddr: *handshakeAddr,
			Version:       version,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		if err := tun.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Headless agent path: skip the upgrade prompt + the
	// "already-running, attach?" prompt — neither makes sense for a
	// detached background child. Run the agent directly.
	if *headless {
		// The detached child has no argv we control, so `reminal new` passes
		// the name via REMINAL_NEW_NAME (see client.Spawn). Fall back to the
		// --name flag for a directly-invoked `reminal --headless --name`.
		hlName := *name
		if hlName == "" {
			hlName = os.Getenv("REMINAL_NEW_NAME")
		}
		// This session's, not its shell's: a `reminal new` run in it must not
		// carry the name on.
		_ = os.Unsetenv("REMINAL_NEW_NAME")
		opts := client.AgentOptions{Headless: true, HandshakeFD: *handshakeFD, HandshakeAddr: *handshakeAddr, Name: hlName}
		// Started by `reminal restore`: the session comes back as itself.
		if id := client.RestoreEnvID(); id != "" {
			st, plan, err := client.LoadRestoreState(id)
			if err != nil {
				// Its standard error goes nowhere: kept where its restore is told.
				session.LogEnded(id, "restored and did not start: %v (pid %d)", err, os.Getpid())
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			opts.Resume, opts.RestorePlan = st, plan
			client.StartMark("load") // its restore record and scrollback read
		}
		agent, err := client.NewAgentWith(version, opts)
		if err != nil {
			if id := client.RestoreEnvID(); id != "" {
				session.LogEnded(id, "restored and did not start: %v (pid %d)", err, os.Getpid())
			}
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		client.StartMark("agent") // made: its keys, its socket, its shell to come
		// Keep the Host panel's "a newer version is available" answer current.
		// Quiet and non-applying — see updater.RefreshAvailable. Without it a
		// machine that only ever runs background sessions never populates the
		// version cache, so the panel can never offer the upgrade.
		updater.StartAvailableRefresh(version)
		keepawake.ReapOrphans() // clean up any inhibitors a previous (hot-restarted) incarnation leaked
		stopKeepAwake := keepawake.Start()
		defer stopKeepAwake()
		if err := agent.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Offer to upgrade if a newer release is available. Runs before we hand
	// stdin off to the PTY (agent) or raw mode (viewer); silently no-ops on
	// dev builds, brew-managed installs, network failures, or cache hits.
	updater.CheckAndPromptOnStart(version)

	if *connect != "" {
		if err := runConnect(*connect, *pin, *ownerConnect); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Running `reminal` from inside a reminal-broadcast shell would cause
	// an output feedback loop — the PTY echoes the agent's banner, which
	// pumpPTY broadcasts, which the viewer renders, which… etc.
	// Refuse + point at the obvious fix. Other "already running" cases
	// are allowed: `reminal` always starts a fresh foreground session,
	// and `reminal new` is for explicit background spawns.
	if inside := os.Getenv("REMINAL_SESSION"); inside != "" {
		if _, err := session.ReadActiveByID(inside); err == nil {
			fmt.Fprintf(os.Stderr,
				"You're already inside reminal session %s (this shell IS the shared shell).\n", inside)
			fmt.Fprintln(os.Stderr, "  To stop this session:    reminal stop")
			fmt.Fprintln(os.Stderr, "  To see join info / QR:   reminal info")
			fmt.Fprintln(os.Stderr, "  To create another one:   reminal new")
			os.Exit(2)
		}
	}

	// darwin self-heal: if an older `reminal upgrade` left us a loose binary,
	// re-materialize the app bundle + daemon and re-exec from it. One-shot.
	selfHealBundle()

	agent, err := client.NewAgentWith(version, client.AgentOptions{Name: *name})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	// Said before the session takes the terminal.
	sayLocalSocketsProblem()
	keepawake.ReapOrphans() // clean up any inhibitors a previous (hot-restarted) incarnation leaked
	stopKeepAwake := keepawake.Start()
	defer stopKeepAwake()
	if err := agent.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

type helpRow struct{ cmd, desc string }

// printHelp renders the CLI help styled and reflowed to the terminal width: a
// two-column command/description table when there's room, or the description
// stacked under each command on narrow terminals — so it never wraps into an
// unreadable jumble in an 80- or 40-column window. Piped (non-TTY) output is
// plain text at an 80-column assumption.
func printHelp() {
	w := helpWidth()
	tag := wrapText("reminal — remote terminal access from any browser or terminal", w)
	fmt.Println(cBold("reminal") + cDim(strings.TrimPrefix(tag[0], "reminal")))
	for _, ln := range tag[1:] {
		fmt.Println(cDim(ln))
	}
	fmt.Println()

	helpTable(w, "Commands", helpCommands)

	helpTable(w, "Environment", []helpRow{
		{"REMINAL_RELAY", "Relay WebSocket URL (overrides any build default)"},
		{"REMINAL_WEB", "Web UI URL (overrides any build default)"},
		{"REMINAL_LOCAL", "Set to 1 to use a localhost relay (with reminal relay)"},
		{"REMINAL_NO_KEEP_AWAKE", "Set to 1 to let the host sleep while reminal runs"},
		{"REMINAL_DEBUG", "Set to 1 to append raw error detail to status lines"},
		{"SHELL", "Shell to run (default: $SHELL, then zsh / bash / sh)"},
	})

	helpProse(w, "Security", "Each session needs a random 8-char id + 8-digit PIN, and terminal traffic is end-to-end encrypted — the relay can't read it. Inside a connect, local Ctrl+C goes to the remote shell; press Ctrl-] to disconnect the viewer cleanly (the host agent keeps running).")
	helpProse(w, "Naming", "Name a session (reminal new deploy) and use the name anywhere an id works — attach / kill / stop accept an exact id, an exact name, a unique id prefix, or a unique substring of the name / cwd / title.")

	helpTable(w, "Examples", []helpRow{
		{"reminal new deploy", "named background session"},
		{"reminal new --machine away", "start a session on another machine you own (see reminal machines)"},
		{"reminal attach deploy", "attach to it by name"},
		{"reminal list ~/project", "filter by working directory"},
		{"reminal connect ABC12345 482916", "connect with id + pin"},
		{"reminal machines", "every machine you own, at a glance"},
	})

	fmt.Println(cDim("Bug reports + feature requests: https://github.com/harshalgajjar/Reminal/issues"))
}

// helpCommands is the Commands table printHelp shows, and the source the
// per-command usage guard (asksHelp / commandUsage in main) prints one row
// from when a command that does not read -h/--help itself is given one.
var helpCommands = []helpRow{
	{"reminal [--name <name>]", "Share this terminal (works out of the box)"},
	{"reminal new [name] [--machine <id|name>]", "Spawn a detached background session — here, or on a machine you own"},
	{"reminal expose <port> [--public] [--name <name>]", "Forward a local HTTP port to a public URL (PIN-protected by default)"},
	{"reminal list [filter] [-v]", "List sessions, recent-first; filter by id/name/cwd/title (--idle/--viewers/--headless)"},
	{"reminal prune [dur] [-y]", "Kill idle, unwatched shell sessions (default idle 30m+; e.g. 12h, 1d, 2w)"},
	{"reminal connect <session|url> [pin]", "Connect to a remote session (PIN prompted if omitted)"},
	{"reminal attach [id|name]", "Re-connect to a local session as a viewer (no arg -> interactive picker)"},
	{"reminal rename [id|name] <name>", "Rename a running session (inside one, just: reminal rename <name>)"},
	{"reminal own", "Print this device's owner id to paste into 'add owner' on a machine"},
	{"reminal add owner <id> [--label <n>]", "Enroll a device as an owner of this machine (needs sudo; asks to confirm, -y skips)"},
	{"reminal owners [rename|revoke|restore]", "List and manage this machine's owner devices"},
	{"reminal machines [rename <id> <name>]", "List every machine you own and its live sessions"},
	{"reminal stop [id|name|port] [-y]", "Stop the reminal layer — your shell/server keeps running"},
	{"reminal kill [id|name] [--machine <id|name>] [-y]", "Fully terminate a shell session — here or on a machine you own (irreversible)"},
	{"reminal restore [id|name|--all]", "Bring back sessions a restart ended: same id and PIN, scrollback, agent resumed"},
	{"reminal sleep <id|name> [--anyway]", "End a session's processes and free their memory; it wakes as itself (same link, PIN, conversation)"},
	{"reminal wake <id|name>", "Wake a sleeping session (opening, attaching to or typing into it wakes it too)"},
	{"reminal keep-awake <id|name> [--off]", "Keep a session from being put to sleep"},
	{"reminal send <file>", "Push a file to every connected viewer (web auto-downloads)"},
	{"reminal copy [--ttl <dur>] [-f] <file|folder>", "Offer a file or folder for pickup elsewhere; prints a one-time code"},
	{"reminal paste <code> [dest]", "Fetch a file offered by 'reminal copy' (default dest: .)"},
	{"reminal notify <message>", "Push a notification to viewers (browser notification on web)"},
	{"reminal request-secret --name N --why W (--to-file P | --to-cmd -- CMD...)", "Ask the person in reminal for a key that goes to a file or a command, never to you"},
	{"reminal connections", "List currently attached viewers with connect time"},
	{"reminal info [id|name] [--qr|--json]", "Show connect details (ID/PIN/URL/QR)"},
	{"reminal qr [id|name]", "Print just the join QR"},
	{"reminal doctor", "Self-diagnostic: version, relay reachability, terminal, shell"},
	{"reminal settings", "Open the settings page (e.g. keep this Mac unlocked)"},
	{"reminal completion <bash|zsh|fish|powershell>", "Print a shell completion script"},
	{"reminal upgrade [--machine <id|name>|--all-owned-machines]", "Upgrade to the latest release, here or on machines you own"},
	{"reminal restart [--all] [--machine <id|name>|--all-owned-machines]", "Hot-swap the running agent(s) onto the latest binary"},
	{"reminal daemon --install", "Install and start reminal's background service for this user"},
	{"reminal repin [id|name] [--all]", "Give session(s) a new PIN; the old PIN and links stop working"},
	{"reminal version [--verbose]", "Print version (--verbose adds build date / commit)"},
	{"reminal help", "Show this help"},
}

// guardHelp lists the commands that do not read -h/--help themselves. Without
// this guard such a flag would be dropped and the command would run on the
// current session (e.g. "reminal sleep --help" would put it to sleep at once).
// Commands that already answer help (repin, restart, upgrade, expose,
// integrate, mcp, hook, browser, permissions, request-secret) are not listed.
var guardHelp = map[string]bool{
	"stop": true, "kill": true, "sleep": true, "wake": true, "keep-awake": true,
	"prune": true, "new": true, "send": true, "notify": true, "copy": true,
	"paste": true, "connections": true, "list": true, "ls": true,
	"attach": true, "connect": true, "info": true, "qr": true, "own": true,
	"owners": true, "machines": true, "restore": true, "add": true,
	"doctor": true, "settings": true, "completion": true, "daemon": true,
}

// asksHelp reports whether args (a command's own arguments) hold -h or --help
// before any "--" (what follows "--" is another program's arguments).
func asksHelp(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-h" || a == "--help" {
			return true
		}
	}
	return false
}

// commandUsage returns the Commands help rows for cmd, matched by the first
// word after "reminal " (so "sleep" picks "reminal sleep …"). "ls" is an alias
// for "list".
func commandUsage(cmd string) []helpRow {
	if cmd == "ls" {
		cmd = "list"
	}
	var rows []helpRow
	for _, r := range helpCommands {
		f := strings.Fields(r.cmd)
		if len(f) >= 2 && f[0] == "reminal" && f[1] == cmd {
			rows = append(rows, r)
		}
	}
	return rows
}

// helpWidth is the terminal width to reflow help to, or 80 when output isn't a
// terminal (piped) or the size is unknown.
func helpWidth() int {
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 20 {
		return w
	}
	return 80
}

// wrapText word-wraps s to at most w columns without splitting words. Always
// returns at least one line.
func wrapText(s string, w int) []string {
	if w < 8 {
		w = 8
	}
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	lines := []string{}
	cur := words[0]
	for _, word := range words[1:] {
		if len([]rune(cur))+1+len([]rune(word)) <= w {
			cur += " " + word
		} else {
			lines = append(lines, cur)
			cur = word
		}
	}
	return append(lines, cur)
}

// helpTable prints a titled command/description table. Two columns when the
// description column can start with room to spare; otherwise the description is
// stacked (wrapped) under each bold command.
func helpTable(width int, title string, rows []helpRow) {
	fmt.Println(cBold(title))
	maxCmd := 0
	for _, r := range rows {
		if l := len([]rune(r.cmd)); l > maxCmd {
			maxCmd = l
		}
	}
	const indent, gap = 2, 2
	descCol := indent + maxCmd + gap
	twoCol := descCol+28 <= width
	for _, r := range rows {
		if twoCol {
			pad := strings.Repeat(" ", maxCmd-len([]rune(r.cmd)))
			lines := wrapText(r.desc, width-descCol)
			fmt.Println(strings.Repeat(" ", indent) + cBold(r.cmd) + pad + strings.Repeat(" ", gap) + cDim(lines[0]))
			for _, ln := range lines[1:] {
				fmt.Println(strings.Repeat(" ", descCol) + cDim(ln))
			}
		} else {
			fmt.Println(strings.Repeat(" ", indent) + cBold(r.cmd))
			for _, ln := range wrapText(r.desc, width-indent-2) {
				fmt.Println(strings.Repeat(" ", indent+2) + cDim(ln))
			}
		}
	}
	fmt.Println()
}

// helpProse prints a titled, word-wrapped paragraph.
func helpProse(width int, title, body string) {
	fmt.Println(cBold(title))
	for _, ln := range wrapText(body, width-2) {
		fmt.Println("  " + cDim(ln))
	}
	fmt.Println()
}

// selfHealBundle re-materializes the reminal.app bundle when we're running as a
// loose darwin release binary — the state an OLDER version's `reminal upgrade`
// leaves behind (it extracts the inner binary loose, stripping the sh.reminal
// identity + always-on daemon). It installs THIS exact version's bundle, ensures
// the daemon, and re-execs from the bundle so the command the user actually ran
// (`reminal`, `reminal permissions`, …) continues under the correct identity.
// No-op once bundled, on non-darwin, and for dev builds. Called from the entry
// points a user hits right after upgrading, so the upgrade completes instead of
// dead-ending on "this build isn't a bundle".
func selfHealBundle() {
	newBin, healed := updater.EnsureBundleInstalled(version)
	if !healed {
		return
	}
	client.EnsureDaemonInstalled(version)
	if err := execReplace(newBin); err != nil {
		fmt.Fprintln(os.Stderr, "reminal: installed the app bundle — please re-run your command.")
		os.Exit(0)
	}
}

// printVersionInfo prints a multi-line build-detail block — version,
// build date, commit, Go version, OS/arch — for bug reports and CI logs.
// Triggered by `reminal version --verbose`.
func printVersionInfo() {
	fmt.Printf("reminal %s\n", version)
	fmt.Printf("  channel: %s\n", updater.ChannelName())
	fmt.Printf("  built:   %s\n", buildDate)
	fmt.Printf("  commit:  %s\n", commit)
	fmt.Printf("  go:      %s\n", runtime.Version())
	fmt.Printf("  os/arch: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Println("  bugs:    https://github.com/harshalgajjar/Reminal/issues")
}

// runConnections asks the local agent for its live viewer list and prints
// a short human-readable table: total count + each viewer's connect age.
// The list is best-effort (the relay only sends count deltas, so the
// agent can't perfectly identify which viewer left when one disconnects).
func runConnections() error {
	a, err := resolveActive("")
	if err != nil {
		return err
	}
	payload, err := sendControl(a.PID, "connections")
	if err != nil {
		return err
	}
	var stamps []time.Time
	if err := json.Unmarshal([]byte(payload), &stamps); err != nil {
		return fmt.Errorf("parse agent reply: %w", err)
	}
	if len(stamps) == 0 {
		fmt.Printf("Session %s has no viewers attached.\n", a.ID)
		return nil
	}
	noun := "viewer"
	if len(stamps) != 1 {
		noun = "viewers"
	}
	fmt.Printf("Session %s · %d %s attached:\n", a.ID, len(stamps), noun)
	now := time.Now()
	for _, t := range stamps {
		age := now.Sub(t).Round(time.Second)
		fmt.Printf("  · joined %v ago (at %s)\n", age, t.Format("15:04:05"))
	}
	return nil
}

// runNotify fires a one-shot notification to every connected viewer. Useful
// at the tail of a long pipeline so a phone-toting user gets pinged:
//
//	$ make build && reminal notify "build done"
func runNotify(message string) error {
	if strings.TrimSpace(message) == "" {
		return errors.New("message required")
	}
	a, err := resolveActive("")
	if err != nil {
		return err
	}
	// Control socket protocol is line-delimited: the agent reads up to
	// the first '\n'. Any embedded newline would silently truncate the
	// message ("build failed\nsee log" → just "build failed"). Collapse
	// CR/LF runs into a single " · " separator so multi-line messages
	// stay legible without breaking the wire format.
	flat := strings.Join(strings.FieldsFunc(message, func(r rune) bool {
		return r == '\n' || r == '\r'
	}), " · ")
	_, err = sendControl(a.PID, "notify "+flat)
	return err
}

// sendControl is the shared dial-and-send helper for the agent's Unix
// control socket. Used by every `reminal <verb>` that needs the agent to
// take action. Returns the payload after "ok " on success, "" if the
// reply is just "ok\n", or an error if the reply starts with "error:".
//
// An optional timeout bounds the exchange. Most verbs want no deadline — a
// `reminal send` of a large file legitimately takes a while — but anything on
// the path to killing a session needs one: a hung agent still has a listening
// socket, so the dial succeeds and the read would otherwise block forever,
// letting an unresponsive agent refuse its own termination.
func sendControl(pid int, cmd string, timeout ...time.Duration) (string, error) {
	// Dialled with no deadline of its own, as before; the exchange is bounded
	// below. (A session run as the session user: its socket checked as its.)
	conn, err := client.DialControl(pid, 0)
	if err != nil {
		return "", fmt.Errorf("connect to agent: %w", err)
	}
	defer conn.Close()
	if len(timeout) > 0 && timeout[0] > 0 {
		_ = conn.SetDeadline(time.Now().Add(timeout[0]))
	}
	if _, err := fmt.Fprintln(conn, cmd); err != nil {
		return "", err
	}
	reply, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		// Sent: a session slow to answer still does it (client.NoAnswerError).
		var wait time.Duration
		if len(timeout) > 0 {
			wait = timeout[0]
		}
		return "", client.NoAnswerFrom(err, "the session", wait)
	}
	reply = strings.TrimRight(reply, "\r\n")
	switch {
	case reply == "ok":
		return "", nil
	case strings.HasPrefix(reply, "ok "):
		return strings.TrimPrefix(reply, "ok "), nil
	default:
		return "", fmt.Errorf("agent: %s", strings.TrimSpace(strings.TrimPrefix(reply, "error:")))
	}
}

// runCopyCmd implements `reminal copy [--ttl <dur>] [--foreground] <file|folder>`.
// By default it forks a detached holder so the shell isn't blocked;
// --foreground (-f) keeps the offer in this terminal. --__hold/--handshake-fd
// are internal flags the detached holder is re-invoked with.
func runCopyCmd(args []string) error {
	ttl := client.DefaultCopyTTL
	var path string
	foreground := false
	hold := false
	archive := ""
	handshakeFD := 0
	handshakeAddr := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--ttl" && i+1 < len(args):
			d, err := time.ParseDuration(args[i+1])
			if err != nil {
				return fmt.Errorf("bad --ttl %q: %w", args[i+1], err)
			}
			ttl = d
			i++
		case strings.HasPrefix(a, "--ttl="):
			d, err := time.ParseDuration(strings.TrimPrefix(a, "--ttl="))
			if err != nil {
				return fmt.Errorf("bad --ttl: %w", err)
			}
			ttl = d
		case a == "--foreground" || a == "-f":
			foreground = true
		case a == "--__hold":
			hold = true
		case a == "--__archive" && i+1 < len(args):
			archive = args[i+1]
			i++
		case a == "--handshake-fd" && i+1 < len(args):
			handshakeFD = client.ParseHandshakeFD(args[i : i+2])
			i++
		case a == "--handshake-addr" && i+1 < len(args):
			handshakeAddr = args[i+1]
			i++
		case !strings.HasPrefix(a, "-") && path == "":
			path = a
		}
	}
	if path == "" {
		return errors.New("usage: reminal copy [--ttl <dur>] [--foreground] <file|folder>")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	switch {
	case hold:
		return client.RunCopyHold(abs, archive, ttl, handshakeFD, handshakeAddr)
	case foreground:
		return client.RunCopy(abs, ttl)
	default:
		return client.RunCopyBackground(abs, ttl)
	}
}

// runPasteCmd implements `reminal paste <code> [destination]`.
func runPasteCmd(args []string) error {
	var code, dest string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if code == "" {
			code = a
		} else if dest == "" {
			dest = a
		}
	}
	if code == "" {
		return errors.New("usage: reminal paste <code> [destination]")
	}
	return client.RunPaste(code, dest)
}

// runSend connects to the local agent's control socket and asks it to
// broadcast the given file to every connected viewer as a TypeDownload
// message. The file is read by the AGENT (not this process), so the path
// must be valid from the agent's working directory perspective — which is
// guaranteed when invoked from inside the shared shell.
func runSend(path string) error {
	a, err := resolveActive("")
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if _, err := os.Stat(abs); err != nil {
		return err
	}
	// Control socket protocol is line-delimited; an embedded newline
	// in the path would be silently truncated by the agent, then
	// fail with a confusing "no such file" referring to the
	// truncated prefix. Reject upfront with a clear error.
	if strings.ContainsAny(abs, "\n\r") {
		return fmt.Errorf("path contains control characters (rename the file or use a symlink): %q", abs)
	}
	if _, err := sendControl(a.PID, "send "+abs); err != nil {
		return err
	}
	fmt.Printf("Sent %s to viewers.\n", filepath.Base(abs))
	return nil
}

// resolveActive picks a target session from the supplied arg, which may
// be either a session ID, a port number (for port-forwards), or empty.
// Resolution order when no arg is given:
//  1. REMINAL_SESSION env var (set by the agent inside the shared shell
//     — "this terminal" is the most natural default for any command
//     typed at the host's own prompt).
//  2. The single running session if there's exactly one.
//  3. Otherwise: print the list and require the caller to disambiguate
//     so `reminal stop`/`kill`/`attach` never silently target the
//     wrong agent.
func resolveActive(arg string) (*session.Active, error) {
	arg = strings.TrimSpace(arg)
	all, err := session.ReadAllActive()
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		if err := asleepErr(arg); err != nil {
			return nil, err
		}
		return nil, errors.New("no active reminal session on this machine — start one with `reminal`, `reminal new`, or `reminal expose <port>`")
	}
	if arg != "" {
		// All-digit arg → look up by port (for port-forwards).
		if isAllDigits(arg) {
			var port int
			if _, err := fmt.Sscanf(arg, "%d", &port); err == nil {
				for i := range all {
					if all[i].IsPort() && all[i].Port == port {
						return &all[i], nil
					}
				}
				return nil, fmt.Errorf("no port forward on port %d (running: %s)", port, joinIDs(all))
			}
		}
		// Resolution precedence, most-specific first. Exact ID stays at the
		// top so every existing `reminal attach/kill/stop <ID>` keeps working
		// unchanged; name / prefix / substring are pure fallbacks layered
		// underneath. Each fallback tier must match exactly one session — an
		// ambiguous match errors with the candidates rather than guessing.
		upper := strings.ToUpper(arg)
		for i := range all {
			if all[i].ID == upper {
				return &all[i], nil // 1. exact ID (case-insensitive)
			}
		}
		if m := matchSessions(all, func(a session.Active) bool {
			return a.Name != "" && strings.EqualFold(a.Name, arg)
		}); len(m) == 1 {
			return m[0], nil // 2. exact name
		} else if len(m) > 1 {
			return nil, fmt.Errorf("%q matches multiple sessions by name: %s", arg, describeMatches(m))
		}
		if m := matchSessions(all, func(a session.Active) bool {
			return strings.HasPrefix(a.ID, upper)
		}); len(m) == 1 {
			return m[0], nil // 3. unique ID prefix
		} else if len(m) > 1 {
			return nil, fmt.Errorf("id prefix %q is ambiguous: %s", arg, describeMatches(m))
		}
		lower := strings.ToLower(arg)
		if m := matchSessions(all, func(a session.Active) bool {
			return strings.Contains(strings.ToLower(a.Name), lower) ||
				strings.Contains(strings.ToLower(a.Cwd), lower) ||
				strings.Contains(strings.ToLower(a.Title), lower)
		}); len(m) == 1 {
			return m[0], nil // 4. unique substring of name / cwd / title
		} else if len(m) > 1 {
			return nil, fmt.Errorf("%q matches multiple sessions: %s", arg, describeMatches(m))
		}
		if err := asleepErr(arg); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("no active session matching %q (running: %s)", arg, joinIDs(all))
	}
	if inside := strings.ToUpper(strings.TrimSpace(os.Getenv("REMINAL_SESSION"))); inside != "" {
		for i := range all {
			if all[i].ID == inside {
				return &all[i], nil
			}
		}
	}
	if len(all) == 1 {
		return &all[0], nil
	}
	return nil, fmt.Errorf("multiple sessions running — pick one (%s)", joinIDs(all))
}

// asleepErr says the session arg names is asleep, and how to wake it, when
// one asleep is what it names (findSleeper); nil otherwise. A command that
// works on a session awake says so, never "no session".
func asleepErr(arg string) error {
	if r := findSleeper(arg); r != nil {
		return fmt.Errorf("%s is asleep · reminal wake %s first", r.ID, r.ID)
	}
	return nil
}

// matchSessions returns pointers to the elements of all satisfying pred,
// preserving order. Pointers index into the caller's slice, so the result
// stays valid as long as all does.
func matchSessions(all []session.Active, pred func(session.Active) bool) []*session.Active {
	var out []*session.Active
	for i := range all {
		if pred(all[i]) {
			out = append(out, &all[i])
		}
	}
	return out
}

// describeMatches formats ambiguous-match candidates as "ID (name)" so the
// error tells the user exactly what to disambiguate between.
func describeMatches(m []*session.Active) string {
	parts := make([]string, len(m))
	for i, a := range m {
		if a.Name != "" {
			parts[i] = fmt.Sprintf("%s (%s)", a.ID, a.Name)
		} else {
			parts[i] = a.ID
		}
	}
	return strings.Join(parts, ", ")
}

func joinIDs(all []session.Active) string {
	ids := make([]string, len(all))
	for i, a := range all {
		if a.IsPort() {
			ids[i] = fmt.Sprintf("%s (port %d)", a.ID, a.Port)
		} else {
			ids[i] = a.ID
		}
	}
	return strings.Join(ids, ", ")
}

// sessionIDLike is the shape of a session or forward id.
var sessionIDLike = regexp.MustCompile(`^[A-Za-z0-9]{8}$`)

// resolveStopTarget is what `reminal stop` acts on. With --yes and an
// argument shaped like an id, that id and nothing else: no name, prefix or
// folder match, so a script stopping something that has already gone can't
// stop a different session instead.
func resolveStopTarget(arg string, yes bool) (*session.Active, error) {
	arg = strings.TrimSpace(arg)
	if !yes || !sessionIDLike.MatchString(arg) {
		return resolveActive(arg)
	}
	all, err := session.ReadAllActive()
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == strings.ToUpper(arg) {
			return &all[i], nil
		}
	}
	return nil, fmt.Errorf("no session or port forward with id %s", strings.ToUpper(arg))
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// runStop tells the agent running on this machine to stop broadcasting to
// the relay (closes the WS, clears active record, kicks any viewers) while
// keeping its PTY pumps alive — the host's terminal continues working as a
// plain local shell. Useful when you've returned to your laptop and don't
// need the remote-share open anymore but want to keep the shell session.
//
// Always prints the consequences before acting so the user doesn't trigger
// a viewer disconnect by mistake. `-y` skips the "press Enter to continue"
// gate for scripting.
func runStop(idArg string, yes bool) error {
	a, err := resolveStopTarget(idArg, yes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("no active reminal session to stop")
		}
		return err
	}

	// Port forwards: tearing down the relay layer IS the whole job —
	// there's nothing for the user's underlying server to "keep running"
	// from our perspective. SIGTERM the tunnel process; it'll clean up
	// its own active record.
	if a.IsPort() {
		fmt.Printf("\n  This will stop the public proxy to localhost:%d.\n", a.Port)
		fmt.Printf("    · The URL %s stops working immediately.\n", a.OpenURL)
		fmt.Printf("    · Your localhost:%d server keeps running — nothing is killed.\n", a.Port)
		fmt.Printf("    · You can re-expose anytime with: %s\n", exposeCommandFor(a))
		fmt.Println()
		if !yes && term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Print("  Press Enter to continue, Ctrl-C to cancel: ")
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		}
		session.LogSent(a.ID, a.PID, "terminate", "its exposure was stopped")
		if err := proc.Terminate(a.PID); err != nil && !errors.Is(err, proc.ErrGone) {
			return fmt.Errorf("signal PID %d: %w", a.PID, err)
		}
		// The tunnel's own SIGTERM handler clears the record on Unix; Windows
		// termination is abrupt (no handler runs), so clear it here too —
		// idempotent either way.
		_ = session.ClearActive(a.ID)
		fmt.Printf("  Stopped port-forward %s (port %d, PID %d).\n", a.ID, a.Port, a.PID)
		return nil
	}

	// Shell sessions: SIGUSR1 = pause broadcasting, keep the shell alive.
	fmt.Printf("\n  This will pause session %s.\n", a.ID)
	if a.Viewers > 0 {
		fmt.Printf("    · %d connected viewer(s) will be disconnected.\n", a.Viewers)
	} else {
		fmt.Println("    · No viewers are currently attached.")
	}
	if a.Headless {
		fmt.Println("    · The shell keeps running in the background — nothing is killed, no work is lost.")
		fmt.Printf("    · Resume with: `reminal kill %s` to fully end it, or leave it paused.\n", a.ID)
	} else {
		fmt.Println("    · The local shell keeps running — nothing is killed, no work is lost.")
		fmt.Println("    · The session ID and PIN stop accepting new viewers until you start a fresh `reminal`.")
	}
	fmt.Println()
	if !yes && term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Print("  Press Enter to continue, Ctrl-C to cancel: ")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	}
	session.LogSent(a.ID, a.PID, "pause", "asked to stop sharing it (its shell goes on)")
	if err := pauseAgent(a.PID); err != nil {
		return fmt.Errorf("pause PID %d: %w", a.PID, err)
	}
	fmt.Printf("  Stopped session %s (PID %d).\n", a.ID, a.PID)
	return nil
}

// runAttach finds an agent running on this machine and connects to it as
// a viewer using its recorded session ID and PIN. With multiple sessions
// running, an explicit id is required.
func runAttach(idArg string) error {
	if idArg == "" {
		// No target: resolve unambiguously if we can (single session, or
		// we're inside one). Otherwise, with several shell sessions and a
		// TTY, offer the interactive picker instead of erroring.
		if a, err := resolveActive(""); err == nil {
			return attachTo(a)
		}
		all, lerr := session.ReadAllActive()
		if lerr != nil {
			return lerr
		}
		shells := matchSessions(all, func(a session.Active) bool { return !a.IsPort() })
		if len(shells) > 1 && term.IsTerminal(int(os.Stdin.Fd())) {
			picked, perr := pickSession(shells)
			if perr != nil {
				return perr
			}
			return attachTo(picked)
		}
		// Fall through to the original (helpful) error from resolveActive.
		_, err := resolveActive("")
		return err
	}
	// Asleep: woken, then attached to (a terminal attaching is a person at it).
	if err := wakeToUse(idArg); err != nil {
		return err
	}
	a, err := resolveActive(idArg)
	if err != nil {
		return err
	}
	return attachTo(a)
}

// attachTo connects to a resolved session as a viewer, after guarding the two
// cases that can't work: attaching to a port-forward (no shell to drive) and
// attaching to the session whose shell we're currently sitting in (would loop
// the viewer's output back through the PTY).
func attachTo(a *session.Active) error {
	if a.IsPort() {
		return fmt.Errorf("session %s is a port forward (port %d), not a shell — nothing to attach to", a.ID, a.Port)
	}
	if os.Getenv("REMINAL_SESSION") == a.ID {
		return fmt.Errorf("already inside session %s — attaching would loop viewer output back through the PTY; open a different terminal first", a.ID)
	}
	return client.Connect(a.ID, a.PIN)
}

// runRename changes a running session's display name in place, via the agent's
// control socket. We can't just edit the active record from here — the agent
// owns it and rewrites it on viewer/activity changes, which would clobber a
// direct file edit. The agent persists the new name itself once told.
//
// idArg "" targets the current session (the one whose shell we're in, or the
// errRenameUsage means `reminal rename` was called with no name, or with a
// single argument that is an option rather than a name.
var errRenameUsage = errors.New("rename: a new name is needed")

// parseRenameArgs reads `reminal rename`'s arguments. One argument is the
// current session's new name; two or more are a session id/name and its new
// name (the rest joined, so multi-word names need no quotes). help is true for
// -h or --help anywhere. A lone argument that starts with "-" (other than the
// help flags) is a usage error, so `reminal rename --help` shows help instead
// of renaming the session to "--help"; a name that really starts with "-" can
// still be given in the two-argument form.
func parseRenameArgs(args []string) (target, newName string, help bool, err error) {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			return "", "", true, nil
		}
	}
	switch {
	case len(args) == 0:
		return "", "", false, errRenameUsage
	case len(args) == 1:
		if strings.HasPrefix(args[0], "-") {
			return "", "", false, errRenameUsage
		}
		return "", args[0], false, nil // current session
	default:
		return args[0], strings.Join(args[1:], " "), false, nil
	}
}

// only one running) — the no-id form used from inside a session, especially on
// mobile. A non-empty idArg uses the usual id/name/prefix/substring resolution.
func runRename(idArg, newName string) error {
	newName = strings.TrimSpace(newName)
	// The control protocol is newline-delimited; keep the name on one line.
	newName = strings.NewReplacer("\n", " ", "\r", " ").Replace(newName)
	if newName == "" {
		return errors.New("new name cannot be empty")
	}
	a, err := resolveActive(idArg)
	if err != nil {
		if idArg == "" {
			// No id given and we couldn't infer one (run from outside any
			// session with several running). Point at the explicit form.
			return fmt.Errorf("%w — run from inside the session, or name it explicitly: reminal rename <id|name> %q", err, newName)
		}
		return err
	}
	if a.IsPort() {
		return fmt.Errorf("session %s is a port forward — rename is for shell sessions only", a.ID)
	}
	if _, err := sendControl(a.PID, "rename "+newName); err != nil {
		return fmt.Errorf("ask agent to rename: %w", err)
	}
	fmt.Printf("Renamed %s → %q\n", a.ID, newName)
	return nil
}

// runRestart asks one agent to hot-swap into the binary that's currently on
// disk, preserving its PTY (and thus the shell + running processes) plus
// session ID/PIN. Used after `reminal upgrade` so the upgrade actually takes
// effect on the running agent without needing physical access to kill +
// relaunch it. arg selects the session (empty → the current/active one).
func runRestart(arg string) error {
	a, err := resolveActive(arg)
	if err != nil {
		return err
	}
	if a.IsPort() {
		// Hot-swap the forward in place (same id, PIN and public URL).
		if hint := portRestartHint(a); hint != "" {
			return fmt.Errorf("%s", hint)
		}
		if err := client.RestartPortForward(a.PID); err != nil {
			return fmt.Errorf("restart port forward %s (port %d): %w", a.ID, a.Port, err)
		}
		fmt.Printf("  restarted %s (port %d)\n", a.ID, a.Port)
		return nil
	}
	wait, err := sendControl(a.PID, "restart")
	if err != nil {
		return fmt.Errorf("ask agent to restart: %w", err)
	}
	if wait != "" {
		// Held by background work in the session: it restarts on its own
		// once that is over (an older session answers a bare "ok").
		fmt.Printf("Session %s: %s.\n", a.ID, wait)
		return nil
	}
	fmt.Printf("Asked reminal (PID %d, session %s) to hot-restart. Viewers will briefly disconnect.\n", a.PID, a.ID)
	return nil
}

// repinOne asks one shell session for a new PIN and waits for it to take
// effect. The session answers before it restarts, so success is only known
// once its record shows a different PIN.
func repinOne(a *session.Active) (string, error) {
	if _, err := sendControl(a.PID, "repin"); err != nil {
		if strings.Contains(err.Error(), "unknown command") {
			return "", fmt.Errorf("this session is running an older reminal — run `reminal restart %s` first, then try again", a.ID)
		}
		return "", err
	}
	return newPINOf(a)
}

// newPINOf waits for session a, restarting with a new PIN, to come back with it.
func newPINOf(a *session.Active) (string, error) {
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
		all, err := session.ReadAllActive()
		if err != nil {
			continue
		}
		for i := range all {
			if all[i].ID == a.ID && all[i].PIN != "" && all[i].PIN != a.PIN {
				return all[i].PIN, nil
			}
		}
	}
	return "", errors.New("the session did not come back with a new PIN — check `reminal info " + a.ID + "`")
}

func repinLabel(a *session.Active) string {
	if a.Name != "" {
		return fmt.Sprintf("%s (%s)", a.Name, a.ID)
	}
	return a.ID
}

// runRepin gives one session a new PIN.
func runRepin(arg string) error {
	a, err := resolveActive(arg)
	if err != nil {
		if arg == "" {
			return fmt.Errorf("%w — run from inside the session, name one (reminal repin <id|name>), or use --all", err)
		}
		return err
	}
	if a.IsPort() {
		return fmt.Errorf("%s is a port forward — to change its PIN, run `reminal stop %d` then `%s`", a.ID, a.Port, exposeCommandFor(a))
	}
	current := strings.ToUpper(strings.TrimSpace(os.Getenv("REMINAL_SESSION")))
	if a.ID == current {
		// Restarting the session this command runs in can cut the command
		// off before it prints anything; say where the new PIN will be.
		fmt.Printf("Changing the PIN of this session (%s). Viewers briefly disconnect; see the new one with `reminal info`.\n", a.ID)
	}
	pin, err := repinOne(a)
	if err != nil {
		return fmt.Errorf("%s: %w", repinLabel(a), err)
	}
	fmt.Printf("  %s  new PIN %s\n", repinLabel(a), pin)
	fmt.Println("The old PIN and any link made with it no longer work. Devices still enrolled as owners of this machine reconnect on their own.")
	return nil
}

// runRepinAll gives every shell session on this machine a new PIN. Like
// runRestartAll, the session it is run from goes last.
func runRepinAll() error {
	all, err := session.ReadAllActive()
	if err != nil {
		return err
	}
	current := strings.ToUpper(strings.TrimSpace(os.Getenv("REMINAL_SESSION")))
	var self *session.Active
	var ok, skipped, failed int
	do := func(a *session.Active) {
		pin, err := repinOne(a)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  %-24s failed: %v\n", repinLabel(a), err)
			failed++
			return
		}
		fmt.Printf("  %-24s new PIN %s\n", repinLabel(a), pin)
		ok++
	}
	for i := range all {
		a := &all[i]
		switch {
		case a.IsPort():
			skipped++
		case current != "" && a.ID == current:
			self = a
		default:
			do(a)
		}
	}
	if self != nil {
		do(self)
	}
	if ok == 0 && failed == 0 {
		return errors.New("no active reminal sessions on this machine")
	}
	msg := fmt.Sprintf("Changed the PIN of %d session(s)", ok)
	if skipped > 0 {
		msg += fmt.Sprintf(" (skipped %d port forward(s) — re-expose those to change theirs)", skipped)
	}
	fmt.Println(msg + ". Old PINs and links no longer work; devices still enrolled as owners of this machine reconnect on their own.")
	if failed > 0 {
		return fmt.Errorf("%d session(s) kept their old PIN", failed)
	}
	return nil
}

// runRestartAll hot-restarts every shell session on the machine, so a single
// command rolls the whole box onto the freshly-upgraded binary. Port forwards
// are skipped (they have no PTY to preserve). Best-effort: a failure on one
// session is reported but doesn't stop the rest.
// portRestartHint returns a non-empty message when a port forward must NOT be
// signalled to restart: a forward whose record carries no version predates
// in-place hot-swap, and a signal to it means shutdown, not restart — so we'd
// silently kill the URL. Tell the user to re-expose instead. A hot-swap-capable
// forward (version set) returns "".
func portRestartHint(a *session.Active) string {
	if a.Version == "" {
		return fmt.Sprintf("this forward predates in-place restart — run `reminal stop %d` then `%s` to move it onto the new version", a.Port, exposeCommandFor(a))
	}
	return ""
}

func runRestartAll() error {
	all, err := session.ReadAllActive()
	if err != nil {
		return err
	}
	daemonInstalled := client.DaemonServiceInstalled()
	if len(all) == 0 && !daemonInstalled {
		return errors.New("no active reminal sessions on this machine")
	}
	// Refresh the background host too — it runs independently of any terminal (so
	// it can't cut this command off) and, being a hidden service, would otherwise
	// be the one thing left on the old binary after an upgrade. No-op if absent.
	if daemonInstalled {
		if err := client.RestartDaemonService(); err != nil {
			fmt.Fprintf(os.Stderr, "  background host  failed: %v\n", err)
		} else {
			fmt.Println("  restarted background host")
		}
	}
	// The session we're being run from must be restarted LAST: hot-restarting it
	// re-execs the agent our own terminal is attached to, which cuts this command
	// off mid-loop — so any session after it in the list would silently miss its
	// restart. Defer it to the end (after the summary prints) so every other
	// session is done first.
	current := strings.ToUpper(strings.TrimSpace(os.Getenv("REMINAL_SESSION")))
	var self *session.Active
	var ok, skipped, failed, waiting int
	restart := func(a *session.Active) {
		label := a.ID
		if a.Name != "" {
			label = fmt.Sprintf("%s (%s)", a.Name, a.ID)
		}
		wait, err := sendControl(a.PID, "restart")
		if err != nil {
			fmt.Fprintf(os.Stderr, "  %-24s failed: %v\n", label, err)
			failed++
			return
		}
		if wait != "" {
			fmt.Printf("  %s: %s\n", label, wait)
			waiting++
			return
		}
		fmt.Printf("  restarted %s\n", label)
		ok++
	}
	for i := range all {
		a := &all[i]
		if a.IsPort() {
			// A forward hot-swaps in place (same id, PIN and public URL) so it
			// picks up the new binary too — otherwise `upgrade` + `restart --all`
			// left every running forward on the old code, and the user saw no
			// change. Unsupported on Windows: say so rather than skip silently.
			if hint := portRestartHint(a); hint != "" {
				fmt.Fprintf(os.Stderr, "  %-24s port %d: %s\n", a.ID, a.Port, hint)
				skipped++
				continue
			}
			if err := client.RestartPortForward(a.PID); err != nil {
				fmt.Fprintf(os.Stderr, "  %-24s port %d: %v\n", a.ID, a.Port, err)
				skipped++
				continue
			}
			fmt.Printf("  restarted %s (port %d)\n", a.ID, a.Port)
			ok++
			continue
		}
		if current != "" && a.ID == current {
			self = a
			continue
		}
		restart(a)
	}
	if self != nil {
		ok++ // count it now; the restart below may cut us off before we can print
		fmt.Printf("  restarted %s (this session, last)\n", self.ID)
	}
	// When only the background host was refreshed (no shell sessions), the line
	// above already said so — don't tack on a confusing "0 session(s)" summary.
	if ok > 0 || skipped > 0 {
		msg := fmt.Sprintf("Hot-restarted %d session(s)", ok)
		if skipped > 0 {
			msg += fmt.Sprintf(" (skipped %d port forward(s))", skipped)
		}
		fmt.Println(msg + ". Viewers briefly disconnect.")
	}
	if waiting > 0 {
		fmt.Printf("%d session(s) wait for background jobs to finish and restart by themselves after.\n", waiting)
	}
	if self != nil {
		// Held by background work, this one answers instead of restarting.
		if wait, _ := sendControl(self.PID, "restart"); wait != "" {
			fmt.Printf("  %s (this session): %s\n", self.ID, wait)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d session(s) could not be restarted", failed)
	}
	return nil
}

// runExpose spawns a detached port-forwarder for the given local port
// and prints the public URL + PIN + QR in the calling terminal. Refuses
// to double-spawn for a port that's already exposed.
// exposeCommandFor is the command that re-creates this forward, name and all.
// Printing a bare `reminal expose <port>` when the forward had a name tells
// someone to rebuild it as something it was not, and the name is the part they
// would not notice losing until they went looking for it in the list.
func exposeCommandFor(a *session.Active) string {
	cmd := fmt.Sprintf("reminal expose %d", a.Port)
	if a.Name != "" {
		cmd += fmt.Sprintf(" --name %q", a.Name)
	}
	return cmd
}

// parseExposeArgs reads `reminal expose <port> [--public] [--name <name>]`.
//
// A name is what a person calls the thing on that port — "Quarterly report"
// rather than "port :8080" — so it is taken whole, spaces and all, in either
// --name X or --name=X form.
func parseExposeArgs(args []string) (port int, public bool, name string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--public":
			public = true
		case a == "--name" || a == "-name":
			if i+1 >= len(args) {
				return 0, false, "", fmt.Errorf("--name needs a name, e.g. --name \"Quarterly report\"")
			}
			i++
			name = args[i]
		case strings.HasPrefix(a, "--name="), strings.HasPrefix(a, "-name="):
			name = a[strings.Index(a, "=")+1:]
		case strings.HasPrefix(a, "-"):
			return 0, false, "", fmt.Errorf("unknown option %q", a)
		default:
			if port != 0 {
				return 0, false, "", fmt.Errorf("more than one port given (%d and %q)", port, a)
			}
			// Parse the WHOLE token. Sscanf's %d stops at the first non-digit
			// and still reports success, so "8080abc" used to silently expose
			// port 8080 — a mistyped port quietly forwarding something other
			// than what was typed. The range is checked here too: NewTunnel
			// rejects it in the spawned child, whose stderr goes to /dev/null,
			// so the user only saw "read handshake: EOF" with no mention of
			// the port.
			n, aerr := strconv.Atoi(a)
			if aerr != nil || n <= 0 || n > 65535 {
				return 0, false, "", fmt.Errorf("%q is not a valid port number (expected 1-65535)", a)
			}
			port = n
		}
	}
	if port == 0 {
		return 0, false, "", fmt.Errorf(`needs a port — e.g. reminal expose 8080 --name "Quarterly report"`)
	}
	return port, public, name, nil
}

func runExpose(port int, public bool, name string) error {
	if existing, err := session.ReadActiveByPort(port); err == nil {
		// A port forward with no PIN is the public share; an empty PIN is the
		// only thing that distinguishes it in the record.
		existingPublic := existing.PIN == ""
		// Refuse to hand back the public link when a PIN-guarded share was
		// asked for: silently returning the open URL (exit 0) let a caller pass
		// it on as protected when anyone with the link can reach the port.
		if existingPublic && !public {
			return fmt.Errorf("port %d is already exposed publicly, with no PIN: %s\n"+
				"To expose it with a PIN instead, stop it first: reminal stop %d  (then re-run reminal expose %d)",
				port, existing.OpenURL, port, port)
		}
		already := "exposed"
		if existingPublic {
			already = "exposed publicly"
		}
		fmt.Printf("Port %d is already %s: %s\n", port, already, existing.OpenURL)
		fmt.Printf("To replace it: reminal stop %d  (then re-run reminal expose %d)\n", port, port)
		return nil
	}
	sp, err := client.SpawnTunnel(port, public, name)
	if err != nil {
		return err
	}
	client.PrintSpawnedTunnel(sp, port, public, version)
	return nil
}

// runNew spawns a fresh headless reminal in the background and prints
// its credentials in the calling terminal. Behaves exactly like opening
// a new terminal and typing `reminal` — except the shell runs detached,
// so killing this terminal doesn't kill the session.
func runNew(name, cwd string) error {
	if os.Getenv("REMINAL_NEW_NESTED") == "1" {
		return errors.New("refusing to spawn from inside another reminal new — protection against runaway recursion")
	}
	// A new session alive and still connecting to the relay past the first
	// 15 s is waited for (spawnwait.go): said once, so the wait is not silent.
	client.SpawnSlowNote = func(string) { fmt.Fprintln(os.Stderr, "  "+client.SpawnSlowWords) }
	sp, err := client.Spawn(name, cwd)
	if err != nil {
		return err
	}
	client.PrintSpawned(sp, name, version)
	sayLocalSocketsProblem()
	return nil
}

// sayLocalSocketsProblem says, on this command's own output, when a session
// started now has no local sockets (client.LocalSocketsProblem): the session
// says so only on its own terminal, which `reminal new` never shows.
func sayLocalSocketsProblem() {
	if p := client.LocalSocketsProblem(); p != "" {
		fmt.Fprintf(os.Stderr, "  %s %s\n", cRed("!"), p)
	}
}

// runList prints the running reminal agents on this host, recent-first, one
// line each (name · id · mode · idle · viewers · cwd/title). An optional
// substring argument filters by id/name/cwd/title; --idle/--viewers/--headless
// narrow by state; --verbose adds the join URL + PIN under each row.
// stateCol is the width of the activity-state column every row is laid out
// around — the one budget the narrow layout must not exceed.
const stateCol = 12

// narrowStateWithBackground folds a count of still-running background work
// (shells, monitors, …; listBackground) into the state word, for terminals
// too narrow to carry it in a column of its own.
//
// Only when it still fits: padCol pads but never truncates, so "logged out ·1"
// or "needs you ·12" would push the row past its budget and wrap on the phone
// this layout exists for. The count is worth knowing; the row keeping its
// width is the promise.
func narrowStateWithBackground(state string, n int) string {
	if n <= 0 {
		return state
	}
	if withCount := fmt.Sprintf("%s ·%d", state, n); visLen(withCount) <= stateCol {
		return withCount
	}
	return state
}

func runList(args []string) error {
	verbose := false
	onlyIdle, onlyViewers, onlyHeadless := false, false, false
	filter := ""
	for _, a := range args {
		switch {
		case a == "-v" || a == "--verbose":
			verbose = true
		case a == "--idle":
			onlyIdle = true
		case a == "--viewers":
			onlyViewers = true
		case a == "--headless":
			onlyHeadless = true
		case !strings.HasPrefix(a, "-") && filter == "":
			filter = a
		}
	}

	all, err := session.ReadAllActive()
	if err != nil {
		return err
	}
	now := time.Now()
	currentID := strings.ToUpper(strings.TrimSpace(os.Getenv("REMINAL_SESSION")))

	// Filter, then sort recent-first. We sort a local copy rather than
	// changing session.ReadAllActive's stable oldest-first order, which other
	// callers (ReadActive, port lookup) rely on.
	lower := strings.ToLower(filter)
	rows := make([]session.Active, 0, len(all))
	for _, a := range all {
		if onlyHeadless && !a.Headless {
			continue
		}
		if onlyViewers && a.Viewers == 0 {
			continue
		}
		if onlyIdle && (a.IsPort() || a.Viewers > 0) {
			continue
		}
		if lower != "" && !strings.Contains(strings.ToLower(a.ID), lower) &&
			!strings.Contains(strings.ToLower(a.Name), lower) &&
			!strings.Contains(strings.ToLower(a.Cwd), lower) &&
			!strings.Contains(strings.ToLower(a.Title), lower) {
			continue
		}
		rows = append(rows, a)
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].LastActive().After(rows[j].LastActive())
	})

	// Pull the session you're in out of the table — it renders on its own line
	// above, so the table's colors are only ever about the OTHER sessions and
	// "current" never has to share the green with "done".
	var curRow *session.Active
	if currentID != "" {
		for i := range rows {
			if rows[i].ID == currentID {
				c := rows[i]
				curRow = &c
				rows = append(rows[:i], rows[i+1:]...)
				break
			}
		}
	}

	if len(rows) == 0 && curRow == nil {
		if printSleepers(lower) > 0 {
			return nil // none running; the ones asleep are listed
		}
		if len(all) == 0 {
			fmt.Println("No reminal sessions running. Start one with:")
			fmt.Println("  reminal                # share this terminal")
			fmt.Println("  reminal new [name]     # share a background terminal")
			fmt.Println("  reminal expose <port>  # share a local HTTP port")
		} else {
			fmt.Printf("No sessions match (%d running — drop the filter or run `reminal list`).\n", len(all))
		}
		return nil
	}

	// Terminal width drives responsive truncation so rows never wrap. Fall back
	// to 80 when stdout isn't a terminal (piped) — there, nothing wraps anyway.
	width := 80
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 20 {
		width = w
	}

	// Pre-compute the name column width so rows line up. Unnamed sessions show a
	// dim "—" so the column never collapses. Cap it tighter on narrow terminals
	// so the id/state columns still fit.
	// On a phone-width terminal, drop the project tail so rows fit.
	narrow := width < 76
	// Give the name every column the row can spare instead of a fixed cap — the
	// name is what you actually read, and on a phone the id/state columns are
	// narrow, so most of the width belongs to the name. Reserve the fixed columns
	// (dot 2 + gap 2 + id 8 + gap 2 + state 12 + margin 1 = 25) and, on wider
	// terminals, some room for the project column.
	nameCap := width - 25
	if !narrow {
		nameCap -= 16
	}
	if nameCap < 8 {
		nameCap = 8
	}
	if nameCap > 32 {
		nameCap = 32
	}
	nameW := 4
	for _, a := range rows {
		if n := len([]rune(a.Name)); n > nameW {
			nameW = n
		}
	}
	if nameW > nameCap {
		nameW = nameCap
	}

	// One cohesive truecolor (24-bit) palette instead of the terminal's garish
	// 16-color set — all four share a luminance so nothing clashes with the
	// bright "current" anchor. Warm amber wants you, luminous teal is working,
	// soft green is done, and current is a clean vivid green (replacing the raw
	// ANSI green that used to stick out).
	light := terminalIsLight()
	cCurrent := func(s string) string { return sgr(attnColor("current", light), s) }
	cAmber := func(s string) string { return sgr(attnColor("needs", light), s) }
	cCyan := func(s string) string { return sgr(attnColor("working", light), s) }
	cDone := func(s string) string { return sgr(attnColor("done", light), s) }

	// The session you're in, on its own line above the table.
	if curRow != nil {
		nm := curRow.Name
		if nm == "" {
			nm = "this session"
		}
		fmt.Printf("%s%s  %s  %s\n\n",
			attnMarker(curRow.Attn, light), cBold(nm), cDim(curRow.ID), cCurrent("· you're here"))
	}

	switch {
	case len(rows) == 0:
		if printSleepers(lower) == 0 {
			fmt.Println(cDim("  no other sessions."))
		}
		return nil
	case curRow != nil:
		fmt.Printf("%d other session(s):\n\n", len(rows))
	default:
		fmt.Printf("%d session(s):\n\n", len(rows))
	}
	for _, a := range rows {
		var name string
		if a.Name == "" {
			name = cDim("—") + strings.Repeat(" ", max(0, nameW-1))
		} else {
			name = a.Name
			if len([]rune(name)) > nameW {
				name = string([]rune(name)[:nameW-1]) + "…"
			}
			name += strings.Repeat(" ", max(0, nameW-len([]rune(a.Name))))
		}

		// State column — the one word that says what the session wants. Priority:
		// what needs you first (needs you > working), then live/idle. The colored
		// word is the intuitive signal; the left dot mirrors it as a scannable rail.
		var state string
		stateColor := cDim
		// Activity axis — one mutually-exclusive state per session. Watchers are a
		// SEPARATE axis (presence) and render as their own dim marker below, so a
		// working-and-watched session shows both instead of one masking the other.
		switch {
		case a.IsPort():
			state, stateColor = fmt.Sprintf("→ :%d", a.Port), cCurrent
		case a.Attn == "logged-out":
			state, stateColor = "logged out", cAmber
		case a.Attn == "limited":
			state, stateColor = "limited", cAmber
			if !a.ResetsAt.IsZero() {
				state += " until " + a.ResetsAt.Local().Format("15:04")
			}
		case a.Attn == "input":
			state, stateColor = "needs you", cAmber
		case a.Attn == "working":
			state, stateColor = "working", cCyan
		case a.Attn == "done":
			state, stateColor = "done", cDone
		default:
			state = "idle " + humanShort(a.IdleFor(now))
		}
		// Presence marker: dim, orthogonal to activity. Wide terminals only —
		// on a phone the activity state is what matters; watchers can wait.
		// Background work still running (shells, monitors, …) is activity, not
		// presence, so it shows at every width — but a phone has no room for a
		// column of its own. Wide, it sits beside the watcher count, kind by
		// kind; narrow, its count folds into the state word itself, which the
		// state column already has room for. Either way the row stays the width
		// it was.
		var parts []string
		if !a.IsPort() {
			bg, n := listBackground(a)
			if narrow {
				state = narrowStateWithBackground(state, n)
			} else {
				for _, p := range bg {
					parts = append(parts, "· "+p)
				}
			}
		}
		if !narrow && !a.IsPort() && a.Viewers > 0 {
			parts = append(parts, fmt.Sprintf("· %d watching", a.Viewers))
		}
		presence, presenceLen := "", 0
		if len(parts) > 0 {
			txt := strings.Join(parts, " ")
			presence, presenceLen = "  "+cDim(txt), 2+len(txt)
		}

		// Tail: just the project folder name (not the full path, not the sniffed
		// title) — enough to tell two same-named sessions apart without the long
		// path that used to overflow and wrap. Full path/title live in `info`.
		// Dropped entirely on narrow (phone) terminals. Windows or Unix separator.
		proj := a.Cwd
		if i := strings.LastIndexAny(proj, `/\`); i >= 0 {
			proj = proj[i+1:]
		}
		// Fixed prefix: marker(2) + name + 2 + id(8) + 2 + state + a margin.
		reserved := 2 + nameW + 2 + 8 + 2 + stateCol + 1
		tail := ""
		if !narrow {
			if budget := width - reserved - presenceLen; budget >= 6 && proj != "" {
				tail = "  " + cDim(truncate(proj, budget))
			}
		}

		fmt.Printf("%s%s  %s  %s%s%s\n",
			attnMarker(a.Attn, light), name, cBold(a.ID), padCol(state, stateCol, stateColor), presence, tail)
		if verbose {
			fmt.Printf("  %s  %s\n",
				strings.Repeat(" ", nameW), cDim(a.OpenURL+"  ·  PIN "+a.PIN))
		} else if a.IsPort() && a.OpenURL != "" {
			// A shared port is reached by its link, so the list shows it, whole
			// (never truncated: it's there to be copied). The PIN stays in
			// `reminal info <port>` and -v, as it does for shells.
			indent := strings.Repeat(" ", nameW)
			if narrow {
				indent = "" // a phone has no width to spare before a long link
			}
			fmt.Printf("  %s  %s\n", indent, a.OpenURL)
		}
	}
	fmt.Println()
	printSleepers(lower)
	if narrow {
		// Phone width: the wide two-column help wraps into an unreadable mess.
		// Drop the "reminal " prefix (implied) and shorten the hints so each
		// command + gloss fits one line.
		fmt.Println("  " + sgr("2", "by id, name, or prefix:"))
		fmt.Printf("  %-12s %s\n", "attach <id>", sgr("2", "drive it"))
		fmt.Printf("  %-12s %s\n", "kill <id>", sgr("2", "end it"))
		fmt.Printf("  %-12s %s\n", "prune", sgr("2", "clear idle"))
	} else {
		fmt.Println("  " + sgr("2", "Accepts id, name, unique prefix, or substring:"))
		fmt.Println("  reminal attach [id|name]       drive a session (no arg → interactive picker)")
		fmt.Println("  reminal kill   <id|name>       fully terminate a session (destroys the shell)")
		fmt.Println("  reminal prune                  kill idle, unwatched sessions in one go")
	}
	return nil
}

// terminalIsLight best-effort-detects a light terminal background so the
// attention palette can switch to darker, higher-contrast shades (amber/teal/
// green wash out on white). A manual REMINAL_THEME=light|dark wins; otherwise we
// read COLORFGBG (set by some terminals as "fg;…;bg", light bg = 7 or 15).
// Default dark: reminal's own viewer is dark, as are most terminals, and a wrong
// guess there is the costly case.
func terminalIsLight() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("REMINAL_THEME"))) {
	case "light":
		return true
	case "dark":
		return false
	}
	// Inside a reminal session the viewer is dark, and an OSC query would round-
	// trip over the network (adding latency to every `list`) — so skip it and use
	// dark. A local terminal (no REMINAL_SESSION) is where we actually query.
	if os.Getenv("REMINAL_SESSION") != "" {
		return false
	}
	// Ask the terminal for its actual background (OSC 11). This is the only thing
	// that works on Terminal.app / iTerm, which don't set COLORFGBG. Falls through
	// on no reply (unsupported terminal) to the env hint below, then dark.
	if light, ok := queryTerminalBGLight(); ok {
		return light
	}
	if fgbg := os.Getenv("COLORFGBG"); fgbg != "" {
		p := strings.Split(fgbg, ";")
		switch p[len(p)-1] {
		case "7", "15":
			return true
		}
	}
	return false
}

// queryTerminalBGLight sends an OSC 11 background-color query and parses the
// reply (`ESC]11;rgb:rrrr/gggg/bbbb`), returning whether the background is light.
// ok is false when there's no usable reply. Requires a real terminal on both
// stdin (to read the reply) and stdout (to send the query).
func queryTerminalBGLight() (light, ok bool) {
	inFd, outFd := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	if !term.IsTerminal(inFd) || !term.IsTerminal(outFd) {
		return false, false
	}
	old, err := term.MakeRaw(inFd)
	if err != nil {
		return false, false
	}
	defer func() { _ = term.Restore(inFd, old) }()

	if _, err := os.Stdout.WriteString("\x1b]11;?\x1b\\"); err != nil {
		return false, false
	}
	// Read the reply with a timeout so an unsupported terminal can't hang us.
	replyCh := make(chan string, 1)
	go func() {
		buf := make([]byte, 0, 64)
		tmp := make([]byte, 32)
		for len(buf) < 128 {
			n, err := os.Stdin.Read(tmp)
			if n > 0 {
				buf = append(buf, tmp[:n]...)
				if strings.ContainsRune(string(buf), '\a') || strings.Contains(string(buf), "\x1b\\") {
					break
				}
			}
			if err != nil {
				break
			}
		}
		replyCh <- string(buf)
	}()
	select {
	case reply := <-replyCh:
		return parseOSC11Light(reply)
	case <-time.After(250 * time.Millisecond):
		return false, false
	}
}

// parseOSC11Light pulls rgb: components out of an OSC 11 reply and decides light
// vs dark by relative luminance. Components may be 1–4 hex digits each.
func parseOSC11Light(reply string) (light, ok bool) {
	i := strings.Index(reply, "rgb:")
	if i < 0 {
		return false, false
	}
	rest := reply[i+4:]
	if j := strings.IndexAny(rest, "\a\x1b"); j >= 0 {
		rest = rest[:j]
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 3 {
		return false, false
	}
	frac := func(s string) (float64, bool) {
		v, err := strconv.ParseUint(strings.TrimSpace(s), 16, 64)
		if err != nil || s == "" {
			return 0, false
		}
		return float64(v) / float64(uint64(1)<<uint(4*len(strings.TrimSpace(s)))-1), true
	}
	r, okR := frac(parts[0])
	g, okG := frac(parts[1])
	b, okB := frac(parts[2])
	if !okR || !okG || !okB {
		return false, false
	}
	return 0.2126*r+0.7152*g+0.0722*b > 0.5, true
}

// attnColor returns the SGR code for an attention role in the shade that reads
// on the current background: luminous on dark, darker on light. Uses 256-color
// (38;5;N), NOT 24-bit truecolor — macOS Terminal.app silently ignores truecolor
// and renders it as default text, and 256-color is universally supported. The
// indices share a brightness level within each theme so the set stays cohesive.
func attnColor(role string, light bool) string {
	switch role {
	case "needs":
		if light {
			return "38;5;130" // dark orange
		}
		return "38;5;214" // amber
	case "working":
		if light {
			return "38;5;30" // deep teal
		}
		return "38;5;80" // teal
	case "done":
		if light {
			return "38;5;29" // sea green
		}
		return "38;5;78" // green
	case "current":
		if light {
			return "38;5;28" // dark green
		}
		return "38;5;77" // green
	}
	return ""
}

// attnMarker is a compact left-gutter status dot for `reminal list` — the rows
// form a quiet status rail down the left edge, color carrying the meaning so the
// mark stays subtle and never wraps: amber = needs you, teal = working, green =
// just finished, blank = an idle shell. It occupies the same two leading columns
// the plain indent used, so it adds no width.
func attnMarker(attn string, light bool) string {
	switch attn {
	case "input", "logged-out", "limited":
		return sgr(attnColor("needs", light), "●") + " "
	case "working":
		return sgr(attnColor("working", light), "●") + " "
	case "done":
		return sgr(attnColor("done", light), "●") + " "
	default:
		return "  "
	}
}

// parseDuration is time.ParseDuration plus day ("d") and week ("w") units,
// which the stdlib doesn't support. Accepts a whole number with a trailing
// d/w (e.g. "1d", "2w") or anything time.ParseDuration handles ("12h", "90m",
// "1h30m"). Used by `reminal prune` so "reminal prune 1d" works.
func parseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("empty duration")
	}
	switch s[len(s)-1] {
	case 'd', 'w':
		n, err := strconv.Atoi(s[:len(s)-1])
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid duration %q (try 30m, 12h, 1d, 2w)", s)
		}
		unit := 24 * time.Hour
		if s[len(s)-1] == 'w' {
			unit = 7 * 24 * time.Hour
		}
		return time.Duration(n) * unit, nil
	default:
		d, err := time.ParseDuration(s)
		if err != nil || d < 0 {
			return 0, fmt.Errorf("invalid duration %q (try 30m, 12h, 1d, 2w)", s)
		}
		return d, nil
	}
}

// runInfo handles `reminal info`. With no target it keeps the original
// env-aware behavior (the session you're in / the lone one). With a target it
// resolves by id/name/prefix/substring and prints that session's full banner.
// With --all it prints connect details for every shell session at once — the
// "iterate all my sessions" path — compact by default, full banner + QR per
// session under --qr. --json emits machine-readable output for any of these.
// With --all --json --ports the list also has each `reminal expose` forward,
// marked "kind": "port", after the shells; tools such as the VS Code
// extension read it. Without --ports it is shells only, as it always was.
func runInfo(arg string, jsonOut, all, withQR, ports bool) error {
	if all {
		allSessions, err := session.ReadAllActive()
		if err != nil {
			return err
		}
		shells := matchSessions(allSessions, func(a session.Active) bool { return !a.IsPort() })
		// recent-first, same ordering as `reminal list`
		sort.Slice(shells, func(i, j int) bool { return shells[i].LastActive().After(shells[j].LastActive()) })
		var forwards []*session.Active
		if ports && jsonOut {
			forwards = matchSessions(allSessions, func(a session.Active) bool { return a.IsPort() })
			sort.Slice(forwards, func(i, j int) bool { return forwards[i].Port < forwards[j].Port })
		}
		if len(shells) == 0 && len(forwards) == 0 {
			fmt.Println("No reminal shell sessions running.")
			return nil
		}
		if jsonOut {
			records := make([]any, 0, len(shells)+len(forwards))
			for _, a := range append(shells, forwards...) {
				records = append(records, client.InfoJSON(a))
			}
			return json.NewEncoder(os.Stdout).Encode(records)
		}
		fmt.Printf("%d session(s):\n", len(shells))
		for _, a := range shells {
			if withQR {
				client.ShowInfoFor(a) // full details + QR
			} else {
				client.ShowInfoDetails(a) // full details, no QR
			}
		}
		if !withQR {
			fmt.Println("  Add --qr to include a scannable code under each, or `reminal qr <id|name>` for one.")
		}
		return nil
	}

	// Single session. No arg → original env-aware path (works on the host and
	// over `reminal connect` from the same machine).
	if arg == "" {
		if jsonOut {
			return client.ShowActiveInfoJSON()
		}
		return client.ShowActiveInfo()
	}
	a, err := resolveActive(arg)
	if err != nil {
		return err
	}
	if jsonOut {
		return json.NewEncoder(os.Stdout).Encode(client.InfoJSON(a))
	}
	client.ShowInfoFor(a)
	return nil
}

// runQR prints just the join QR. No target → the current/lone session (original
// behavior); a target resolves by id/name/prefix/substring.
func runQR(arg string) error {
	if arg == "" {
		return client.ShowActiveQR()
	}
	a, err := resolveActive(arg)
	if err != nil {
		return err
	}
	client.ShowQRFor(a)
	return nil
}

// humanShort renders a duration as a compact 1-unit string (45s, 3m, 2h, 5d).
func humanShort(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// abbrevHome collapses the user's home directory to ~ for compact display.
func abbrevHome(p string) string {
	if p == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if p == home {
			return "~"
		}
		if strings.HasPrefix(p, home+string(os.PathSeparator)) {
			return "~" + p[len(home):]
		}
	}
	return p
}

// runKill terminates the named agent. Destructive — asks for explicit
// y/N confirmation unless `-y` was passed.
func runKill(idArg string, yes bool) error {
	a, err := resolveActive(idArg)
	if err != nil {
		if r := findSleeper(idArg); r != nil {
			return killSleeper(*r, yes)
		}
		return err
	}
	fmt.Printf("\n  This will fully terminate session %s on this machine.\n", a.ID)
	fmt.Println("    · The shell process inside will be killed — anything running in")
	fmt.Println("      that shell stops immediately (unsaved work is lost).")
	if a.Viewers > 0 {
		noun := "viewer"
		if a.Viewers != 1 {
			noun = "viewers"
		}
		fmt.Printf("    · %d connected %s will be disconnected.\n", a.Viewers, noun)
	} else {
		fmt.Println("    · No viewers are currently attached.")
	}
	fmt.Println("    · The session ID and PIN stop being valid right away.")
	fmt.Println("    · This is irreversible.")
	fmt.Println()
	if ok, err := proceed(yes, "kill"); !ok {
		return err
	}
	if err := terminateAgent(*a); err != nil {
		return err
	}
	fmt.Printf("  Killed session %s (PID %d).\n", a.ID, a.PID)
	return nil
}

// killSleeper ends sleeping session r for good (runKill): nothing runs to
// stop; its record, scrollback and conversation link are forgotten.
func killSleeper(r session.Restore, yes bool) error {
	fmt.Printf("\n  This will end sleeping session %s on this machine for good.\n", r.ID)
	fmt.Println("    · It is not woken: what it saved (its scrollback, its agent's")
	fmt.Println("      conversation link) is forgotten.")
	fmt.Println("    · The session ID and PIN stop being valid right away.")
	fmt.Println("    · This is irreversible.")
	fmt.Println()
	if ok, err := proceed(yes, "kill"); !ok {
		return err
	}
	if err := client.ForgetSleeper(r.ID); err != nil {
		return err
	}
	fmt.Printf("  Ended sleeping session %s.\n", r.ID)
	return nil
}

// proceed asks the person to confirm what was just described, unless yes
// (-y): false when they said no (said so), or when there is no terminal to
// ask at (an error naming verb and -y).
func proceed(yes bool, verb string) (bool, error) {
	if yes {
		return true, nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return false, fmt.Errorf("refusing to %s without confirmation — re-run with -y to skip the prompt", verb)
	}
	fmt.Print("  Proceed? [y/N]: ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if resp := strings.ToLower(strings.TrimSpace(line)); resp != "y" && resp != "yes" {
		fmt.Println("  Aborted.")
		return false, nil
	}
	return true, nil
}

// terminateAgent SIGTERMs the agent, gives it a brief window to run its defers
// (close WS gracefully, restore the host terminal), then escalates to SIGKILL
// if it's still alive — a hung agent shouldn't be able to refuse a kill.
//
// It then removes the session's active record itself rather than trusting the
// agent's own SIGTERM handler to do it. A dead, zombie, or unresponsive agent
// never runs that handler, which is how stale entries used to survive `reminal
// kill` / `reminal prune` and linger in `reminal list` forever. The record
// removal is idempotent and runs even when the process was already gone (ESRCH,
// which we treat as success). Shared by `reminal kill` and `reminal prune`.
func terminateAgent(a session.Active) error {
	// Always drop the record, however termination goes — the agent may already
	// be dead and unable to clean up after itself.
	defer func() { _ = session.ClearActive(a.ID) }()
	// Killed on purpose: never to be restored.
	defer func() { _ = session.ClearRestore(a.ID) }()
	// And once its process is gone, no crash file that says nothing is left
	// behind to be read as a crash.
	defer func() {
		if !proc.Alive(a.PID) {
			session.RemoveQuietCrashLog(a.ID)
		}
	}()

	pid := a.PID
	// Ask first. A foreground agent owns the terminal it was started in — raw
	// mode, and whatever modes the session turned on — and only the agent
	// itself can hand that back. On Unix SIGTERM gives it the chance; on
	// Windows termination is abrupt (no signal reaches a Go process, no defer
	// runs), so a killed session used to leave that terminal mangling every
	// keystroke. The control socket is the graceful route on both.
	session.LogSent(a.ID, pid, "quit", "asked to end it")
	if _, err := sendControl(pid, "quit", 2*time.Second); err == nil {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if !proc.Alive(pid) {
				return nil // exited on its own terms, terminal restored
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	session.LogSent(a.ID, pid, "terminate", "it did not end when asked to quit")
	if err := proc.Terminate(pid); err != nil {
		if errors.Is(err, proc.ErrGone) {
			return nil // process already gone; record cleared by the defer
		}
		return fmt.Errorf("terminate PID %d: %w", pid, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !proc.Alive(pid) {
			break // process gone
		}
		time.Sleep(100 * time.Millisecond)
	}
	if proc.Alive(pid) {
		session.LogSent(a.ID, pid, "kill", "still running 3 s after it was told to end")
		_ = proc.Kill(pid)
	}
	return nil
}

// runPrune terminates idle, unwatched shell sessions in one go — the cleanup
// for a pile of abandoned `reminal new` instances. A session is a prune
// candidate when it's a shell (not a port forward), has zero attached viewers,
// isn't the shell we're currently sitting in, and has had no PTY activity for
// at least idle. Destructive — lists candidates and asks for confirmation
// unless -y was passed.
func runPrune(idle time.Duration, yes bool) error {
	all, err := session.ReadAllActive()
	if err != nil {
		return err
	}
	now := time.Now()
	currentID := strings.ToUpper(strings.TrimSpace(os.Getenv("REMINAL_SESSION")))
	var victims []session.Active
	for _, a := range all {
		if a.IsPort() || a.Viewers > 0 || a.ID == currentID {
			continue
		}
		if a.IdleFor(now) < idle {
			continue
		}
		victims = append(victims, a)
	}
	if len(victims) == 0 {
		fmt.Printf("Nothing to prune — no shell sessions idle ≥ %s with zero viewers.\n", humanShort(idle))
		return nil
	}
	fmt.Printf("\n  Will terminate %d idle session(s) (idle ≥ %s, no viewers):\n\n", len(victims), humanShort(idle))
	for _, a := range victims {
		label := a.ID
		if a.Name != "" {
			label = fmt.Sprintf("%s (%s)", a.ID, a.Name)
		}
		fmt.Printf("    · %-22s idle %-5s %s\n", label, humanShort(a.IdleFor(now)), abbrevHome(a.Cwd))
	}
	fmt.Println("\n    The shell inside each is killed — unsaved work is lost. Irreversible.")
	fmt.Println()
	if ok, err := proceed(yes, "prune"); !ok {
		return err
	}
	killed := 0
	for _, a := range victims {
		if err := terminateAgent(a); err != nil {
			fmt.Printf("  ! %s: %v\n", a.ID, err)
			continue
		}
		fmt.Printf("  Killed %s (PID %d).\n", a.ID, a.PID)
		killed++
	}
	fmt.Printf("\n  Pruned %d of %d.\n", killed, len(victims))
	return nil
}

// runConnect is the shared body of both `reminal connect <target> [pin]`
// and `reminal --connect <target> --pin <pin>`. pinArg may be empty, in which
// case we fall back to a PIN embedded in the target URL, and finally to an
// interactive prompt. On wrong-PIN errors we re-prompt up to 3 times,
// matching ssh's password-retry convention; the relay locks out after 5
// total wrong attempts anyway, so the user can't burn through their budget.
func runConnect(target, pinArg string, owner bool) error {
	sessionID, urlPin := parseConnectTarget(target)
	if sessionID == "" {
		return errors.New("needs a session ID or a relay URL containing ?s=<ID>")
	}
	// A session of this machine's, asleep: woken first, then connected to.
	if err := wakeToUse(sessionID); err != nil {
		return err
	}
	if os.Getenv("REMINAL_SESSION") == sessionID {
		return fmt.Errorf("already inside session %s — connecting from this shell would loop viewer output back through the PTY; open a different terminal first", sessionID)
	}
	// Refuse to connect to ANY remote reminal from inside a shell that
	// is itself being broadcast by a local reminal agent. Otherwise the
	// remote session's content streams through the local PTY and gets
	// re-broadcast to every viewer of the local session — both a
	// privacy leak and visually chaotic. The user needs to either stop
	// the local broadcast first or use a different terminal that
	// isn't behind reminal.
	if inside := os.Getenv("REMINAL_SESSION"); inside != "" && inside != sessionID {
		if active, err := session.ReadActiveByID(inside); err == nil && active != nil {
			return fmt.Errorf(
				"this shell is being broadcast by your local reminal (session %s) — connecting to %s would mirror it to your viewers.\n  Run `reminal stop` first to stop broadcasting, or open a separate terminal (not behind reminal) for `reminal connect`",
				inside, sessionID,
			)
		}
	}
	// Precedence: explicit pin arg > PIN extracted from URL > interactive prompt.
	resolvedPin := pinArg
	if resolvedPin == "" {
		resolvedPin = urlPin
	}
	// Try a PIN-free (owner) connect when EITHER --owner is forced, OR no PIN was
	// supplied and this device has an owner identity. On success we're in with no
	// PIN; if the machine doesn't recognise us (connected=false) and it wasn't
	// forced, fall through to the PIN prompt. Auto-detect stays gated on "no PIN"
	// so supplying a PIN skips the owner probe entirely — but an explicit --owner
	// forces the owner path even alongside a stray PIN.
	if owner || (resolvedPin == "" && client.HasDeviceKey()) {
		connected, err := client.ConnectOwner(sessionID)
		if err == nil {
			return nil
		}
		if connected || owner {
			return err // it did connect (then ended), or --owner was forced
		}
		// Only a "device not recognised" failure quietly falls back to a PIN. A
		// hard refusal (bad machine signature / changed machine identity) is a
		// security event — surface it instead of silently asking for a PIN.
		// An owner key that can't be read right now (a locked keychain over
		// SSH) is said once, then the PIN path is offered.
		if errors.Is(err, client.ErrOwnerKeyLocked) || errors.Is(err, client.ErrOwnerKeyUnreadable) {
			fmt.Fprintf(os.Stderr, "%v\n  Connecting with the session's PIN instead.\n", err)
		} else if !errors.Is(err, client.ErrNotOwner) {
			return err
		}
	}
	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if resolvedPin == "" {
			p, err := readPIN(sessionID)
			if err != nil {
				return err
			}
			resolvedPin = p
		}
		err := client.Connect(sessionID, resolvedPin)
		if err == nil {
			return nil
		}
		// Only "incorrect PIN" is recoverable in-process; everything else
		// (locked out, session gone, network) propagates immediately.
		if attempt < maxAttempts && (strings.Contains(err.Error(), "incorrect PIN") || strings.Contains(err.Error(), "PIN mismatch")) {
			fmt.Fprintf(os.Stderr, "%v — try again (%d/%d).\n", err, attempt, maxAttempts)
			resolvedPin = "" // force re-prompt on next iteration
			continue
		}
		return err
	}
	return errors.New("too many failed PIN attempts")
}

// parseConnectTarget accepts a bare session ID, a relay URL like
// https://relay/?s=ABC12345, or a relay URL with the PIN in the fragment
// (#p=NNNNNN) or query (?p=NNNNNN). Returns the session ID uppercased and the
// PIN if found.
func parseConnectTarget(target string) (sessionID, pin string) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", ""
	}
	// A bare session ID has no scheme and no URL punctuation.
	if !strings.Contains(target, "://") && !strings.ContainsAny(target, "/?#") {
		return strings.ToUpper(target), ""
	}
	u, err := url.Parse(target)
	if err != nil {
		return "", ""
	}
	sessionID = strings.ToUpper(u.Query().Get("s"))
	if u.Fragment != "" {
		if frag, err := url.ParseQuery(u.Fragment); err == nil {
			pin = frag.Get("p")
		}
	}
	if pin == "" {
		pin = u.Query().Get("p")
	}
	return sessionID, pin
}

// readPIN prompts on stderr and reads the PIN from stdin with echo disabled.
// Errors if stdin isn't a TTY since there's no one to prompt. sessionID is
// echoed in the prompt so the user can confirm they're authenticating to the
// session they meant — a typo'd session ID with the right PIN burns lockout
// budget against the wrong relay room.
func readPIN(sessionID string) (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", errors.New("PIN required — pass --pin or run interactively")
	}
	if sessionID != "" {
		fmt.Fprintf(os.Stderr, "PIN for %s: ", sessionID)
	} else {
		fmt.Fprint(os.Stderr, "PIN: ")
	}
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("read PIN: %w", err)
	}
	pin := strings.TrimSpace(string(b))
	if pin == "" {
		return "", errors.New("PIN required")
	}
	return pin, nil
}
