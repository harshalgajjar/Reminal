// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"reminal/internal/protocol"
)

// Where a value may go, and what the person is warned of (request_secret).
// Every refusal is built from fixed words: nothing here may carry a value.

// secretBadRune reports characters that can make what is shown differ from
// what is used: controls, line/paragraph separators, bidi controls and
// zero-width characters.
func secretBadRune(r rune) bool {
	switch {
	case r == utf8.RuneError, unicode.IsControl(r):
		return true
	case r == 0x2028, r == 0x2029, r == 0xFEFF:
		return true
	case r >= 0x200B && r <= 0x200F, r >= 0x202A && r <= 0x202E, r >= 0x2060 && r <= 0x2069:
		return true
	case r == 0x061C, r == 0x180E:
		return true
	}
	return false
}

func secretTextOK(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if secretBadRune(r) {
			return false
		}
	}
	return true
}

// secretCleanText drops the characters secretTextOK refuses, for strings the
// machine itself supplies (session and machine names).
func secretCleanText(s string) string {
	s = strings.ToValidUTF8(s, "")
	return strings.Map(func(r rune) rune {
		if secretBadRune(r) {
			return -1
		}
		return r
	}, s)
}

// secretRefusedPrograms may not be the command: their behaviour is not
// shown by their argv (a shell or interpreter runs a script hidden in an
// argument; a wrapper runs another program; tee writes the value anywhere).
var secretRefusedPrograms = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true,
	"csh": true, "tcsh": true, "pwsh": true, "powershell": true, "cmd": true,
	"env": true, "xargs": true, "sudo": true, "doas": true, "su": true,
	"nohup": true, "timeout": true, "nice": true, "deno": true, "bun": true,
	"osascript": true, "tee": true, "busybox": true,
	// Their arguments are a program of their own, or run one.
	"awk": true, "gawk": true, "mawk": true, "nawk": true, "sed": true,
	"find": true, "make": true, "gmake": true, "git": true,
	"uvx": true, "pipx": true,
	// Given the value on stdin, they write it wherever their arguments say.
	"dd": true, "cp": true, "mv": true, "install": true, "rsync": true,
	"ln": true, "cat": true, "truncate": true, "split": true, "csplit": true,
	"shred": true, "sftp": true,
}

// secretRefusedPrefixes are interpreters, matched with any version after
// the name (python3.12, perl5.36, ruby3.2, node20).
var secretRefusedPrefixes = []string{"python", "perl", "ruby", "node", "php", "lua"}

// secretRefusedSubcommands run a package or a script given as an argument.
var secretRefusedSubcommands = map[string]map[string]bool{
	"npm": {"exec": true, "x": true},
}

// secretPackageRunners download and run a package: allowed, with a warning.
var secretPackageRunners = map[string]bool{"npx": true, "bunx": true, "pnpx": true}

var secretNetSenders = map[string]bool{
	"curl": true, "wget": true, "nc": true, "ncat": true, "socat": true,
	"ssh": true, "scp": true, "http": true, "https": true,
}

func secretProgName(p string) string {
	b := strings.ToLower(filepath.Base(p))
	if runtime.GOOS == "windows" {
		for _, ext := range []string{".exe", ".cmd", ".bat", ".com", ".ps1"} {
			b = strings.TrimSuffix(b, ext)
		}
	}
	return b
}

func secretProgramRefused(name string) bool {
	if secretRefusedPrograms[name] {
		return true
	}
	for _, p := range secretRefusedPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// secretWhere is a validated destination plus what was recorded at ask time
// to check again at delivery.
type secretWhere struct {
	dest     protocol.SecretDest
	warnings []string
	confirm  bool
	// file
	parentReal string
	parentID   fileID
	base       string
	replace    bool
	// command
	progID fileID
}

// secretShellStartFiles run or authorise things: never a destination.
var secretShellStartFiles = map[string]bool{
	".bashrc": true, ".zshrc": true, ".profile": true, ".bash_profile": true,
	".zprofile": true, ".zshenv": true, ".zlogin": true, ".bash_login": true,
	".bash_logout": true, "config.fish": true, ".login": true, ".cshrc": true, ".tcshrc": true,
}

func secretExpand(p, cwd string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("cannot find the home folder")
		}
		p = filepath.Join(home, p[1:])
	}
	if !filepath.IsAbs(p) {
		if cwd == "" || !filepath.IsAbs(cwd) {
			return "", errors.New("a relative path needs the folder it is relative to")
		}
		p = filepath.Join(cwd, p)
	}
	return filepath.Clean(p), nil
}

func secretUnder(p, dir string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// secretFoldCase: file systems here ignore letter case by default.
var secretFoldCase = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

// secretUnderFold is secretUnder, ignoring letter case when fold.
func secretUnderFold(p, dir string, fold bool) bool {
	if fold {
		p, dir = strings.ToLower(p), strings.ToLower(dir)
	}
	return secretUnder(p, dir)
}

// secretBannedDirs are the folders no key is written into: reminal's own
// (as reminal finds it) and ~/.ssh.
func secretBannedDirs() []string {
	var out []string
	if d, err := reminalDir(); err == nil {
		out = append(out, d)
	}
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(home, ".ssh"))
	}
	return out
}

// secretInBanned reports whether folder p, or any folder above it, IS one
// of the banned folders: compared by identity (os.SameFile), so no
// spelling, link or letter case reaches one.
func secretInBanned(p string) bool {
	var banned []os.FileInfo
	for _, d := range secretBannedDirs() {
		if fi, err := os.Stat(d); err == nil {
			banned = append(banned, fi)
		}
	}
	for cur := p; ; {
		if fi, err := os.Stat(cur); err == nil {
			for _, b := range banned {
				if os.SameFile(fi, b) {
					return true
				}
			}
		}
		up := filepath.Dir(cur)
		if up == cur {
			return false
		}
		cur = up
	}
}

// secretFileDest checks a file destination at ask time.
func secretFileDest(path string, overwrite bool, cwd string) (*secretWhere, error) {
	if path == "" || !secretTextOK(path) || len(path) > 4096 {
		return nil, errors.New("the file path is empty, too long, or has characters that are not allowed")
	}
	abs, err := secretExpand(path, cwd)
	if err != nil {
		return nil, err
	}
	base := filepath.Base(abs)
	if base == "." || base == string(filepath.Separator) || base == ".." {
		return nil, errors.New("the path must name a file")
	}
	parent := filepath.Dir(abs)
	parentReal, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return nil, errors.New("the folder for the file does not exist (it is not created for you)")
	}
	st, err := os.Stat(parentReal)
	if err != nil || !st.IsDir() {
		return nil, errors.New("the folder for the file is not a folder")
	}
	if why := secretParentOK(parentReal, st); why != "" {
		return nil, errors.New(why)
	}
	real := filepath.Join(parentReal, base)
	home, _ := os.UserHomeDir()
	homeReal := home
	if h, err := filepath.EvalSymlinks(home); err == nil {
		homeReal = h
	}
	banned := secretInBanned(parentReal)
	for _, d := range secretBannedDirs() {
		dReal := d
		if r, err := filepath.EvalSymlinks(d); err == nil {
			dReal = r
		}
		for _, p := range []string{abs, real} {
			if secretUnderFold(p, d, secretFoldCase) || secretUnderFold(p, dReal, secretFoldCase) {
				banned = true
			}
		}
	}
	if banned {
		return nil, errors.New("a key may not be written inside ~/.reminal or ~/.ssh")
	}
	if secretShellStartFiles[strings.ToLower(base)] {
		return nil, errors.New("a key may not be written to a shell start file")
	}
	w := &secretWhere{parentReal: parentReal, base: base}
	if id, ok := statID(parentReal); ok {
		w.parentID = id
	}
	if fi, err := os.Lstat(real); err == nil {
		if !overwrite {
			return nil, errors.New("a file is already there; ask with overwrite to replace it")
		}
		if !fi.Mode().IsRegular() {
			return nil, errors.New("what is there is not a plain file, so it is not replaced")
		}
		if why := secretReplaceOK(real); why != "" {
			return nil, errors.New(why)
		}
		w.replace = true
		w.warnings = append(w.warnings, "overwrite")
	}
	if svc := secretSyncedFolder(real, homeReal); svc != "" {
		w.warnings = append(w.warnings, "synced:"+svc)
		w.confirm = true
	}
	if secretGitNotIgnored(parentReal, base) {
		w.warnings = append(w.warnings, "git_tracked")
		w.confirm = true
	}
	w.dest = protocol.SecretDest{Kind: "file", Path: abs, Argv: []string{}, Resolved: real, Overwrite: w.replace}
	return w, nil
}

func secretSyncedFolder(p, home string) string {
	if home == "" {
		return ""
	}
	rel, err := filepath.Rel(home, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	rel = filepath.ToSlash(rel)
	switch {
	case strings.HasPrefix(rel, "Library/Mobile Documents/"), strings.HasPrefix(rel, "iCloudDrive/"):
		return "iCloud Drive"
	case strings.HasPrefix(rel, "Library/CloudStorage/"):
		l := strings.ToLower(rel)
		switch {
		case strings.Contains(l, "dropbox"):
			return "Dropbox"
		case strings.Contains(l, "onedrive"):
			return "OneDrive"
		case strings.Contains(l, "google"):
			return "Google Drive"
		}
		return "a cloud service"
	case strings.HasPrefix(rel, "Dropbox/"):
		return "Dropbox"
	case strings.HasPrefix(rel, "OneDrive"):
		return "OneDrive"
	case strings.HasPrefix(rel, "Google Drive/"):
		return "Google Drive"
	}
	return ""
}

// secretInGitTree reports whether dir is inside a git work tree: a .git
// (folder or file) in it or a folder above it. Found without running git.
func secretInGitTree(dir string) bool {
	for cur := dir; ; {
		if _, err := os.Lstat(filepath.Join(cur, ".git")); err == nil {
			return true
		}
		up := filepath.Dir(cur)
		if up == cur {
			return false
		}
		cur = up
	}
}

// secretGitNotIgnored: the file is in a git work tree and git does not say
// it is ignored. git is asked so that the project's own configuration runs
// nothing: no fsmonitor, no hooks, no transport, no system config, none of
// the caller's GIT_* variables, the index not read, two seconds at most. Any
// failure counts as not ignored (the person is warned).
func secretGitNotIgnored(dir, base string) bool {
	if !secretInGitTree(dir) {
		return false
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, git,
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath="+os.DevNull, "-c", "protocol.allow=never",
		"-C", dir, "check-ignore", "-q", "--no-index", "--", base)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(e), "GIT_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1")
	return cmd.Run() != nil // exit 0: ignored
}

// secretCommandDest checks a command destination at ask time.
func secretCommandDest(argv []string, cwd string) (*secretWhere, error) {
	if len(argv) == 0 || len(argv) > 32 {
		return nil, errors.New("the command must have 1 to 32 arguments")
	}
	total := 0
	for _, a := range argv {
		if len(a) > 1024 || !secretTextOK(a) {
			return nil, errors.New("a command argument is too long or has characters that are not allowed")
		}
		total += len(a)
	}
	if total > 4096 || argv[0] == "" {
		return nil, errors.New("the command is too long")
	}
	if cwd == "" || !filepath.IsAbs(cwd) {
		return nil, errors.New("the command needs the folder it runs in")
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return nil, errors.New("the folder the command runs in does not exist")
	}
	name := secretProgName(argv[0])
	if secretProgramRefused(name) {
		return nil, errors.New("that program is not allowed as the command: what it does is not shown by its arguments")
	}
	prog := argv[0]
	if strings.ContainsAny(prog, `/\`) {
		if !filepath.IsAbs(prog) {
			prog = filepath.Join(cwd, prog)
		}
	} else {
		p, err := exec.LookPath(prog)
		if err != nil {
			return nil, errors.New("that program was not found on this session's PATH")
		}
		prog = p
	}
	if !filepath.IsAbs(prog) {
		a, err := filepath.Abs(prog)
		if err != nil {
			return nil, errors.New("that program was not found")
		}
		prog = a
	}
	real, err := filepath.EvalSymlinks(prog)
	if err != nil {
		return nil, errors.New("that program was not found")
	}
	// What it really is, always: a runner's name (npx) does not exempt a
	// link to a shell. (A bunx that is a link to bun is refused with bun.)
	realName := secretProgName(real)
	if secretProgramRefused(realName) {
		return nil, errors.New("that program is not allowed as the command: what it does is not shown by its arguments")
	}
	if len(argv) > 1 {
		for _, n := range []string{name, realName} {
			if secretRefusedSubcommands[n][strings.ToLower(argv[1])] {
				return nil, errors.New("that program is not allowed as the command: it would run a package or script named in its arguments")
			}
		}
	}
	id, ok := statID(prog)
	if !ok {
		return nil, errors.New("that program was not found")
	}
	w := &secretWhere{progID: id}
	switch {
	case secretPackageRunners[name] && len(argv) > 1:
		w.warnings = append(w.warnings, "downloads:"+name+" "+argv[1])
	case (name == "pnpm" || name == "yarn") && len(argv) > 2 && argv[1] == "dlx":
		w.warnings = append(w.warnings, "downloads:"+name+" dlx "+argv[2])
	case secretPackageRunners[name]:
		w.warnings = append(w.warnings, "downloads:"+name)
	}
	if secretNetSenders[name] {
		if host := secretHostInArgs(argv[1:]); host != "" {
			w.warnings = append(w.warnings, "net:"+host)
		} else {
			w.warnings = append(w.warnings, "net")
		}
	}
	if secretUnder(real, cwd) || secretUnder(prog, cwd) {
		w.warnings = append(w.warnings, "project_program")
	} else if userCanChange(real) {
		w.warnings = append(w.warnings, "writable_program")
	}
	w.dest = protocol.SecretDest{Kind: "command", Argv: append([]string{}, argv...), Resolved: prog, Cwd: cwd}
	return w, nil
}

// secretHostInArgs finds the host a network command names: a URL's, or
// user@host.
func secretHostInArgs(args []string) string {
	for _, a := range args {
		if strings.Contains(a, "://") {
			if u, err := url.Parse(a); err == nil && u.Hostname() != "" {
				return u.Hostname()
			}
		}
	}
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if i := strings.LastIndex(a, "@"); i > 0 && i < len(a)-1 {
			h := a[i+1:]
			if j := strings.IndexAny(h, ":/"); j >= 0 {
				h = h[:j]
			}
			if h != "" {
				return h
			}
		}
	}
	return ""
}
