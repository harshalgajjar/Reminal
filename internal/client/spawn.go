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
	_, target, err := spawnDirTarget(given)
	if err != nil {
		if errors.Is(err, errSpawnControlChar) {
			return "", err
		}
		return "", fmt.Errorf("%s: this machine has no home folder to start it from: %w", given, err)
	}
	dir, err := filepath.EvalSymlinks(target)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// There's no folder there. When every existing part of the path is a
		// real folder inside home, say which parts are missing and the deepest
		// that exists, so an owner can be offered to make them (missingSpawnDirs
		// and makeSpawnDir are the only code that ever does). A path that can't
		// be made that way keeps the same plain words with no names.
		if under, names, mErr := missingSpawnDirs(given); mErr == nil && len(names) > 0 {
			return "", &missingDirError{given: given, under: under, names: names}
		}
		return "", &missingDirError{given: given}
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

// errSpawnControlChar is spawnDirTarget's refusal of a folder name with a
// control character in it. resolveSpawnDir returns it verbatim.
var errSpawnControlChar = errors.New("a folder name can't contain control characters")

// missingDirError is what resolveSpawnDir returns when the start folder does
// not exist. Its words are the same for every caller (an owner page, the CLI);
// when the path is one the machine could create on the owner's signed yes,
// names and under are filled so a page can offer to make it. A path that cannot
// be made (outside home, through a link that leaves home, or with a file in the
// way) carries the same words with no names.
type missingDirError struct {
	given string   // the folder, spelled as the person gave it
	under string   // the deepest existing folder, as given ("~" for home itself)
	names []string // the missing folders, outermost first
}

func (e *missingDirError) Error() string { return e.given + ": there's no folder there" }

// SpawnMkdirAction is what an owner device signs to have this machine create a
// missing start folder: the exact cwd is inside the signature, so a proof for
// one path cannot be spent on another. The viewer builds the same string.
func SpawnMkdirAction(cwd string) string { return "spawn-mkdir\n" + cwd }

// spawnDirTarget is the ONE parse of a requested cwd, shared by resolveSpawnDir
// and missingSpawnDirs so a path is never interpreted two ways: trim, refuse
// control characters, take "~"/"~/x"/a bare relative path from spawnHome, and
// Clean (which folds "..", so a path that climbs out of home is caught by the
// containment test later). It touches no disk.
func spawnDirTarget(cwd string) (home, target string, err error) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return "", "", errors.New("no folder given")
	}
	if strings.IndexFunc(cwd, unicode.IsControl) >= 0 {
		return "", "", errSpawnControlChar
	}
	home, err = spawnHome()
	if err != nil {
		return "", "", err
	}
	target = cwd
	if rest, ok := homeRelative(cwd); ok || !filepath.IsAbs(cwd) {
		if !ok {
			rest = cwd
		}
		target = filepath.Join(home, rest)
	}
	return home, filepath.Clean(target), nil
}

// withinHome says whether target (a cleaned, real path) is home itself or sits
// inside it — lexically, the same Rel test the containment check uses. A path on
// another Windows volume gives a Rel error and is not within.
func withinHome(home, target string) bool {
	rel, err := filepath.Rel(home, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// missingSpawnDirs reports which folders of a requested cwd do not yet exist,
// and the deepest one that does, but ONLY when every existing part is a real
// folder inside the session's home tree. It refuses a path that climbs out of
// home, a symlink that leaves home, or a file/irregular entry in the way, and it
// creates nothing. under is the deepest existing folder spelled as the person
// gave it ("~" when only home exists); names are the missing folders, outermost
// first. An empty names with a nil error means nothing is missing.
func missingSpawnDirs(cwd string) (under string, names []string, err error) {
	given := strings.TrimSpace(cwd)
	home, target, err := spawnDirTarget(given)
	if err != nil {
		return "", nil, err
	}
	homeReal, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", nil, err
	}
	rel, err := filepath.Rel(home, target)
	if err != nil {
		return "", nil, err
	}
	if rel == "." {
		return "", nil, nil // home itself is never missing
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", nil, fmt.Errorf("%s: that's outside your home folder", given)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	p := home
	missingFrom := -1
	for i, name := range parts {
		p = filepath.Join(p, name)
		fi, lerr := os.Lstat(p)
		if lerr != nil {
			if errors.Is(lerr, fs.ErrNotExist) {
				missingFrom = i
				break
			}
			return "", nil, lerr
		}
		mode := fi.Mode()
		switch {
		case mode&fs.ModeSymlink != 0:
			// A link is allowed only when it stays inside home and lands on a
			// real folder: the session would start in the folder itself, and
			// what is checked is what it starts in.
			r, rerr := filepath.EvalSymlinks(p)
			if rerr != nil {
				return "", nil, rerr
			}
			if !withinHome(homeReal, r) {
				return "", nil, fmt.Errorf("%s: %s leads outside your home folder", given, name)
			}
			rst, serr := os.Stat(r)
			if serr != nil {
				return "", nil, serr
			}
			if !rst.IsDir() {
				return "", nil, fmt.Errorf("%s: %s is a file, not a folder", given, name)
			}
		case mode&fs.ModeIrregular != 0:
			// A Windows junction shows as irregular; refuse rather than follow.
			return "", nil, fmt.Errorf("%s: %s is not a plain folder", given, name)
		case mode.IsDir():
			// a real folder — go on
		default:
			return "", nil, fmt.Errorf("%s: %s is a file, not a folder", given, name)
		}
	}
	if missingFrom < 0 {
		return "", nil, nil // every part exists
	}
	names = parts[missingFrom:]
	return underGiven(given, len(names)), names, nil
}

// underGiven cuts the trailing nMissing path components off a path spelled as
// the person gave it, keeping its own leading "~" / root and separators, and
// dropping trailing separators. When nothing is left but the home marker it is
// "~".
func underGiven(given string, nMissing int) string {
	s := strings.TrimRight(given, "/")
	if filepath.Separator == '\\' {
		s = strings.TrimRight(s, `\`)
	}
	for k := 0; k < nMissing; k++ {
		i := lastSpawnSep(s)
		if i < 0 {
			s = ""
			break
		}
		s = s[:i]
		s = strings.TrimRight(s, "/")
		if filepath.Separator == '\\' {
			s = strings.TrimRight(s, `\`)
		}
	}
	if s == "" || s == "~" {
		return "~"
	}
	return s
}

// lastSpawnSep is the index of the last path separator in s ("/" always; "\\"
// too on Windows), or -1.
func lastSpawnSep(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '/' || (filepath.Separator == '\\' && s[i] == '\\') {
			return i
		}
	}
	return -1
}

// makeSpawnDir creates a requested cwd's missing folders — the ONLY code in the
// package that makes a folder for a spawn. It makes only what missingSpawnDirs
// accepts (under home, no link out, no file in the way), 0755, one at a time,
// re-Lstat-ing each right after so a folder swapped for a link between the check
// and the make is caught rather than followed (os.Mkdir never follows a final
// link, so a raced link gives EEXIST — a refusal, not a follow). On a machine
// that runs sessions as a session user, each made folder is chowned to it so a
// root host leaves no root-owned folder behind. A refused path makes nothing;
// an already-existing folder is a no-op.
func makeSpawnDir(cwd string) error {
	_, names, err := missingSpawnDirs(cwd)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return nil
	}
	home, target, err := spawnDirTarget(cwd)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(home, target)
	if err != nil {
		return err
	}
	parts := strings.Split(rel, string(filepath.Separator))
	base := home
	if n := len(parts) - len(names); n > 0 {
		base = filepath.Join(append([]string{home}, parts[:n]...)...)
	}
	p := base
	for _, name := range names {
		p = filepath.Join(p, name)
		if err := os.Mkdir(p, 0o755); err != nil {
			return err
		}
		fi, lerr := os.Lstat(p)
		if lerr != nil {
			return lerr
		}
		if !fi.Mode().IsDir() {
			return fmt.Errorf("%s: could not be created as a folder", strings.TrimSpace(cwd))
		}
		if err := chownMadeDir(p); err != nil {
			return err
		}
	}
	return nil
}
