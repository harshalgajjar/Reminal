// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"reminal/internal/client"
)

const requestSecretUsage = `usage:
  reminal request-secret --name NAME --why "..." --to-file PATH [--overwrite] [--expires 10m] [--wait 100s]
  reminal request-secret --name NAME --why "..." [--expires 10m] [--wait 100s] --to-cmd -- PROGRAM [ARGS...]
  reminal request-secret wait ASK [--wait 100s]
  reminal request-secret cancel ASK`

// runRequestSecret asks the person, in reminal, for a key that goes to a
// file or to one command's stdin. It never reads its own stdin and never
// prints the value: one JSON line on stdout. Exit 0 done, 3 still waiting,
// 4 declined/expired/cancelled/ended, 1 error.
func runRequestSecret(args []string, stdout, stderr io.Writer) int {
	res, err := requestSecretCall(args)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		b, _ := json.Marshal(map[string]string{"status": "error", "error": err.Error()})
		fmt.Fprintln(stdout, string(b))
		return 1
	}
	b, _ := json.Marshal(res)
	fmt.Fprintln(stdout, string(b))
	return requestSecretExit(res)
}

func requestSecretExit(r client.SecretResult) int {
	switch r.Status {
	case "stored":
		return 0
	case "ran":
		if r.Exit != nil && *r.Exit == 0 {
			return 0
		}
		return 1
	case "waiting":
		return 3
	case "declined", "expired", "cancelled", "ended":
		return 4
	}
	return 1
}

func parseSecretDur(v string, unit time.Duration) (int, error) {
	if d, err := time.ParseDuration(v); err == nil {
		return int(d / unit), nil
	}
	var n int
	if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
		return n, nil
	}
	return 0, fmt.Errorf("bad duration %q", v)
}

func requestSecretCall(args []string) (client.SecretResult, error) {
	id := enclosingSessionID()
	if id == "" {
		return client.SecretResult{}, errors.New("request-secret works only inside a reminal session")
	}
	if len(args) > 0 && (args[0] == "wait" || args[0] == "cancel") {
		if len(args) < 2 {
			return client.SecretResult{}, errors.New(requestSecretUsage)
		}
		if args[0] == "cancel" {
			return client.CancelSecret(id, args[1])
		}
		wait := 0
		for i := 2; i < len(args); i++ {
			a := args[i]
			v, ok := flagVal(args, &i, a, "--wait")
			if !ok {
				return client.SecretResult{}, errors.New(requestSecretUsage)
			}
			n, err := parseSecretDur(v, time.Second)
			if err != nil {
				return client.SecretResult{}, err
			}
			wait = n
		}
		return client.WaitSecret(id, args[1], wait)
	}
	var req client.SecretReq
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--to-cmd":
			if i+1 >= len(args) || args[i+1] != "--" || i+2 >= len(args) {
				return client.SecretResult{}, errors.New("--to-cmd takes -- and then the command, e.g. --to-cmd -- gh secret set NAME")
			}
			req.ToCommand = append([]string{}, args[i+2:]...)
			i = len(args)
		case a == "--overwrite":
			req.Overwrite = true
		default:
			if v, ok := flagVal(args, &i, a, "--name"); ok {
				req.Name = v
			} else if v, ok := flagVal(args, &i, a, "--why"); ok {
				req.Why = v
			} else if v, ok := flagVal(args, &i, a, "--to-file"); ok {
				req.ToFile = v
			} else if v, ok := flagVal(args, &i, a, "--expires"); ok {
				n, err := parseSecretDur(v, time.Minute)
				if err != nil {
					return client.SecretResult{}, err
				}
				req.Expires = n
			} else if v, ok := flagVal(args, &i, a, "--wait"); ok {
				n, err := parseSecretDur(v, time.Second)
				if err != nil {
					return client.SecretResult{}, err
				}
				req.Wait = n
			} else {
				return client.SecretResult{}, fmt.Errorf("unknown argument %q\n%s", a, requestSecretUsage)
			}
		}
	}
	if req.Name == "" || req.Why == "" {
		return client.SecretResult{}, errors.New(requestSecretUsage)
	}
	return client.RequestSecret(id, req)
}

// flagVal reads "--x value" or "--x=value" at args[*i].
func flagVal(args []string, i *int, a, name string) (string, bool) {
	if strings.HasPrefix(a, name+"=") {
		return strings.TrimPrefix(a, name+"="), true
	}
	if a == name && *i+1 < len(args) {
		*i++
		return args[*i], true
	}
	return "", false
}

func requestSecretMain() {
	os.Exit(runRequestSecret(os.Args[2:], os.Stdout, os.Stderr))
}
