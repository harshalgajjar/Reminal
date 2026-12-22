// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build darwin

package client

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"reminal/internal/config"
	"reminal/internal/proc"
)

// Closed-lid ("leave & forget") mode, display half. A Mac that goes fully
// headless — lid shut, monitor unplugged or powered off in a way that drops
// EDID — loses its display coordinate space: windows migrate to a phantom
// arrangement, ScreenCaptureKit has nothing to attach to, and injected clicks
// land in a space that no longer exists. This watcher gives the machine a
// stable software display the moment the last real one goes away (the same
// trick DeskPad/BetterDisplay use), and tears it down when a real display
// returns. Sleep, the other half of the problem, is handled by the settings
// page toggling `pmset disablesleep` — an agent can't do that without root.

// vdisplayPoll is the loop's tick: the census lease is claimed again, the
// settings read, the dimmer and the display minded. The census itself (one
// ~100ms osascript and an ioreg) runs on a tick only when censusGate says so:
// on every one when no display watcher is up, as it always did, so a yanked
// monitor grows a virtual replacement within seconds either way.
var vdisplayPoll = 12 * time.Second

// censusLeaseTTL is how long a census claim stands without being refreshed.
// The owner rewrites the lease every vdisplayPoll, so this is ~2.5 missed
// refreshes: long enough to ride out a slow tick, short enough that a dead
// owner is replaced before anyone notices the display is gone.
const censusLeaseTTL = 30 * time.Second

// vdisplayLockPath coordinates multiple agents on one machine: only one needs
// to (and should) hold a virtual display. The file holds the helper child's
// PID; a live PID means someone else already provides the display.
func vdisplayLockPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".reminal", "vdisplay.pid")
}

// displayCensus returns how many REAL displays are attached (ours excluded)
// and the point size of the first one (0,0 when none) — remembered so the
// virtual display can match the layout the windows were living in.
//
// A MacBook's own panel is real while macOS lists it, lid open or shut
// (countRealScreens): with sleep disabled a shut MacBook keeps it online and
// main, every window on it, and a virtual display beside it is a second,
// empty screen.
func displayCensus() (real int, w, h int, err error) {
	out, err := run("osascript", "-l", "JavaScript", "-e",
		`ObjC.import("AppKit");
var s = $.NSScreen.screens, out = [];
for (var i = 0; i < s.count; i++) {
  var sc = s.objectAtIndex(i), name = "";
  try { name = ObjC.unwrap(sc.localizedName); } catch (e) {}
  var f = sc.frame;
  out.push(name + "\t" + Math.round(f.size.width) + "\t" + Math.round(f.size.height));
}
out.join("\n");`)
	if err != nil {
		return 0, 0, 0, err
	}
	var screens []censusScreen
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) < 3 {
			continue
		}
		screens = append(screens, censusScreen{name: f[0], w: atoi(f[1]), h: atoi(f[2])})
	}
	real, w, h = countRealScreens(screens, readLid())
	return real, w, h, nil
}

// readLid reads the lid (AppleClamshellState, as the dimmer does).
// REMINAL_FAKE_LID names a file standing in for a lid, for a Mac with none (a
// VM, in tests): shut while it holds "1".
func readLid() censusLid {
	if p := os.Getenv("REMINAL_FAKE_LID"); p != "" {
		b, _ := os.ReadFile(p)
		return censusLid{has: true, shut: strings.TrimSpace(string(b)) == "1"}
	}
	out, err := run("ioreg", "-r", "-k", "AppleClamshellState", "-d", "1")
	if err != nil {
		return censusLid{}
	}
	return censusLid{has: strings.Contains(out, `"AppleClamshellState"`), shut: strings.Contains(out, `"AppleClamshellState" = Yes`)}
}

// forcedVDisplay is the test hook that has the census find no real display
// with one attached, so the virtual display's making and going are testable
// on any Mac: REMINAL_FORCE_VDISPLAY set to "1" forces it for good, or names
// a file that forces it while the file holds "1", so a test takes the force
// away and sees the display go.
func forcedVDisplay() bool {
	v := os.Getenv("REMINAL_FORCE_VDISPLAY")
	if v == "" {
		return false
	}
	if v == "1" {
		return true
	}
	b, _ := os.ReadFile(v)
	return strings.TrimSpace(string(b)) == "1"
}

// censusHookStamp is what the census's test hooks' files hold, so a test
// that flips one is looked at on the next tick, as when every tick censused.
// Empty, and no file read, outside a test.
func censusHookStamp() string {
	var b strings.Builder
	for _, env := range []string{"REMINAL_FORCE_VDISPLAY", "REMINAL_FAKE_LID"} {
		v := os.Getenv(env)
		if v == "" {
			continue
		}
		b.WriteString(env + "=" + v)
		if v != "1" { // REMINAL_FORCE_VDISPLAY=1 names no file
			c, _ := os.ReadFile(v)
			b.WriteString(":" + strings.TrimSpace(string(c)))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// vdisplayLoop keeps the closed-lid promise: while settings.ClosedLid is on
// and no real display is attached, a virtual display exists. Settings are
// re-read every poll (a settings-page toggle needs no push channel), and the
// helper child carries the same stdin lifeline as capture streams, so it can't
// outlive a killed or hot-restarted process.
//
// isDaemon says whether this is the machine's daemon. Only the daemon runs the
// census; sessions defer to it, exactly as the directory host does, and while
// deferring they never spawn the osascript. Sessions still carry the loop as a
// fallback for a machine with no daemon service installed — a bare `reminal`
// on a box that never ran install.sh.
func vdisplayLoop(stop <-chan struct{}, isDaemon bool) {
	var child *exec.Cmd
	var childStdin io.WriteCloser
	var childDone chan struct{} // closed by the waiter goroutine when the child exits
	lastW, lastH := 1920, 1080

	reap := func() {
		if child == nil {
			return
		}
		if childStdin != nil {
			_ = childStdin.Close() // lifeline EOF — graceful exit
		}
		if child.Process != nil {
			_ = child.Process.Kill() // backstop
		}
		<-childDone // the waiter goroutine reaps; no zombies
		if p := vdisplayLockPath(); p != "" {
			_ = os.Remove(p)
		}
		child, childStdin, childDone = nil, nil, nil
	}
	defer reap()
	defer releaseCensusLease()
	dim := lidDimmer{log: lidDimLog(isDaemon)}
	// owner: we hold the census this tick. Only the owner may stop the dimmer
	// outright (stop puts back what the state file holds); anyone else only
	// ends a dimmer of its own. Deferred before releaseCensusLease's defer, so
	// it runs while the lease is still ours.
	owner := false
	defer func() {
		if owner {
			dim.stop()
		} else {
			dim.yield()
		}
	}()
	// The census runs when something it reads may have changed (censusGate),
	// told by the helper's display watcher; the tick still claims the lease,
	// reads the settings and minds the dimmer and the display, none of which
	// starts a process.
	gate := newCensusGate()
	watch := newDisplayWatch()
	defer watch.stop()
	heldElsewhere := false

	for {
		t := time.NewTimer(vdisplayPoll)
		select {
		case <-stop:
			t.Stop()
			return
		case <-t.C:
		case <-watch.events:
			t.Stop()
			gate.changed() // looked at now, not at the next tick
		}

		// Someone else is already doing this. A deferring session spawns
		// nothing — a stat, a small read and a signal-0 probe — which is the
		// entire point. The daemon never defers: it is the machine singleton
		// and takes the census back from any session that stood in for it
		// while it was down.
		if !isDaemon && censusHeldByOther() {
			// Yield anything we were holding from before the owner appeared;
			// it picks the display up on its next tick, once the lock is free.
			// Only a dimmer of our own is ended: the owner's state file holds
			// the brightness its live dimmer took away behind the shut lid, and
			// restoring it from here would light the screen every tick.
			owner = false
			reap()
			watch.stop()
			gate.reset()
			// The owner claims the census, then starts its dimmer: a dimmer of
			// ours is kept one more tick if the owner's has not shown up yet,
			// so ours hands off to it rather than lighting the screen as it
			// ends. Two dimmers both keep the screen dark.
			if dim.cmd != nil && !dimmingElsewhere() && !dim.heldForOwner {
				dim.heldForOwner = true
				continue
			}
			dim.yield()
			continue
		}
		claimCensusLease()
		owner = true
		dim.heldForOwner = false

		if !config.LoadSettings().ClosedLid {
			reap()
			dim.stop()
			watch.stop()
			gate.reset()
			continue
		}
		dim.ensure()
		watch.ensure()
		// A child that died on its own (interface change, manual kill) must not
		// look like coverage.
		if child != nil {
			select {
			case <-childDone:
				reap()
				gate.changed()
			default:
			}
		}
		// Someone else already provides the display: nothing to decide, and no
		// reason to pay for an osascript to find that out. Only safe while we
		// hold no child of our own — if we do, the census is how we learn a
		// real display came back and we should stand down. Theirs coming or
		// going is a change of its own.
		held := child == nil && vdisplayHeldByOther()
		if held != heldElsewhere {
			heldElsewhere = held
			gate.changed()
		}
		if held {
			continue
		}
		now := time.Now()
		if !gate.due(now, watch.up(), censusHookStamp()) {
			continue
		}
		real, w, h, err := displayCensus()
		if err != nil {
			continue // census is best-effort; try again next tick
		}
		gate.ran(now)
		if forcedVDisplay() {
			real = 0 // test hook: behave headless with a monitor attached
		}
		if w > 0 {
			lastW, lastH = w, h
		}
		if real > 0 {
			reap()
			continue
		}
		// Headless. Covered already — by us or by another agent's live child?
		if child != nil {
			continue
		}
		if p := vdisplayLockPath(); p != "" {
			if b, err := os.ReadFile(p); err == nil {
				if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pid > 0 && proc.Alive(pid) {
					continue
				}
			}
		}
		helper, err := captureHelperPath()
		if err != nil {
			continue // no helper installed — nothing we can do headless
		}
		// forcedVDisplay exists purely so this path is testable with a
		// monitor attached (the census is overruled above when forcing).
		cmd := helperCommand(helper, "vdisplay", strconv.Itoa(lastW), strconv.Itoa(lastH))
		stdin, err := cmd.StdinPipe() // lifeline
		if err != nil {
			gate.changed() // tried again next tick
			continue
		}
		if err := cmd.Start(); err != nil {
			_ = stdin.Close()
			gate.changed()
			continue
		}
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }() // reap on exit — no zombies
		child, childStdin, childDone = cmd, stdin, done
		if p := vdisplayLockPath(); p != "" {
			_ = os.WriteFile(p, []byte(fmt.Sprintf("%d\n", cmd.Process.Pid)), 0o600)
		}
	}
}

// vdisplayCensusLeasePath is where whoever runs the census says so. Distinct
// from vdisplayLockPath, which names the holder of an existing DISPLAY: the
// census runs whether or not a display currently exists (that is how a newly
// headless machine grows one), so "who is watching" needs a claim of its own.
func vdisplayCensusLeasePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".reminal", "vdisplay-census.pid")
}

// censusHeldByOther reports whether another live process has claimed the
// census recently.
//
// This exists instead of "is the daemon running", and the difference is a
// version-compatibility one. Deferring to a live daemon assumes that daemon
// does the census — true only of a daemon new enough to have this code. A
// NEW session next to an OLD daemon would have deferred to a process that
// never censuses, and nobody would have provided the virtual display:
// closed-lid mode failing silently on every upgrade window, and permanently
// if the daemon never restarted. A lease cannot lie about that. An old daemon
// writes none, so sessions see no claim and do the work themselves.
//
// It pays a second dividend on a machine with no daemon at all: the sessions
// elect ONE census owner among themselves instead of all running it, which is
// most of the saving even in the fallback path.
func censusHeldByOther() bool {
	p := vdisplayCensusLeasePath()
	if p == "" {
		return false
	}
	fi, err := os.Stat(p)
	if err != nil || time.Since(fi.ModTime()) > censusLeaseTTL {
		return false // no claim, or an abandoned one
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid > 0 && pid != os.Getpid() && proc.Alive(pid)
}

// claimCensusLease records that we are the one doing this, and refreshes the
// mtime the staleness check reads. Best-effort: a machine where this cannot be
// written simply falls back to every session censusing, which is what it did
// before the lease existed.
func claimCensusLease() {
	p := vdisplayCensusLeasePath()
	if p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	_ = os.WriteFile(p, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
}

// releaseCensusLease drops our claim on the way out, so a survivor takes over
// on its next poll instead of waiting out censusLeaseTTL. Only ever removes
// our OWN claim: a successor that has already taken the lease must keep it.
func releaseCensusLease() {
	p := vdisplayCensusLeasePath()
	if p == "" {
		return
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pid == os.Getpid() {
		_ = os.Remove(p)
	}
}

// vdisplayHeldByOther reports whether another live process already owns the
// virtual display, read from the lock file. A stat plus a liveness probe —
// orders of magnitude cheaper than the census it lets us skip.
//
// Liveness is internal/proc.Alive rather than the bare signal-0 probe this
// used to carry: Alive counts EPERM as alive, and a signal-0 probe does not.
// That distinction did not matter while every lock holder was one of this
// user's own sessions. It does now the daemon holds it — a daemon running
// under another account would have read as dead, and the machine would have
// grown a second virtual display on top of the working one.
func vdisplayHeldByOther() bool {
	p := vdisplayLockPath()
	if p == "" {
		return false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid > 0 && pid != os.Getpid() && proc.Alive(pid)
}
