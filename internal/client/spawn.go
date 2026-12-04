// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"reminal/internal/pty"
)

// spawnHandshakeTimeout bounds how long `reminal new` will wait for the
// background child to write its credentials back. Connecting to the
// relay typically takes <1s on broadband; we give it generous headroom
// for slow / hostile networks but bail before the user wonders what's
// stuck.
const spawnHandshakeTimeout = 15 * time.Second

// SpawnedSession is the JSON the headless agent writes back to its
// parent over the inherited handshake pipe. Mirrors session.Active for
// the fields the caller actually needs.
type SpawnedSession struct {
	ID      string `json:"id"`
	PIN     string `json:"pin"`
	OpenURL string `json:"open_url"`
	PID     int    `json:"pid"`
	// Phases is how its start went, in parts (ms: StartMark), from an agent
	// that says it; none from one from before.
	Phases map[string]int64 `json:"phases,omitempty"`
	// ShellCgroup is how starting its shell in pty.ShellCgroupEnv's cgroup
	// went, when that was asked for.
	ShellCgroup *pty.ShellCgroup `json:"shell_cgroup,omitempty"`
	// Error, from a port forward, is why it couldn't reach the relay; it has
	// ended, and the other fields are empty.
	Error string `json:"error,omitempty"`
}

// Spawn launches a detached headless reminal child via the running
// binary and blocks until the child writes its credentials back over
// the inherited fd 3, or until spawnHandshakeTimeout fires.
//
// cwd, when set, is the folder the new shell starts in, checked and resolved
// by resolveSpawnDir. Empty keeps the previous default: inherit this
// process's directory, or the session's home when we ourselves are at "/"
// (the launchd/systemd host).
//
// The child is fully decoupled from this process — it gets its own
// session leader (Setsid) and stdin/stdout/stderr are wired to
// /dev/null, so the parent can exit immediately after printing the
// credentials and the agent keeps running in the background.
func Spawn(name, cwd string) (*SpawnedSession, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate self: %w", err)
	}

	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", os.DevNull, err)
	}
	defer devnull.Close()

	cmd := exec.Command(exe, "--headless")
	// Pass through enough env that the child finds the same relay /
	// shell / debug knobs the user expected. The full environment is
	// inherited by default in exec.Cmd; we only need to scrub
	// REMINAL_SESSION (which marks "you're INSIDE a shared shell" and
	// would trip the headless agent's self-attach checks) — but in
	// practice the child doesn't run any of those checks. Leave env
	// untouched for now.
	//
	// The user-chosen name rides along in REMINAL_NEW_NAME — the detached
	// child has no argv we control after exec, so env is the clean channel
	// for it. The headless agent reads it into AgentOptions.Name.
	//
	// What marks THIS process's session is never handed on (spawnEnv): a
	// `reminal new` run inside a restored session would otherwise come up
	// as that session again.
	if name = strings.TrimSpace(name); name != "" {
		cmd.Env = spawnEnv(envNewName + "=" + name)
	} else {
		cmd.Env = spawnEnv()
	}
	cmd.Stdin = devnull
	cmd.Stdout = devnull
	cmd.Stderr = devnull

	dir, err := resolveSpawnDir(cwd)
	if err != nil {
		return nil, err
	}
	if dir != "" {
		cmd.Dir = dir
	}

	// The handshake channel (fd-3 pipe on Unix, loopback socket on Windows) +
	// the platform's detach attributes. The child writes one JSON line once
	// startup is complete; we read it back here and surface it to the user.
	recv, afterStart, err := prepareHandshake(cmd)
	if err != nil {
		return nil, err
	}
	// On a machine that names a session user, the session runs as it, not
	// as the root reminal runs as there (sessionuser_unix.go).
	if err := asSessionUser(cmd); err != nil {
		afterStart()
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		afterStart()
		return nil, fmt.Errorf("start headless reminal: %w", err)
	}
	afterStart()

	reapDetached(cmd)

	// Read the JSON handshake with a deadline. Reading until newline is
	// cheap and robust; a malformed payload (child wrote junk) shows up
	// as a parse error rather than a hang. On failure the child may
	// already be running fine with a broken handshake channel — don't
	// pretend we know its state; the user can `reminal list` / `kill`.
	line, err := recv(spawnHandshakeTimeout)
	if err != nil {
		return nil, err
	}
	var sp SpawnedSession
	if err := json.Unmarshal([]byte(line), &sp); err != nil {
		return nil, fmt.Errorf("parse handshake: %w", err)
	}
	return &sp, nil
}

// PrintSpawned formats the spawned session's credentials for the user's
// calling terminal — same shape as the foreground banner so the user
// recognises it instantly, plus a join-QR. The caller is expected to
// print this and then exit (the spawned agent keeps running detached).
func PrintSpawned(sp *SpawnedSession, name, version string) {
	out := bannerOut()
	fmt.Fprintln(out)
	fmt.Fprintf(out, "  reminal — new background session · v%s · %s\n", version, sp.ID)
	fmt.Fprintln(out)
	if name = strings.TrimSpace(name); name != "" {
		fmt.Fprintf(out, "  Name:     %s\n", name)
	}
	fmt.Fprintf(out, "  Session:  %s\n", sp.ID)
	fmt.Fprintf(out, "  PIN:      %s\n", sp.PIN)
	fmt.Fprintf(out, "  Open:     %s\n", sp.OpenURL)
	// One-tap join link (PIN in the #p= fragment, auto-filled by the web
	// client and never sent to the server) — tap it from a phone.
	fmt.Fprintf(out, "  Join:     %s#p=%s\n", sp.OpenURL, sp.PIN)
	fmt.Fprintf(out, "  Connect:  reminal connect %s %s\n", sp.ID, sp.PIN)
	fmt.Fprintf(out, "  PID:      %d  (detached — survives this terminal closing)\n", sp.PID)
	fmt.Fprintln(out)
	// The same QR as the foreground agent and `reminal info` (issue #85), plain
	// ASCII when redirected (issue #198). Builds the join URL with the PIN in
	// the fragment so the web client auto-fills.
	qrURL := sp.OpenURL + "#p=" + sp.PIN
	printJoinQR(out, qrURL)
	fmt.Fprintln(out)
	// Prefer the name in the hints when the user gave one — it's what
	// they'll remember, and resolveActive accepts it anywhere an ID works.
	ref := sp.ID
	if n := strings.TrimSpace(name); n != "" {
		ref = n
	}
	fmt.Fprintln(out, "  This session has no host terminal — to drive it from here, run:")
	fmt.Fprintf(out, "    reminal attach %s\n", ref)
	fmt.Fprintln(out, "  To stop broadcasting:    reminal stop", ref)
	fmt.Fprintln(out, "  To terminate completely: reminal kill", ref)
	fmt.Fprintln(out)
}

// ParseHandshakeFD returns the int value of --handshake-fd from os.Args
// if present, or 0 otherwise. Helper for cmd/reminal/main.go's flag
// plumbing — the agent's headless path reads it via AgentOptions.
func ParseHandshakeFD(args []string) int {
	for i := 0; i < len(args); i++ {
		if args[i] == "--handshake-fd" && i+1 < len(args) {
			n, err := strconv.Atoi(args[i+1])
			if err == nil {
				return n
			}
		}
	}
	return 0
}

// resolveSpawnDir picks cmd.Dir for a new headless session.
//
// Empty keeps the previous default: inherit this process's directory, or the
// session's home when the host itself is at "/" (the launchd/systemd host).
//
// Otherwise it is a folder the session must be able to start in, checked here
// so a bad one is said plainly rather than failing the start:
//   - "~", "~/x" and a bare relative path are taken from the session's home
//     (spawnHome: its session user's, where the machine runs sessions as one)
//     — what the dialog's placeholder suggests, and what anyone typing a path
//     for a machine they are not sitting at means by it;
//   - no control characters; the text is never given to a shell either way
//     (it is only ever cmd.Dir);
//   - links resolved: the session starts in the folder itself, and what was
//     checked is what it starts in;
//   - an existing folder, not a file, that the session's user can list and
//     enter (spawnDirOpenable).
//
// Its errors name the folder as it was given and say what is wrong in plain
// words, for the person who typed it.
func resolveSpawnDir(cwd string) (string, error) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		// Run from a folder of its own (`reminal new` in a shell): that
		// folder — never where the session runs as a session user, whose
		// session must not start in a folder chosen as root.
		if wd, err := os.Getwd(); err == nil && wd != "/" && !spawnAsSessionUser() {
			return "", nil
		}
		return spawnHomeDir(), nil
	}
	given := cwd
	if strings.IndexFunc(cwd, unicode.IsControl) >= 0 {
		return "", errors.New("a folder name can't contain control characters")
	}
	if rest, ok := homeRelative(cwd); ok || !filepath.IsAbs(cwd) {
		home, err := spawnHome()
		if err != nil {
			return "", fmt.Errorf("%s: this machine has no home folder to start it from: %w", given, err)
		}
		if !ok {
			rest = cwd
		}
		cwd = filepath.Join(home, rest)
	}
	dir, err := filepath.EvalSymlinks(filepath.Clean(cwd))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("%s: there's no folder there", given)
	case errors.Is(err, fs.ErrPermission):
		return "", fmt.Errorf("%s: this machine doesn't have permission to open it", given)
	case err != nil:
		return "", fmt.Errorf("%s: %w", given, err)
	}
	st, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("%s: %w", given, err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("%s is a file, not a folder", given)
	}
	if !spawnDirOpenable(dir) {
		return "", fmt.Errorf("%s: this machine doesn't have permission to open it", given)
	}
	return dir, nil
}

// homeRelative is, of a folder given as "~" or "~/x" (on Windows "~\x" too),
// its part under the home folder, and whether it was given so.
func homeRelative(cwd string) (string, bool) {
	if cwd == "~" {
		return "", true
	}
	if strings.HasPrefix(cwd, "~/") || (filepath.Separator == '\\' && strings.HasPrefix(cwd, `~\`)) {
		return cwd[2:], true
	}
	return "", false
}

// spawnHomeDir is the folder a session starts in when it is given none and
// inherits none: its home (spawnHome), checked as any folder is
// (resolveSpawnDir). That refused: "/" where it runs as a session user — never
// a folder chosen as root, nor root's own home — else "" (this process's own
// folder, as before).
func spawnHomeDir() string {
	if home, err := spawnHome(); err == nil && home != "" {
		if dir, err := resolveSpawnDir(home); err == nil {
			return dir
		}
	}
	if spawnAsSessionUser() {
		return "/"
	}
	return ""
}

// restoreDir is the folder a restored session starts in: the one it was in,
// as resolveSpawnDir checks it, else its home as spawnHomeDir gives it.
func restoreDir(cwd string) string {
	if dir, err := resolveSpawnDir(cwd); err == nil && dir != "" {
		return dir
	}
	return spawnHomeDir()
}
