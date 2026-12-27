// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package session

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// loginEnvWait is how long the login shell is given to answer.
const loginEnvWait = 4 * time.Second

// envNameRe is what LoginEnv asks for: a variable's name, never anything a
// shell would run.
var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// holdLoginEnvSlot takes a slot for a login-shell probe, waiting a while for
// one, and is what lets it go; ok false when none came free in time (nothing
// held). A build may limit how many probes run at once on a computer; this
// default does not: every probe runs at once.
var holdLoginEnvSlot = func() (release func(), ok bool) { return func() {}, true }

// LoginEnv asks the user's login shell for the variables names, as it sets
// them for what it starts: for a process that was not started from it (the
// daemon, a session the daemon started), which has neither its rc's
// variables nor its PATH. A name it leaves unset is left out; nil when the
// shell can't be asked (Windows, no SHELL, no probe slot free in time, no
// answer in time).
//
// Each value is read between sentinels: an rc file that prints a banner
// would otherwise run into it. The shell runs as a probe (ProbeCommand): in
// a session of its own with a short wait on its pipes, so an rc that starts
// something long-lived cannot hold the question open, and apart from any
// session, so an agent an rc starts writes nothing of one.
func LoginEnv(names ...string) map[string]string {
	env, _ := askLoginEnv(names)
	return env
}

// LoginEnvOf is LoginEnv for session id's agent, its answer recorded for the
// session (keepLoginEnv). Every start of the agent asks the shell: a new
// session, a restore, a wake, and a hot restart or an upgrade too, so a PATH
// changed since the session started is the one its agent has. Only when the
// shell can't be asked (no probe slot free in time, no SHELL, no answer)
// does the agent have what its shell said when it last answered, rather
// than nothing. nil on Windows, as LoginEnv.
func LoginEnvOf(id string, names ...string) map[string]string {
	if runtime.GOOS == "windows" {
		return nil
	}
	if id == "" {
		return LoginEnv(names...)
	}
	if env, ok := askLoginEnv(names); ok {
		keepLoginEnv(id, names, env)
		return env
	}
	if env, ok := recalledLoginEnv(id, names); ok {
		return env
	}
	return nil
}

// recalledLoginEnv is session id's recorded answer for names.
func recalledLoginEnv(id string, names []string) (map[string]string, bool) {
	_, rec, ok := recallLoginEnv(id)
	if !ok {
		return nil, false
	}
	env := map[string]string{}
	for _, n := range names {
		if v, ok := rec[n]; ok && envNameRe.MatchString(n) {
			env[n] = v
		}
	}
	return env, true
}

// askLoginEnv is LoginEnv, and whether the shell answered.
func askLoginEnv(names []string) (map[string]string, bool) {
	shell := os.Getenv("SHELL")
	if runtime.GOOS == "windows" || shell == "" {
		return nil, false
	}
	const mark = "__REMINAL_ENV__"
	var script strings.Builder
	for _, n := range names {
		if envNameRe.MatchString(n) {
			script.WriteString(`[ -n "${` + n + `+x}" ] && printf '\n` + mark + `%s=%s` + mark + `' ` + n + ` "$` + n + `"; `)
		}
	}
	script.WriteString("true")
	// Its timeout counted from its own start, not from the wait for a slot.
	release, ok := holdLoginEnvSlot()
	if !ok {
		return nil, false
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), loginEnvWait)
	defer cancel()
	out, err := RunProbe(ProbeCommand(ctx, shell, "-l", "-c", script.String()), false)
	if err != nil {
		return nil, false
	}
	env := map[string]string{}
	parts := strings.Split(string(out), mark)
	for i := 1; i < len(parts); i += 2 {
		if k, v, ok := strings.Cut(parts[i], "="); ok {
			env[k] = strings.TrimSpace(v)
		}
	}
	return env, true
}

// sufLoginEnv is a session's login-env record's suffix in the restore folder:
// kept plain (where agents keep their files, and PATH: no secret), removed
// with the session (ClearRestore).
const sufLoginEnv = ".loginenv"

// loginEnvRecord is what a session's login shell said, and what it was
// asked for: a name asked and left unset is in Names, not in Env.
type loginEnvRecord struct {
	Names []string          `json:"names"`
	Env   map[string]string `json:"env"`
}

// keepLoginEnv records env, the answer for names, for session id: names
// alone, never another a startup file printed as if it were one. (One
// written by a probe still running as its session was cleared outlives it;
// it holds no secret, and no later session has its id.)
func keepLoginEnv(id string, names []string, env map[string]string) {
	p, err := restorePath(strings.ToUpper(id), sufLoginEnv)
	if err != nil {
		return
	}
	asked := []string{}
	kept := map[string]string{}
	for _, n := range names {
		if envNameRe.MatchString(n) {
			asked = append(asked, n)
			if v, ok := env[n]; ok {
				kept[n] = v
			}
		}
	}
	if data, err := json.Marshal(loginEnvRecord{Names: asked, Env: kept}); err == nil {
		_ = writeFileAtomic(p, data)
	}
}

// recallLoginEnv is what keepLoginEnv last recorded for session id; ok false
// when nothing is, or it can't be read.
func recallLoginEnv(id string) ([]string, map[string]string, bool) {
	p, err := restorePath(strings.ToUpper(id), sufLoginEnv)
	if err != nil {
		return nil, nil, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, nil, false
	}
	var r loginEnvRecord
	if json.Unmarshal(b, &r) != nil || r.Env == nil {
		return nil, nil, false
	}
	return r.Names, r.Env, true
}
