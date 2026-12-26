// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"context"
	"errors"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"reminal/internal/client"
)

// Every verb the helper's own usage names is one `reminal helper` takes:
// its words tell people to run them through reminal.
func TestReminalHelperTakesEveryHelperVerb(t *testing.T) {
	src, err := os.ReadFile("../reminal-helper/main.go")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)const usage = `(.*?)`").FindSubmatch(src)
	if m == nil {
		t.Fatal("no usage in cmd/reminal-helper")
	}
	verbs := regexp.MustCompile(`(?m)^\s*reminal[- ]helper (\w+)`).FindAllSubmatch(m[1], -1)
	if len(verbs) < 5 {
		t.Fatalf("found only %d verbs in the helper's usage", len(verbs))
	}
	for _, v := range verbs {
		if !helperSetupVerbs[string(v[1])] {
			t.Errorf("the helper's usage names %q, which reminal helper does not take", v[1])
		}
	}
	// And with each flag that usage gives them.
	for _, args := range [][]string{
		{"install", "--owner", "rmnl_x=Laptop", "--owner", "rmnl_y", "--relay", "wss://r", "--origin", "https://p", "--sas", "--pair", "rmnl_x", "--no-wait", "--yes"},
		{"pair", "--owner", "rmnl_x", "--no-wait"},
		{"passkeys"},
		{"passkeys", "--remove", "pk_1"},
		{"uninstall"},
		{"uninstall", "--keep-log"},
		{"status"},
	} {
		if _, err := parseHelperSetup(args); err != nil {
			t.Errorf("reminal helper %s: refused", strings.Join(args, " "))
		}
	}
	for _, args := range [][]string{{"install", "--bogus"}, {"status", "x"}, {"uninstall", "--all"}, {"passkeys", "--remove"}, {"pair", "--owner"}} {
		if _, err := parseHelperSetup(args); err == nil {
			t.Errorf("reminal helper %s: taken", strings.Join(args, " "))
		}
	}
}

// What the Host card tells people to run is a real command of reminal: a
// card naming a command that does not exist fails here, not on someone's
// computer. Each command in fullcontrol.js's words ('reminal ...', or the
// helper's own 'reminal-helper ...', which reminal helper runs) must parse.
func TestHostCardCommandsAreReminalCommands(t *testing.T) {
	js, err := os.ReadFile("../../internal/client/web/fullcontrol.js")
	if err != nil {
		t.Fatal(err)
	}
	main, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	// Commands as the card shows them: inside a quoted string, up to the
	// end of the string or of the command (a word that is not a flag or
	// its value: " on ", " for ", ...).
	strs := regexp.MustCompile(`'([^']*)'`).FindAllSubmatch(js, -1)
	cmdRe := regexp.MustCompile(`\breminal(-helper| helper)? ([a-z][a-z-]*(?: --?[a-z-]+(?: [^ ]+)?)*)`)
	n := 0
	for _, s := range strs {
		for _, c := range cmdRe.FindAllStringSubmatch(string(s[1]), -1) {
			fields := strings.Fields(c[2])
			// Prose after the command ("pair on that computer"): the
			// command ends at the first word that is not a flag.
			args := []string{fields[0]}
			for i := 1; i < len(fields); i++ {
				if !strings.HasPrefix(fields[i], "-") {
					break
				}
				args = append(args, fields[i])
			}
			n++
			if c[1] == "" {
				if !strings.Contains(string(main), `case "`+args[0]+`"`) {
					t.Errorf("the card names `reminal %s`, which is not a reminal command", strings.Join(args, " "))
				}
				continue
			}
			if _, err := parseHelperSetup(args); err != nil {
				t.Errorf("the card names %q, which reminal helper does not take (%s)", c[0], strings.Join(args, " "))
			}
		}
	}
	if n == 0 {
		t.Fatal("found no commands in the card's words: the pattern no longer matches them")
	}
}

// `reminal add owner` in an administrator terminal on Windows sets full
// control up too, when it is not there; never failing the owner add, and
// never when told not to.
func TestAddOwnerSetsUpFullControl(t *testing.T) {
	was := ownerFullControl
	t.Cleanup(func() { ownerFullControl = was })
	type machine struct{ windows, elevated, installed bool }
	run := func(m machine, args []string, setupErr error) (calls int, out string) {
		ownerFullControl.windows = func() bool { return m.windows }
		ownerFullControl.elevated = func() bool { return m.elevated }
		ownerFullControl.installed = func() bool { return m.installed }
		ownerFullControl.setup = func(_ context.Context, owner string) (string, error) {
			calls++
			if owner != "rmnl_x" {
				t.Errorf("the code is for %q, not the owner just added", owner)
			}
			return "ABCD-EFGH", setupErr
		}
		out = captureStdout(t, func() { setUpFullControlWithOwner(args) })
		return calls, out
	}
	win := machine{windows: true, elevated: true}
	t.Setenv("REMINAL_NO_HELPER", "")

	if n, out := run(win, []string{"rmnl_x"}, nil); n != 1 || !strings.Contains(out, "Full control is set up. Your browser will finish pairing; or type this code there: ABCD-EFGH") {
		t.Fatalf("helper absent: %d setups, said %q", n, out)
	}
	n, out := run(win, []string{"rmnl_x"}, errors.New("no build for this platform in the latest release"))
	if n != 1 || !strings.Contains(out, "Full control wasn't set up: no build for this platform in the latest release. You can set it up from the Host panel.") {
		t.Fatalf("a failed setup: %d setups, said %q", n, out)
	}
	// Installed over a remote session: set up, and where its code shows.
	if _, out := run(win, []string{"rmnl_x"}, client.ErrHelperSetupNoCode); !strings.Contains(out, "Full control is set up. Its pairing code shows only at the computer itself") || strings.Contains(out, "wasn't set up") {
		t.Fatalf("no code: said %q", out)
	}
	for name, c := range map[string]struct {
		m    machine
		args []string
	}{
		"--no-full-control": {win, []string{"rmnl_x", "--no-full-control"}},
		"not Windows":       {machine{elevated: true}, []string{"rmnl_x"}},
		"not elevated":      {machine{windows: true}, []string{"rmnl_x"}},
		"already set up":    {machine{windows: true, elevated: true, installed: true}, []string{"rmnl_x"}},
	} {
		if n, out := run(c.m, c.args, nil); n != 0 || out != "" {
			t.Errorf("%s: %d setups, said %q", name, n, out)
		}
	}
	t.Setenv("REMINAL_NO_HELPER", "1")
	if n, _ := run(win, []string{"rmnl_x"}, nil); n != 0 {
		t.Errorf("REMINAL_NO_HELPER=1: %d setups", n)
	}
	// And the owner add asks it, once the owner is written (runAddOwner
	// itself installs this machine's service, so it is read, not run).
	src, err := os.ReadFile("own.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	body = body[strings.Index(body, "func runAddOwner("):]
	body = body[:strings.Index(body, "\n}\n")]
	if a, s := strings.Index(body, "client.AddOwner("), strings.Index(body, "setUpFullControlWithOwner(args)"); a < 0 || s < a {
		t.Fatal("runAddOwner does not set full control up after the owner is added")
	}
}

// Off Windows, every setup verb says what full control is for, and is not
// an error; the Go entry point says so too.
func TestHelperSetupOffWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows")
	}
	for _, v := range []string{"install", "uninstall", "status", "pair", "passkeys"} {
		if err := runHelperSetup([]string{v}); err != nil {
			t.Errorf("reminal helper %s: %v", v, err)
		}
	}
	if _, err := client.HelperSetup(context.Background(), true, "", "", nil); !errors.Is(err, client.ErrHelperWindowsOnly) || err.Error() != "Full control is for Windows computers" {
		t.Fatalf("HelperSetup off Windows: %v", err)
	}
}
