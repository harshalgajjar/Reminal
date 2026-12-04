// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A machine that names a session user runs its sessions as that user — and
// only when reminal itself runs as root there. Anywhere else (a person's own
// computer: no such file, not root) a session starts exactly as before.
func TestASessionRunsAsTheMachinesSessionUserOnlyWhenRootAndNamed(t *testing.T) {
	nobody, err := user.Lookup("nobody")
	if err != nil {
		t.Skip("no user nobody here:", err)
	}
	named := filepath.Join(t.TempDir(), "session-user")
	if err := os.WriteFile(named, []byte("nobody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "none")
	cases := []struct {
		name    string
		euid    int
		file    string
		switch_ bool
	}{
		{"not root, a user named", 1000, named, false},
		{"root, no user named", 0, missing, false},
		{"root, a user named", 0, named, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sessionUserPath, geteuid, sessionUserOwner = c.file, func() int { return c.euid }, uint32(os.Getuid())
			t.Cleanup(func() { sessionUserPath, geteuid, sessionUserOwner = sessionUserFile, os.Geteuid, 0 })
			cmd := exec.Command("true")
			cmd.Env = []string{"HOME=/root", "USER=root", "LOGNAME=root", "PATH=/usr/bin:/bin", "KEEP=1"}
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err := asSessionUser(cmd); err != nil {
				t.Fatal(err)
			}
			if !cmd.SysProcAttr.Setsid {
				t.Error("its detach (Setsid) was lost")
			}
			if !c.switch_ {
				if cmd.SysProcAttr.Credential != nil {
					t.Fatalf("switched user: %+v", cmd.SysProcAttr.Credential)
				}
				if !slices.Contains(cmd.Env, "HOME=/root") {
					t.Errorf("its environment changed: %v", cmd.Env)
				}
				return
			}
			cr := cmd.SysProcAttr.Credential
			if cr == nil || strconv.Itoa(int(cr.Uid)) != nobody.Uid || strconv.Itoa(int(cr.Gid)) != nobody.Gid {
				t.Fatalf("not the session user: %+v (want uid %s gid %s)", cr, nobody.Uid, nobody.Gid)
			}
			// Its own ~/.local/bin first on its PATH: on its alone.
			for _, want := range []string{"HOME=" + nobody.HomeDir, "USER=nobody", "LOGNAME=nobody", "PATH=" + filepath.Join(nobody.HomeDir, ".local", "bin") + ":/usr/bin:/bin", "KEEP=1"} {
				if !slices.Contains(cmd.Env, want) {
					t.Errorf("its environment lacks %s: %v", want, cmd.Env)
				}
			}
			if slices.Contains(cmd.Env, "HOME=/root") || slices.Contains(cmd.Env, "USER=root") {
				t.Errorf("root's own still in its environment: %v", cmd.Env)
			}
		})
	}
}

// The file is trusted only as root's own: it and its directory neither a
// link nor writable by anyone else. It must name a user the machine has, and
// not root — anything else refuses the session rather than start it as root.
func TestTheSessionUserFileIsReadStrictly(t *testing.T) {
	if _, err := user.Lookup("nobody"); err != nil {
		t.Skip("no user nobody here:", err)
	}
	me := uint32(os.Getuid())
	geteuid = func() int { return 0 }
	t.Cleanup(func() { sessionUserPath, geteuid, sessionUserOwner = sessionUserFile, os.Geteuid, 0 })
	for _, c := range []struct {
		name    string
		body    string
		setup   func(t *testing.T, dir, file string)
		owner   uint32
		wantErr bool
	}{
		{"a user, root's own", "nobody\n", nil, me, false},
		{"root", "root\n", nil, me, true},
		{"nobody named", "\n", nil, me, true},
		{"a user the machine does not have", "no-such-user-here\n", nil, me, true},
		{"not a user name", "../etc/passwd\n", nil, me, true},
		{"someone else's", "nobody\n", nil, me + 1, true},
		{"writable by others", "nobody\n", func(t *testing.T, _, f string) { chmod(t, f, 0o666) }, me, true},
		{"its directory writable by others", "nobody\n", func(t *testing.T, d, _ string) { chmod(t, d, 0o777) }, me, true},
		{"a link", "nobody\n", func(t *testing.T, d, f string) {
			real := filepath.Join(d, "real")
			if err := os.Rename(f, real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, f); err != nil {
				t.Fatal(err)
			}
		}, me, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "reminal")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "session-user")
			if err := os.WriteFile(file, []byte(c.body), 0o644); err != nil {
				t.Fatal(err)
			}
			chmod(t, dir, 0o755) // whatever the umask
			chmod(t, file, 0o644)
			if c.setup != nil {
				c.setup(t, dir, file)
			}
			sessionUserPath, sessionUserOwner = file, c.owner
			cmd := exec.Command("true")
			cmd.Env = []string{"HOME=/root"}
			err := asSessionUser(cmd)
			if (err != nil) != c.wantErr {
				t.Fatalf("err %v, want an error %v", err, c.wantErr)
			}
			if switched := cmd.SysProcAttr != nil && cmd.SysProcAttr.Credential != nil; switched == c.wantErr {
				t.Fatalf("switched %v with err %v", switched, err)
			}
		})
	}
}

func chmod(t *testing.T, p string, m os.FileMode) {
	t.Helper()
	if err := os.Chmod(p, m); err != nil {
		t.Fatal(err)
	}
}

// On a machine that runs sessions as a session user, a new session's folder
// is the session user's to open: "~" is its home, and a folder it cannot
// list, or one under a folder it cannot enter, is refused before the start —
// though reminal, as root, could open it.
func TestASessionsFolderIsTheSessionUsersToOpen(t *testing.T) {
	nobody, err := user.Lookup("nobody")
	if err != nil {
		t.Skip("no user nobody here:", err)
	}
	named := filepath.Join(t.TempDir(), "session-user")
	if err := os.WriteFile(named, []byte("nobody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sessionUserPath, geteuid, sessionUserOwner = named, func() int { return 0 }, uint32(os.Getuid())
	t.Cleanup(func() { sessionUserPath, geteuid, sessionUserOwner = sessionUserFile, os.Geteuid, 0 })

	if home, err := spawnHome(); err != nil || home != nobody.HomeDir {
		t.Fatalf("~ is %q (%v), want the session user's home %q", home, err, nobody.HomeDir)
	}
	// Open to all, every folder down to it enterable: its to open.
	base := t.TempDir()
	open := filepath.Join(base, "open")
	shut := filepath.Join(base, "shut")
	for _, d := range []string{open, shut} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	openToOthers(t, base)
	if err := os.Chmod(shut, 0o700); err != nil {
		t.Fatal(err)
	}
	if !spawnDirOpenable(realPath(t, open)) {
		t.Skip("a folder above the test's is not the session user's to enter")
	}
	if got, err := resolveSpawnDir(open); err != nil || got != realPath(t, open) {
		t.Fatalf("an open folder: got %q, %v", got, err)
	}
	if _, err := resolveSpawnDir(shut); err == nil || err.Error() != shut+": this machine doesn't have permission to open it" {
		t.Fatalf("a folder the session user cannot open: got %v", err)
	}
	inner := filepath.Join(shut, "inner")
	if err := os.Mkdir(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveSpawnDir(inner); err == nil || !strings.HasSuffix(err.Error(), ": this machine doesn't have permission to open it") {
		t.Fatalf("a folder under one the session user cannot enter: got %v", err)
	}
}

// With a session user, a session given no folder never starts where reminal
// (root) runs from, nor in root's home: in its own home, checked as any
// folder is, else "/". A restored session whose folder is refused falls back
// the same way.
func TestASessionUsersSessionNeverStartsInRootsFolder(t *testing.T) {
	nobody, err := user.Lookup("nobody")
	if err != nil {
		t.Skip("no user nobody here:", err)
	}
	named := filepath.Join(t.TempDir(), "session-user")
	if err := os.WriteFile(named, []byte("nobody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sessionUserPath, geteuid, sessionUserOwner = named, func() int { return 0 }, uint32(os.Getuid())
	t.Cleanup(func() { sessionUserPath, geteuid, sessionUserOwner = sessionUserFile, os.Geteuid, 0 })

	want := "/"
	if dir, err := resolveSpawnDir(nobody.HomeDir); err == nil {
		want = dir
	}
	// reminal run from a folder of its own, root's, shut to others.
	wd := t.TempDir()
	if err := os.Chmod(wd, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(wd)
	got, err := resolveSpawnDir("")
	if err != nil || got != want || got == "" || got == wd {
		t.Fatalf("no folder given: got %q (%v), want %q — never root's own %q", got, err, want, wd)
	}
	// Restored, its folder now refused: the same, never root's home.
	if got := restoreDir(wd); got != want {
		t.Fatalf("a restore whose folder is refused: got %q, want %q", got, want)
	}
	if rootHome, err := os.UserHomeDir(); err == nil && rootHome != want && restoreDir(wd) == rootHome {
		t.Fatalf("a restore fell back to root's home %q", rootHome)
	}
}

// openToOthers lets others into base and each folder above it up to the temp
// root (the test's own folders only); one it cannot skips the test.
func openToOthers(t *testing.T, base string) {
	t.Helper()
	for p := base; p != filepath.Clean(os.TempDir()) && p != filepath.Dir(p); p = filepath.Dir(p) {
		if fi, err := os.Stat(p); err == nil && fi.Mode().Perm()&0o001 == 0 {
			if err := os.Chmod(p, fi.Mode().Perm()|0o055); err != nil {
				t.Skip("cannot open the test's folders to others:", err)
			}
		}
	}
}

// With a session user, a folder field is offered only the folders that user
// can list and enter — though reminal, as root, reads them all.
func TestFolderSuggestionsAreTheSessionUsersFolders(t *testing.T) {
	if _, err := user.Lookup("nobody"); err != nil {
		t.Skip("no user nobody here:", err)
	}
	named := filepath.Join(t.TempDir(), "session-user")
	if err := os.WriteFile(named, []byte("nobody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sessionUserPath, geteuid, sessionUserOwner = named, func() int { return 0 }, uint32(os.Getuid())
	t.Cleanup(func() { sessionUserPath, geteuid, sessionUserOwner = sessionUserFile, os.Geteuid, 0 })
	base := t.TempDir()
	for _, d := range []string{"open", "shut", "shut/inner"} {
		if err := os.Mkdir(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	openToOthers(t, base)
	// Links: to a folder it can open, and to an open folder under one it
	// cannot — offered only as far as the whole way there is its.
	for name, to := range map[string]string{"lnkopen": "open", "lnkshut": "shut/inner"} {
		if err := os.Symlink(filepath.Join(base, to), filepath.Join(base, name)); err != nil {
			t.Skip("no symlinks here:", err)
		}
	}
	if err := os.Chmod(filepath.Join(base, "shut"), 0o700); err != nil {
		t.Fatal(err)
	}
	if !spawnDirOpenable(realPath(t, base)) {
		t.Skip("a folder above the test's is not the session user's to enter")
	}
	got, err := suggestFolders(base+"/", time.Now)
	if err != nil || strings.Join(got.Folders, " ") != "lnkopen open" {
		t.Fatalf("got %q (%v); want only the folders, and links to folders, the session user can open", got.Folders, err)
	}
	if _, err := suggestFolders(filepath.Join(base, "shut")+"/", time.Now); err == nil || !strings.HasSuffix(err.Error(), ": this machine doesn't have permission to open it") {
		t.Fatalf("inside a folder the session user cannot open: %v", err)
	}
}

// A folder of the session user's own swapped, over and over, for a link to a
// folder it cannot open, while it is listed: that folder's names are never
// listed. It is opened from "/" without following a link put in since it
// was checked, each folder judged as the session user by what was opened.
func TestFolderSuggestionsNeverFollowAFolderSwappedForALink(t *testing.T) {
	if _, err := user.Lookup("nobody"); err != nil {
		t.Skip("no user nobody here:", err)
	}
	named := filepath.Join(t.TempDir(), "session-user")
	if err := os.WriteFile(named, []byte("nobody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sessionUserPath, geteuid, sessionUserOwner = named, func() int { return 0 }, uint32(os.Getuid())
	t.Cleanup(func() { sessionUserPath, geteuid, sessionUserOwner = sessionUserFile, os.Geteuid, 0 })
	base := t.TempDir()
	for _, d := range []string{"home/a/b/decoy", "shut/b/secretname"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	openToOthers(t, base)
	for _, d := range []string{"home", "home/a", "home/a/b", "home/a/b/decoy", "shut/b", "shut/b/secretname"} {
		if err := os.Chmod(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(base, "shut"), 0o700); err != nil {
		t.Fatal(err)
	}
	a, shut := filepath.Join(base, "home/a"), filepath.Join(base, "shut")
	if !spawnDirOpenable(realPath(t, filepath.Join(a, "b"))) {
		t.Skip("a folder above the test's is not the session user's to enter")
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.Rename(a, a+".real")
			_ = os.Symlink(shut, a)
			_ = os.Remove(a)
			_ = os.Rename(a+".real", a)
		}
	}()
	asked, decoys := 0, 0
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && asked < 20000; asked++ {
		got, _ := suggestFolders(filepath.Join(a, "b")+"/", time.Now)
		for _, f := range got.Folders {
			switch f {
			case "secretname":
				close(stop)
				<-done
				t.Fatalf("listed a folder the session user cannot open, after %d asks", asked+1)
			case "decoy":
				decoys++
			}
		}
	}
	close(stop)
	<-done
	if decoys == 0 {
		t.Fatalf("in %d asks its own folder was never listed: the swap starved every ask", asked)
	}
	t.Logf("%d asks while the folder was swapped: its own folder listed %d times, the other's never", asked, decoys)
}

// Root drives every verb of a session only where this machine names the
// session's own user its session user (sessionUserFile, read as strictly as
// ever). On a person's own computer — no such file, another user or root
// named, a file others could have written, or a link — root still gets
// "rekey" alone: its rename is refused.
func TestRootDrivesASessionOnlyWhereTheMachineNamesItsUser(t *testing.T) {
	dir := t.TempDir()
	named := filepath.Join(dir, "session-user")
	wasPath, wasE, wasOwner, wasSelf, wasName := sessionUserPath, geteuid, sessionUserOwner, selfEUID, currentUserName
	t.Cleanup(func() {
		sessionUserPath, geteuid, sessionUserOwner, selfEUID, currentUserName = wasPath, wasE, wasOwner, wasSelf, wasName
	})
	// This session runs as "sess", not root; the file is root's (this test's) own.
	sessionUserPath, sessionUserOwner = named, uint32(os.Getuid())
	geteuid, selfEUID = func() int { return 1000 }, func() int { return 1000 }
	currentUserName = func() (string, error) { return "sess", nil }
	write := func(s string, mode os.FileMode) {
		t.Helper()
		_ = os.Remove(named)
		if err := os.WriteFile(named, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(named, mode); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what string, served bool) {
		t.Helper()
		if got := controlVerbAllowed(0, true, "rename boxed"); got != served {
			t.Errorf("%s: root's rename served %v, want %v", what, got, served)
		}
		if !controlVerbAllowed(0, true, "rekey") {
			t.Errorf("%s: root's rekey refused", what)
		}
		if !controlVerbAllowed(1000, true, "rename boxed") {
			t.Errorf("%s: this user's own rename refused", what)
		}
	}
	_ = os.Remove(named)
	check("a person's own computer (no session user named)", false)
	write("other\n", 0o644)
	check("another user named", false)
	write("root\n", 0o644)
	check("root named", false)
	write("sess\n", 0o666)
	check("named, in a file others could write", false)
	other := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(other, []byte("sess\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(named)
	if err := os.Symlink(other, named); err != nil {
		t.Fatal(err)
	}
	check("named through a link", false)
	write("sess\n", 0o644)
	check("this machine's session user, the session's own", true)
}
