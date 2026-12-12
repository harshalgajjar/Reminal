// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package main

import (
	"errors"

	"reminal/internal/client"
)

// requestSecretTool asks the person, in reminal, for a key the agent never
// sees (internal/client/secretask.go). Never pre-allowed by integrate: the
// harness's own approval prompt is one more place the person sees the ask.
func requestSecretTool(obj func(map[string]any, ...string) map[string]any, str func(string) map[string]any) map[string]any {
	return map[string]any{
		"name": "request_secret",
		"description": "Get a key, token or password from the person without seeing it. Never ask for one in chat or by voice, and never ask them to paste one into the terminal: use this. " +
			"They see who asks, your why, and where it goes, in reminal, and type it there. " +
			"It goes either into a new file only they can open (to_file) or on stdin to one command they approve (to_command, an argv list run with no shell). " +
			"You get back a handle and its length, never the value. Do not read the file back or print it. " +
			"If the result says waiting, call again with ask set to its id to keep waiting; cancel withdraws it. " +
			"If they decline, do not ask again for the same thing unless they say so. Works only inside a reminal session.",
		"inputSchema": obj(map[string]any{
			"name":       str("What the key is, e.g. GH_DEPLOY_TOKEN."),
			"why":        str("One sentence, in your words, on what it is for."),
			"to_file":    str("Path of a NEW file to write it to (absolute, ~/..., or relative to your folder)."),
			"to_command": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Program and arguments that get the key on stdin, e.g. [\"gh\",\"secret\",\"set\",\"NAME\"]. No shells or interpreters."},
			"overwrite":  map[string]any{"type": "boolean", "description": "to_file only: replace a file that is there."},
			"expires":    map[string]any{"type": "integer", "description": "Minutes the ask stays open, 1 to 30 (default 10)."},
			"ask":        str("The id of an ask still waiting: keep waiting for it."),
			"cancel":     str("The id of an ask to withdraw."),
		}),
	}
}

func mcpRequestSecret(args map[string]any) (string, error) {
	id := enclosingSessionID()
	if id == "" {
		return "", errors.New("request_secret works only inside a reminal session")
	}
	var res client.SecretResult
	var err error
	switch {
	case argStr(args, "cancel", "") != "":
		res, err = client.CancelSecret(id, argStr(args, "cancel", ""))
	case argStr(args, "ask", "") != "":
		res, err = client.WaitSecret(id, argStr(args, "ask", ""), 0)
	default:
		req := client.SecretReq{
			Name:      argStr(args, "name", ""),
			Why:       argStr(args, "why", ""),
			ToFile:    argStr(args, "to_file", ""),
			Overwrite: argBool(args, "overwrite", false),
		}
		if v, ok := args["to_command"].([]any); ok {
			for _, s := range v {
				str, ok := s.(string)
				if !ok {
					return "", errors.New("to_command must be a list of strings")
				}
				req.ToCommand = append(req.ToCommand, str)
			}
		}
		if n, ok := args["expires"].(float64); ok {
			req.Expires = int(n)
		}
		res, err = client.RequestSecret(id, req)
	}
	if err != nil {
		return "", err
	}
	return client.SecretReport(res), nil
}
