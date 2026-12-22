// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"reminal/internal/atrest"
	"reminal/internal/proc"
)

// Active is the on-disk record of a currently running agent. Each agent
// writes to ~/.reminal/active-<id>.json with mode 0600 so a casual `cat`
// can't leak the PIN, and removes its file on graceful shutdown.
// `reminal info` reads it so a user who cleared their terminal can
// recover the join details.
//
// Multiple agents can run on the same host concurrently — each gets its
// own active-<id>.json so `reminal list` can enumerate them. Kind tells
// shell agents and port-forwarders apart.
type Active struct {
	ID  string `json:"id"`
	PIN string `json:"pin"`
	// PinSealed is the PIN as it is kept on disk (see atrest); PIN is
	// filled from it on read and left empty in the file.
	PinSealed []byte `json:"pin_sealed,omitempty"`
	OpenURL   string `json:"open_url"`
	// Public: a port forward with no PIN gate (`reminal expose --public`).
	// Its PIN opens nothing, so it is never handed out with its link.
	Public    bool      `json:"public,omitempty"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
	// PidStartedAt is when the process currently identified by PID began — the
	// liveness anchor for the PID-reuse check. Distinct from StartedAt: a
	// Windows hot restart hands the SESSION to a fresh process, so the session
	// birth time and the serving process's start time diverge (on Unix, exec
	// keeps both). Zero in records written by older builds; the reuse check
	// then falls back to StartedAt.
	PidStartedAt time.Time `json:"pid_started_at,omitzero"`
	// PidIdent is, on Linux, the writer's boot and its start in that boot's
	// clock ticks (procIdentity): what reusedPID compares there, no clock
	// involved. Empty elsewhere, and in records written by older builds.
	PidIdent string `json:"pid_ident,omitempty"`
	// ShellPID is the session's shell, when the process serving the session
	// knows it for certain. The shell is not always under that process: on
	// Windows it hangs under a holder the first process of the session
	// started, and a hot restart hands the session to a new process that is
	// no ancestor of it. What runs in the session is then found by its
	// shell (NearestSessionPID, Enclosing). Zero in older records.
	ShellPID int `json:"shell_pid,omitempty"`
	// ShellIdent says which process ShellPID was when it was recorded
	// (ProcessIdentity). A pid is handed out again once its process ends: the
	// shell is taken for the session only while the process at ShellPID is
	// still that one.
	ShellIdent string `json:"shell_ident,omitempty"`
	// Kind distinguishes shell sessions ("" or "shell") from port
	// forwards ("port"). Empty means shell for back-compat with
	// records written before port-forwarding existed.
	Kind string `json:"kind,omitempty"`
	// Port is the local TCP port being forwarded. Set only when
	// Kind == "port"; zero otherwise.
	Port int `json:"port,omitempty"`
	// Version is the running binary's version. Written by port forwards from
	// the release that added in-place hot-swap onward; its ABSENCE on a port
	// record therefore means the forward predates hot-swap, so a `restart`
	// must not signal it (an old forward treats the signal as shutdown) —
	// the CLI tells the user to stop and re-expose instead. A shell session
	// writes it too, so the daemon can move one still on an older binary
	// after an upgrade (client/daemon_follow.go); empty on one from before.
	Version string `json:"version,omitempty"`
	// Headless is true when the agent was spawned with --headless (no
	// host terminal attached). Surfaced by `reminal list` so the user
	// can tell foreground vs. background sessions apart. Port forwards
	// are always headless — Headless is unset for them since Kind=="port"
	// already implies it.
	Headless bool `json:"headless,omitempty"`
	// Viewers is the live count of currently-attached viewers (updated by
	// the agent on every connect/disconnect event from the relay). Read
	// by `reminal info` and the "attach to existing?" prompt.
	Viewers int `json:"viewers,omitempty"`
	// RelayAt and RelayEdge are where the hosted relay serves this session
	// and where this machine's connection to it comes in, as the relay told
	// the agent when it last connected (protocol.RelayPlace). Empty when
	// the relay does not say (a relay of one's own).
	RelayAt   string `json:"relay_at,omitempty"`
	RelayEdge string `json:"relay_edge,omitempty"`
	// Away is how many of those viewers have their terminal out of sight — a
	// hidden tab, or another view over it. Viewers - Away are looking.
	Away int `json:"away,omitempty"`
	// Name is an optional human-friendly label set via `reminal new --name`
	// (or the positional `reminal new <name>`, and `reminal --name` for a
	// foreground session). Surfaced by `reminal list` and usable anywhere a
	// session ID is accepted (attach / kill / stop), so you don't have to
	// hunt for a random ID. Empty for unnamed sessions.
	Name string `json:"name,omitempty"`
	// Cwd is the working directory the session was started in, captured at
	// spawn. Shown by `reminal list` so a session is recognisable even
	// without a name ("the one in ~/project-x"). Empty for records written
	// before this field existed.
	Cwd string `json:"cwd,omitempty"`
	// Title is the most recent terminal title the inner shell emitted via an
	// OSC 0/2 escape — usually the cwd or the running command. Sniffed live
	// from the PTY by the agent so `reminal list` can show "running: npm run
	// dev" with zero user effort. Empty if the shell never set a title.
	Title string `json:"title,omitempty"`
	// LastActivity is the timestamp of the most recent PTY output, updated
	// (throttled) by the agent. Drives recent-first ordering in
	// `reminal list` and idle detection for `reminal prune`. Zero for
	// records written before this field existed — LastActive() falls back to
	// StartedAt in that case.
	LastActivity time.Time `json:"last_activity,omitempty"`
	// LastInput is when a person last typed into the session — at its own
	// terminal or from a viewer. Output alone cannot say whether anyone is
	// there: a program can redraw a clock forever, and a viewer can be a tab
	// left open. Zero until someone types.
	LastInput time.Time `json:"last_input,omitzero"`
	// AttnSince is when Attn last changed. HOW LONG a session has been parked
	// at a prompt is a signal of its own — the state alone cannot tell an
	// approval someone is about to click from one nobody is watching — and
	// only the agent that owns the session knows when it changed.
	AttnSince time.Time `json:"attn_since,omitzero"`
	// Attn is the detected attention state of the session's foreground agent:
	// "working", "input" (blocked awaiting the user), "done", "logged-out"
	// (its agent needs a login) or "limited" (held back by its service's
	// limit; see ResetsAt). Empty when no agent TUI is active (a bare shell) or the serving build predates this
	// field. Heuristic — see internal/client/attention_probe.go. Surfaced by
	// `reminal list` so you can tell which session needs you without attaching.
	Attn string `json:"attn,omitempty"`
	// ResetsAt is, while Attn is "limited" (the agent held back by its
	// service's usage or rate limit), when its notice says the limit resets.
	// Zero when it did not say, or for any other state.
	ResetsAt time.Time `json:"resets_at,omitzero"`
	// Shells is how many shells the foreground harness still has running. It
	// sits BESIDE Attn rather than inside it: a turn that ended having left a
	// build going is honestly "done", and folding that into "working" would
	// leave a session parked on a long-lived process looking busy for ever.
	// The count is what says whether done means finished.
	Shells int `json:"shells,omitempty"`
	// Agents is how many subagents of its own the foreground harness still
	// has running in the background, beside Attn for the same reason: a turn
	// that ended handing work to them is done, and not finished.
	Agents int `json:"agents,omitempty"`
	// Other is the rest of the background work the foreground harness still
	// has running, by kind as it names it ("monitor", "background task"),
	// beside Attn for the same reason.
	Other map[string]int `json:"other,omitempty"`
	// Scheduled is what the foreground harness has set to run later, as its
	// hook last said (Scheduled): beside Attn and never counted with the
	// work running above.
	Scheduled *Scheduled `json:"scheduled,omitempty"`
	// Fg is the name of the command holding the terminal's foreground — "bash",
	// "claude", "python3". It is what tells a session running an agent from one
	// that is a plain terminal doing a job of its own.
	Fg string `json:"fg,omitempty"`
	// FgSince is when Fg last changed — roughly when the foreground program
	// started. Lets the Machines view tell whether a running agent predates a
	// `reminal integrate` run (and so still lacks the tools until restarted).
	FgSince time.Time `json:"fg_since,omitzero"`
}

// LastActive returns the best available "last used" timestamp: LastActivity
// when the agent has recorded PTY output, falling back to StartedAt for
// freshly-started sessions and legacy records written before LastActivity
// existed. Used for recent-first ordering and idle detection.
func (a Active) LastActive() time.Time {
	if a.LastActivity.IsZero() {
		return a.StartedAt
	}
	return a.LastActivity
}

// IdleFor returns how long the session has gone without PTY activity as of
// now. A session with viewers attached is still "idle" by this measure if no
// bytes have flowed — callers that care about viewers (prune) check Viewers
// separately.
func (a Active) IdleFor(now time.Time) time.Duration {
	return now.Sub(a.LastActive())
}

// KindShell + KindPort are the canonical values of Active.Kind. New
// records always write one of these. Legacy records (pre-port-forward)
// with empty Kind are treated as KindShell.
const (
	KindShell = "shell"
	KindPort  = "port"
)

// IsPort reports whether this record is a port forward.
func (a Active) IsPort() bool { return a.Kind == KindPort }

// ReadActiveByPort returns the running port-forward bound to the given
// local port, or os.ErrNotExist if none. Scans ~/.reminal/ — cheap, the
// list is always small.
func ReadActiveByPort(port int) (*Active, error) {
	all, err := ReadAllActive()
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].IsPort() && all[i].Port == port {
			return &all[i], nil
		}
	}
	return nil, os.ErrNotExist
}

// activeDir returns ~/.reminal/. Created on demand by WriteActive.
func activeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".reminal")
	RefuseRealSessions(dir)
	return dir, nil
}

// activePath returns the per-session active record path. Used by
// WriteActive/ClearActive/lookup-by-id. ID must be non-empty.
func activePath(id string) (string, error) {
	if id == "" {
		return "", errors.New("active record requires a session id")
	}
	dir, err := activeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "active-"+id+".json"), nil
}

// WriteActive records the running session so `reminal info` / `reminal list`
// can find it. One file per session — multiple agents can coexist.
func WriteActive(a Active) error {
	_, err := WriteActiveReport(a)
	return err
}

// WriteActiveReport is WriteActive that also reports whether the PIN ended up
// sealed onto disk. pinSealed is true when there was no PIN to seal or the PIN
// was sealed; it is false only when a PIN was present but the keystore could
// not seal it right now (ErrLocked), so the record went to disk without it. A
// caller that must keep the PIN reachable (a port forward) can then re-write
// the record once the keystore is available, rather than serve for its whole
// life with no PIN in the record.
func WriteActiveReport(a Active) (pinSealed bool, err error) {
	p, err := activePath(a.ID)
	if err != nil {
		return false, err
	}
	if err := atrest.CheckWritable(); err != nil {
		return false, err // a test binary with the real HOME writes nothing here
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return false, err
	}
	// The PIN goes on disk sealed. A keystore that will not give the key up
	// right now leaves it out of the file rather than in the clear; `reminal
	// info` then shows no PIN until the next write.
	hadPIN := a.PIN != ""
	a.PinSealed = nil
	if a.PIN != "" {
		if blob, err := atrest.Seal(kindActivePIN, a.ID, []byte(a.PIN)); err == nil {
			a.PinSealed = blob
		}
		a.PIN = ""
	}
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return false, err
	}
	// Replaced whole, never rewritten in place: a reader (a restore deciding
	// whether this session is still running) must see the old record or the
	// new, never half of one.
	if err := writeFileAtomic(p, data); err != nil {
		return false, err
	}
	return !hadPIN || a.PinSealed != nil, nil
}

const kindActivePIN = "active-pin"

// ClearActive deletes this session's record. Idempotent — a missing file
// is not an error since the agent may be cleaning up after never having
// written (e.g., aborted startup).
func ClearActive(id string) error {
	p, err := activePath(id)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ClearActiveIfOwn deletes a session's record only if it is pid's — or no
// live process's. An agent ending must never take away the record of
// another agent running under the same id: that one rewrites its record
// only when something about it changes, and until then the session is
// missing from every list and cannot be reached by id. A record that cannot
// be read is left alone.
func ClearActiveIfOwn(id string, pid int) error {
	p, err := activePath(id)
	if err != nil {
		return err
	}
	a, err := readActiveRaw(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if a.PID != pid && pidAlive(a.PID) && !a.reusedPID() {
		return nil
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Liveness is what a session's record says of whether it is running.
type Liveness int

const (
	// Gone: no record, or one whose process has ended.
	Gone Liveness = iota
	// Running: a record whose process is alive.
	Running
	// Unknown: a record that cannot be read right now. Nothing that would
	// start the session again may take this as gone.
	Unknown
)

// ActiveState says whether a session is running, by its record and its
// process — Unknown when the record is there, was written since this machine
// started, and cannot be read.
//
// A record last written before this boot cannot be a running process's,
// whatever it says: it is Gone, readable or not. That is the case a restore
// exists for — a power cut — and the one that catches a record mid-write
// (older versions wrote it in place), leaving it cut short; taking that as
// "may be running" would keep its session from ever coming back.
func ActiveState(id string) Liveness {
	p, err := activePath(id)
	if err != nil {
		return Unknown
	}
	if writtenBeforeBoot(p) {
		return Gone
	}
	a, err := readActiveRaw(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// Not this user's: running if it is one this machine runs as
			// another user (OtherActive), never taken for gone and brought
			// back a second time.
			if _, ok := otherActiveByID(id); ok {
				return Running
			}
			return Gone
		}
		return Unknown
	}
	if pidAlive(a.PID) && !a.reusedPID() {
		return Running
	}
	return Gone
}

// ReadActiveByID returns one specific session's record if its PID is still
// alive. A stale record (process gone) is removed and (nil, os.ErrNotExist)
// is returned — `reminal list` / `reminal attach` should never surface a
// dead session.
func ReadActiveByID(id string) (*Active, error) {
	p, err := activePath(id)
	if err != nil {
		return nil, err
	}
	a, err := readActiveFile(p)
	if errors.Is(err, os.ErrNotExist) {
		// Not this user's: one this machine runs as another (OtherActive).
		if o, ok := otherActiveByID(id); ok {
			return o, nil
		}
	}
	if err != nil {
		return nil, err
	}
	if !pidAlive(a.PID) || a.reusedPID() {
		if os.Remove(p) == nil {
			logGoneWithoutAWord(a.ID, a.PID, "its record")
		}
		return nil, os.ErrNotExist
	}
	return a, nil
}

// PeekActiveByID reads the record for id WITHOUT removing a dead one (unlike
// ReadActiveByID), so a caller polling for a session mid-restart — the old
// process gone, the successor's record a moment from being written — can never
// delete that fresh record and drop a live session. The record is returned as
// stored; the caller checks Alive() itself. ok is false when there is none.
func PeekActiveByID(id string) (a *Active, ok bool) {
	p, err := activePath(id)
	if err != nil {
		return nil, false
	}
	if rec, err := readActiveFile(p); err == nil {
		return rec, true
	} else if errors.Is(err, os.ErrNotExist) {
		if o, ok := otherActiveByID(id); ok {
			return o, true
		}
	}
	return nil, false
}

// pidReuseTolerance absorbs the small, always-negative gap between when a process
// starts (per the OS) and when it writes its StartedAt (a moment later, from
// inside the process). A process whose start time is MORE than this after the
// record was written can only be a different process that inherited a recycled
// PID — so the recorded session is dead.
const pidReuseTolerance = 60 * time.Second

// SelfStartTime returns this process's own kernel start time for stamping
// into Active.PidStartedAt — falling back to "when first asked" on platforms
// without a reader, which is still a safe (early) anchor. Cached: the value
// must stay constant across record rewrites.
func SelfStartTime() time.Time {
	selfStartOnce.Do(func() {
		if t, ok := procStartTime(os.Getpid()); ok {
			selfStart = t
			return
		}
		selfStart = time.Now()
	})
	return selfStart
}

var (
	selfStartOnce sync.Once
	selfStart     time.Time
)

// SelfIdentity returns this process's own procIdentity for stamping into
// Active.PidIdent: "" where there is none. Cached, as SelfStartTime.
func SelfIdentity() string {
	selfIdentOnce.Do(func() { selfIdent, _ = procIdentity(os.Getpid()) })
	return selfIdent
}

var (
	selfIdentOnce sync.Once
	selfIdent     string
)

// pidAnchor is the timestamp pidReused compares the process's kernel start
// time against: the recorded process start when present, else the session
// birth (legacy records, where the two coincide).
func (a Active) pidAnchor() time.Time {
	if !a.PidStartedAt.IsZero() {
		return a.PidStartedAt
	}
	return a.StartedAt
}

// pidKernelTolerance is how far two reads of one process's kernel start time
// may differ: its rounding to the second, and a little.
const pidKernelTolerance = 2 * time.Second

// reusedPID reports whether a's PID now names another process than the one
// that wrote a. A restart within pidReuseTolerance of a session's start (a
// container, whose PIDs count from 1 again, a machine crashing in its first
// minute) found a process of the new boot at the session's old PID, took the
// session as still running, and never restored it. So a record says which
// process wrote it, exactly:
//   - on Linux, PidIdent: another boot, or another start in its ticks, is
//     another process, and the same is the same, whatever the clock did;
//   - elsewhere, PidStartedAt, the kernel's start time as it was taken, which
//     no later clock step moves: a start later than it, past its rounding,
//     is another process (one-sided: a PID taken again is always a later
//     process's).
//
// A record without them (an older build's) keeps the wide pidReuseTolerance,
// as does a Linux one without PidIdent: its start time is boot time plus
// ticks, and boot time moves with every clock step either way.
func (a Active) reusedPID() bool {
	if a.PidIdent != "" {
		id, ok := procIdentity(a.PID)
		return ok && id != a.PidIdent
	}
	if a.PidStartedAt.IsZero() || !startTimeSteady {
		return pidReused(a.PID, a.pidAnchor())
	}
	start, ok := procStartTime(a.PID)
	if !ok {
		return false
	}
	return start.After(a.PidStartedAt.Add(pidKernelTolerance))
}

// startTimeSteady says procStartTime gives a process's start time as it was
// taken (macOS, Windows), not one made anew of the clock on each read (Linux).
var startTimeSteady = runtime.GOOS != "linux"

// pidReused reports whether the process currently at pid started meaningfully
// AFTER the session recorded startedAt — i.e. the OS reused the PID for an
// unrelated process (which otherwise passes pidAlive and lingers as a phantom
// row in `reminal list`). Conservative by design: if the platform can't report a
// start time, or the record predates StartedAt tracking, it returns false, so a
// live session is never pruned on missing evidence.
func pidReused(pid int, startedAt time.Time) bool {
	if startedAt.IsZero() {
		return false
	}
	start, ok := procStartTime(pid)
	if !ok {
		return false
	}
	return start.After(startedAt.Add(pidReuseTolerance))
}

// ReadAllActive scans ~/.reminal/ for active-*.json files, drops any
// whose PID is no longer alive (and removes their stale files), and
// returns the rest sorted by started_at ascending (oldest first).
func ReadAllActive() ([]Active, error) {
	dir, err := activeDir()
	if err != nil {
		return nil, err
	}
	// No folder is no session of this user's own; those run as another
	// user are still listed below.
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var out []Active
	now, seen := time.Now(), map[string]activeRec{}
	for _, ent := range entries {
		name := ent.Name()
		if !strings.HasPrefix(name, "active-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		full := filepath.Join(dir, name)
		a, err := readActiveListed(dir, full, ent, now, seen)
		if err != nil {
			continue // skip corrupt entries silently — best-effort enumeration
		}
		if !pidAlive(a.PID) || a.reusedPID() {
			delete(seen, full)
			// The one that removes the record says so, once.
			if os.Remove(full) == nil {
				logGoneWithoutAWord(a.ID, a.PID, "its record")
			}
			continue
		}
		out = append(out, *a)
	}
	keepActiveRecs(dir, seen)
	askPINs(out)
	// And the sessions this machine runs as another user (OtherActive): one
	// of the same id as this user's own is this user's.
	for _, o := range otherActive() {
		if !slices.ContainsFunc(out, func(a Active) bool { return strings.EqualFold(a.ID, o.ID) }) {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out, nil
}

// ReadActiveStateByID is the running session id's record as ReadAllActive
// would list it, read from that session's record alone: its id matched in
// any case, the one started first of several, this user's own before one
// this machine runs as another user (OtherActive). A record of it whose
// process is gone is removed, as there. No other record is read and no
// session is asked for its PIN, so the PIN may be empty.
//
// The record is found among the folder's names, never by a path made of
// id, so an id of any case finds it on any file system, and no id reads a
// file other than a session's record.
func ReadActiveStateByID(id string) (Active, bool) {
	var own []Active
	if dir, err := activeDir(); err == nil {
		entries, _ := os.ReadDir(dir)
		for _, ent := range entries {
			name := ent.Name()
			if !strings.HasPrefix(name, "active-") || !strings.HasSuffix(name, ".json") ||
				!strings.EqualFold(strings.TrimSuffix(strings.TrimPrefix(name, "active-"), ".json"), id) {
				continue
			}
			full := filepath.Join(dir, name)
			a, err := readActiveOpened(full)
			if err != nil {
				continue
			}
			if !pidAlive(a.PID) || a.reusedPID() {
				if os.Remove(full) == nil {
					logGoneWithoutAWord(a.ID, a.PID, "its record")
				}
				continue
			}
			if strings.EqualFold(a.ID, id) {
				own = append(own, *a)
			}
		}
	}
	if a, ok := firstStarted(own); ok {
		return a, true
	}
	if OtherActive == nil {
		return Active{}, false
	}
	var others []Active
	for _, o := range OtherActive() {
		if strings.EqualFold(o.ID, id) {
			others = append(others, o)
		}
	}
	return firstStarted(others)
}

// firstStarted is the record of recs started first, if any.
func firstStarted(recs []Active) (Active, bool) {
	if len(recs) == 0 {
		return Active{}, false
	}
	first := recs[0]
	for _, a := range recs[1:] {
		if a.StartedAt.Before(first.StartedAt) {
			first = a
		}
	}
	return first, true
}

// AskAtOnce is how many running sessions are asked something at the same
// time: their PINs here, a sign-out in the client's RekeySessions.
const AskAtOnce = 32

// askPINs asks each live session whose PIN its record could not give for
// it (PINFromSession), at most AskAtOnce at a time, so many such records
// take a few of its time limits, not one per record.
func askPINs(recs []Active) {
	if PINFromSession == nil {
		return
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, AskAtOnce)
	for i := range recs {
		if !recs[i].needsAskedPIN() {
			continue
		}
		wg.Add(1)
		go func(a *Active) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			a.PIN = PINFromSession(a.PID)
		}(&recs[i])
	}
	wg.Wait()
}

// needsAskedPIN: no PIN opened from the record (older versions always wrote
// one), and not a port's record, which has none.
func (a *Active) needsAskedPIN() bool { return a.PIN == "" && a.Kind != KindPort }

// ReadActive returns the single active session if exactly one is running.
// Errors with os.ErrNotExist if none are running. Returns the first (oldest)
// when multiple exist — callers that care about disambiguation should use
// ReadAllActive or ReadActiveByID directly.
//
// Kept for back-compat with single-session callers (info, doctor) where
// "the running session" is unambiguous in the common case.
func ReadActive() (*Active, error) {
	all, err := ReadAllActive()
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, os.ErrNotExist
	}
	a := all[0]
	return &a, nil
}

// writtenBeforeBoot says p was last written before this machine started.
// Unknown boot time, or no file: false.
func writtenBeforeBoot(p string) bool {
	boot, ok := bootTimeFn()
	if !ok {
		return false
	}
	fi, err := os.Stat(p)
	return err == nil && fi.ModTime().Before(boot)
}

// bootTimeFn is bootTime, replaced in tests.
var bootTimeFn = bootTime

// readActiveRaw is a record as it is on disk: no PIN opened or asked for.
func readActiveRaw(path string) (*Active, error) {
	data, err := readRecord(path, maxActiveRecord)
	if err != nil {
		return nil, err
	}
	var a Active
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

func readActiveFile(path string) (*Active, error) {
	a, err := readActiveOpened(path)
	if err != nil {
		return nil, err
	}
	// No PIN it could open: ask the running session itself.
	if a.needsAskedPIN() && PINFromSession != nil {
		a.PIN = PINFromSession(a.PID)
	}
	return a, nil
}

// readActiveOpened is a record with its sealed PIN opened when it can be;
// a PIN it cannot open is left "" (readActiveFile and askPINs ask the
// session).
func readActiveOpened(path string) (*Active, error) {
	data, err := readRecord(path, maxActiveRecord)
	if err != nil {
		return nil, err
	}
	return ParseActiveRecord(data)
}

// ParseActiveRecord is a record read from data, its sealed PIN opened when
// it can be (a PIN it cannot open is left "").
func ParseActiveRecord(data []byte) (*Active, error) {
	var a Active
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, err
	}
	if a.PIN == "" && len(a.PinSealed) > 0 {
		if pin, err := atrest.Open(kindActivePIN, a.ID, a.PinSealed); err == nil {
			a.PIN = string(pin)
		}
	}
	a.PinSealed = nil
	return &a, nil
}

// MaxActiveRecord is the most of a record that is read.
const MaxActiveRecord = maxActiveRecord

// Alive says whether the record's process is still the one that wrote it:
// alive, not a zombie, its PID not reused since.
func (a Active) Alive() bool { return pidAlive(a.PID) && !a.reusedPID() }

// PINFromSession asks a running session for its PIN (set by the client
// package: over the session's own control socket). Used only when the copy
// in its record cannot be opened.
var PINFromSession func(pid int) string

// OtherActive, where set, is the records of the running sessions this
// machine runs as another user — its session user, reminal itself running
// as root (set by the client package, which reads and checks them as that
// user's: sessionUserActive). They are this machine's sessions too, kept in
// that user's home: ReadAllActive, ReadActiveByID and ActiveState find them
// after this user's own. Nothing here writes or removes them.
var OtherActive func() []Active

// otherActive is OtherActive's records, its PINs asked where its record could
// not give them; none where it is not set.
func otherActive() []Active {
	if OtherActive == nil {
		return nil
	}
	recs := OtherActive()
	askPINs(recs)
	return recs
}

// otherActiveByID is the running session id among otherActive's, if any.
func otherActiveByID(id string) (*Active, bool) {
	if OtherActive == nil {
		return nil, false
	}
	for _, a := range OtherActive() {
		if strings.EqualFold(a.ID, id) {
			if a.needsAskedPIN() && PINFromSession != nil {
				a.PIN = PINFromSession(a.PID)
			}
			return &a, true
		}
	}
	return nil, false
}

// pidAlive returns true if a process with this PID exists and is reachable.
// On Unix this is the standard signal-0 probe; on Windows proc.Alive opens the
// process handle and checks the exit code. No side effects either way.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if !proc.Alive(pid) {
		return false
	}
	// Signal 0 succeeds for a zombie too — the PID lingers in the process table
	// until its parent reaps it. Such a session is defunct (can't be attached or
	// signalled), so treat it as dead; ReadAllActive then prunes its stale record
	// instead of showing it in `reminal list` forever.
	return !pidIsZombie(pid)
}

// ProcStartTime is when the process now at pid was started, per the kernel,
// and whether that could be read (not on every platform).
func ProcStartTime(pid int) (time.Time, bool) { return procStartTime(pid) }
