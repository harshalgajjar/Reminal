// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	xterm "golang.org/x/term"
	"reminal/internal/config"
	"reminal/internal/crypto"
	"reminal/internal/protocol"
	"reminal/internal/pty"
	"reminal/internal/session"
)

// scrollbackBytes caps the in-memory replay buffer. 2 MiB is enough for a
// full screen of escape codes plus thousands of lines of plain output.
const scrollbackBytes = 2 * 1024 * 1024

// maxSnapshotPlaintext bounds a snapshot's plaintext so the ENCRYPTED frame
// (base64 ~4/3 inflation + screen + wrapper) stays under the relay's 1 MiB WS
// frame limit — the snapshot is one un-chunked frame, and a larger one is dropped
// by the relay, breaking reconnect. 640 KiB plaintext → ~0.9 MiB encrypted, a
// safe margin under 1 MiB; still thousands of lines of history.
const maxSnapshotPlaintext = 640 * 1024

// maxRelayMessageBytes caps a single WS frame the agent/viewer reads from the
// (untrusted, see directoryhost) relay. Without it gorilla reads an unbounded
// frame into memory, so a malicious or rogue relay could OOM the client with one
// giant message. 2 MiB sits well above any legit frame — the relay caps forwarded
// frames at 1 MiB (maxDirMessageBytes) and large payloads are chunked under that —
// while still firmly bounding memory. Mirrors the directory connections' cap.
const maxRelayMessageBytes = 2 * 1024 * 1024

// reconnect timing
const (
	initialBackoff = 1 * time.Second
	maxBackoff     = 30 * time.Second
	stableThresh   = 30 * time.Second
	// readDeadlineAgent bounds how long an agent-side WS read can sit idle
	// before we declare the connection dead and reconnect. With viewer
	// pings every 30s under normal operation this is well above the noise
	// floor; it mainly catches half-open TCP that the OS hasn't noticed.
	readDeadlineAgent = 60 * time.Second
	// wsWriteWait bounds a single WS write. Without it, gorilla's WriteMessage
	// blocks forever if the peer stops reading (its send buffer fills) — and
	// since writes hold writeMu, that wedges the whole connection with no
	// recovery, because the read deadline keeps resetting while the peer is
	// still sending. 30s is well above a slow-mobile flush yet bounds the hang.
	wsWriteWait = 30 * time.Second
)

type Agent struct {
	sessionID string
	// controlPeerUID says who is at the other end of a control connection;
	// nil is peerUID. A test sets it on its own Agent.
	controlPeerUID func(net.Conn) (uint32, bool)
	// speech is voice: who listens, and whether they talked over it (speech.go).
	speech speechState
	pin    string
	// pinHash is the legacy bcrypt(PIN) credential. Still generated (and carried
	// across hot-restart) so we can prove control of a pre-existing session while
	// migrating it, but it is only sent to the relay when sendPinHash is set.
	pinHash string
	// nextPIN / nextPinHash are set by `reminal repin` and by a re-key
	// (rekeyNow), just before the hot-restart that puts them into effect (see
	// carriedPIN).
	nextPIN, nextPinHash string
	// nextRevoked are the revoke revisions read when that re-key was decided,
	// carried across the restart as the successor's baseline so a revoke that
	// lands during the restart is not missed (restart_revoked.go). nil for a
	// plain restart, which carries revokedAt instead.
	nextRevoked *revokeRevisions
	// token is the high-entropy reattach credential (Level B). It replaces
	// pinHash so the relay never holds any PIN-derived, offline-crackable value.
	// Always sent on auth for new-format sessions.
	token string
	// sendPinHash is true only while migrating a legacy (pin_hash-registered)
	// session: the agent presents pinHash once alongside its new token to prove
	// control, then clears this so later reconnects are token-only and the
	// bcrypt value stops crossing the wire.
	sendPinHash bool
	webURL      string
	shell       string
	version     string // running binary's version, shown in banner + exit summary
	box         *crypto.Box
	sessionKey  []byte // 32-byte AES key wrapped per-viewer via EKE; see crypto/kex.go
	// revokedAt are the revoke revisions as they were when this process
	// began, under the session key (and PIN) it has: one that differs now
	// (revision.go) is a device revoked since, which a re-key acts on (the
	// rekey verb, the session's own check, a handshake). nil: none recorded.
	revokedAt *revokeRevisions
	rekeying  atomic.Bool // a rekey's restart under way: more rekeys wait for the next process
	// rekeyRetryAt (unix nanoseconds) is when a re-key whose restart failed
	// may be tried again; until then the session hands its key to no one.
	rekeyRetryAt atomic.Int64
	// restartFn is executeRestart; a test says what a restart does.
	restartFn func() error
	// machine is set for the machine-mode agent (AgentOptions.Machine). It has
	// no PTY: everything terminal-shaped is refused at the reader, and the
	// handlers that touch the shell check a.term for nil.
	machine bool
	// daemonHost is true only when the machine-mode agent runs inside the
	// standalone, service-managed daemon (RunDaemon) — the one process whose
	// exit gets restarted for us. A machine channel served in-process by a
	// session or tunnel host (no daemon installed) has this false, so upgrade
	// must NOT os.Exit it out from under the user's live shell.
	daemonHost bool
	// spawn creates a detached session on this host for TypeNewSession. A
	// field so tests can watch it; nil means Spawn.
	spawn func(name, cwd string) (*SpawnedSession, error)
	// integrate runs this binary's `integrate` subcommand for TypeDirIntegrate.
	// A field so tests can watch it; nil means runIntegrateCommand.
	integrate func(args []string) ([]byte, error)
	// dirLimits rate-limits the machine channel's actions (machine mode only).
	dirLimits *dirLimits
	// dirUnanswered counts requests over even the busy allowance: the only
	// ones the machine channel leaves unanswered (dirBusy).
	dirUnanswered atomic.Int64

	buf  *scrollback
	term *pty.Session
	// shellCgroup is how starting the shell in pty.ShellCgroupEnv's cgroup went
	// (nil: not asked for); said in the startup handshake.
	shellCgroup *pty.ShellCgroup
	// restoring: this agent is bringing a session back after its machine
	// restarted — its identity is the old one, its shell is new. restoreRun
	// resumes the agent that was running; restoreSeq is the scrollback last
	// saved for a restore; stopSignal, that a signal (not the shell) ended
	// the session, so it may come back. See restore.go.
	restoring bool
	// restoreWoke: what brought it back was a wake from sleep (restoreBanner).
	restoreWoke bool
	// restoreAgentSeen: since this restore, the agent has been seen running
	// again — so a prompt now means it was quit, not that it is still coming
	// back. Touched only by saveRestore, under restoreMu.
	restoreAgentSeen bool
	// agentLastSeen: when a save last found a coding agent in front. Its
	// conversation and since when this session has had it: restoreConv,
	// restoreConvSince. All touched only by saveRestore, under restoreMu.
	agentLastSeen    time.Time
	restoreConv      string
	restoreConvSince time.Time
	restoreRun       string
	restoreNote      string
	restorePlan      func() (run, note string)
	restoreSeq       uint64
	stopSignal       atomic.Bool
	// endSignal is the signal this session was told to stop with (its name),
	// and endedOnce keeps its "ended" line to one (ended.go).
	endSignal atomic.Value
	// shellIdent: which process the shell's pid is, as first taken.
	shellIdentMu  sync.Mutex
	shellIdentPID int
	shellIdentIs  string
	endedOnce     sync.Once
	// hungUp: the session's own terminal closed (SIGHUP), and termHost is
	// what held it, so settleRestore can tell a tab closed on purpose (its
	// host carries on) from a terminal app quitting or the machine going
	// down (its host goes too). See tabClosed.
	hungUp   atomic.Bool
	termHost termHost
	// restoreMu makes saveRestore one at a time, so two saves can never
	// interleave their reads and writes of the restore state.
	restoreMu sync.Mutex
	// restoreSettled: the session ended and its record was settled
	// (settleRestore); no save after it writes the record again. Under
	// restoreMu.
	restoreSettled bool
	// savedFg is the agent the last record this process saved names
	// (savedFgKnown: one was saved, or read at its first save): what says a
	// save is about to forget one (session.LogRestore). Under restoreMu.
	savedFg, savedConv string
	savedFgKnown       bool
	// restoreWrittenSum, restoreWrittenAt and restoreWrittenStamp are the
	// record this process last wrote: what it held (restoreSum), when, and
	// its file. A timed save of the same is left out (restoreUnchanged).
	// Under restoreMu.
	restoreWrittenSum   [sha256.Size]byte
	restoreWrittenAt    time.Time
	restoreWrittenStamp restoreFileStamp

	// screen is a headless terminal emulator fed the same plaintext output
	// that goes to viewers. On a fresh attach we serialize its current state
	// (screen + scrollback) into a single snapshot paint instead of replaying
	// the whole raw output history — so joining is instant regardless of how
	// long the session has run, and the viewer can still scroll back. Guarded
	// by screenMu (composite reads during snapshot must not race Write/Resize).
	// nil when snapshots are disabled (REMINAL_SNAPSHOT=0) — then we fall back
	// to raw replay.
	screen   *sessionScreen
	screenMu sync.Mutex
	// The PTY's last resize, the program's last output and its last end of
	// a synchronized update (ESC[?2026l), as UnixNano: a joiner's snapshot
	// waits for the redraw a resize asks for (settleAfterResize).
	ptyResizedAt, outputAt, syncEndAt atomic.Int64

	scrollbackLines int // history lines included in a snapshot (0 = screen only)
	// Captured-frame resize segments (see dropResizeRepaints): an inline TUI repaints
	// its bounded frame on every resize; when that frame is taller than the viewer the
	// overflow scrolls a stale copy into scrollback. Each segment records WHERE that
	// resize's overflow can land (position: the emulator never reflows scrollback, so
	// indices are stable) and WHAT it can contain (the words on screen at that exact
	// resize — the only content its repaint can re-emit). Dropping requires BOTH to
	// match, so genuine output interleaved with a resize burst is untouchable — the
	// flaw that sank the v2.3.0 position-only band (it swallowed everything between
	// two resizes, including a fresh agent's entire history). Guarded by screenMu.
	resizeSegs []resizeSeg
	// segsGen counts every change to resizeSegs, so a cached snapshot history
	// (joinHistory) is of the segments it was made with. Guarded by screenMu.
	segsGen uint64
	// resizedAt is when the screen last changed size. A resize makes every
	// program redraw, and a redraw is output: for attnResizeGrace after it
	// the attention probe does not read a changing screen as "working".
	// Guarded by screenMu.
	resizedAt time.Time
	// inputBlockWho/At throttle the "your input is going nowhere" notice to one
	// per obstruction per minute (see noteInputBlocked). Guarded by winMu.
	inputBlockWho string
	inputBlockAt  time.Time
	// hostMirror filters the PTY stream on its way to the host terminal (only
	// the host's — viewers get the raw bytes). Touched solely by pumpPTY.
	hostMirror hostMirror
	// sbLen is the emulator scrollback length as of the last record(), used to
	// spot a shrink (an app's ESC[3J) and retire the now-stale segment indices
	// above. Guarded by screenMu.
	sbLen int
	// conhostClear owns ConPTY's WriteClearScreen in the recorded stream
	// (emulator + viewers). CSI 3 J is never reminal history; CUP+ED2 is
	// dropped only while a Resize we issued is still echoing. See
	// conhostClearFilter. Guarded by screenMu.
	conhostClear conhostClearFilter
	// screenNotices are notices for the terminal kept while screenMu is held
	// (notifyLocked), given as it is let go (unlockScreen). Guarded by screenMu.
	screenNotices []string
	// screenLogs are lines for the session's events log kept the same way,
	// kept as it is let go. Guarded by screenMu.
	screenLogs []string
	// screenLost is what this session keeps of its copies of the screen
	// that failed, and when one is made again (rebuildScreenLocked).
	// Guarded by screenMu.
	screenLost      screenLoss
	scrollbackBytes int // byte cap on a snapshot's history (0 = no cap)

	writeMu sync.Mutex // serializes WS writes; safe across sender/reader goroutines
	seal    sealState  // sealed session frames (sealedframes.go)
	bare    barePacer  // bare read-only requests (barepace.go)
	termIn  termOrder  // numbered terminal input typed (termchannel.go)
	// termType types it into the terminal, off the paths that bring it
	// (termtypist.go).
	termType termTyping

	// PIN-handshake allowance. Each pake_init we answer is one online PIN
	// guess (CPace, crypto/cpace.go: a handshake tests one candidate), so a
	// token bucket here bounds guessing. The relay sees no PIN and keeps no
	// lockout of its own; it only paces handshakes per address.
	kexMu         sync.Mutex
	kexTokens     float64
	kexLongTokens float64                  // the long-term allowance; see kexLongBurst
	kexSrc        map[string]*kexSrcBucket // per-source share; see allowKexFrom
	kexProven     map[string]time.Time     // sources that proved the PIN; see markProvenSource
	kexOwed       map[string]int           // a proven source's answered handshakes yet to prove it; see kexOwedMax
	kexLastSrc    string                   // the two most recent distinct sources (otherSourceSeen)
	kexLastAt     time.Time
	kexPrevSrc    string
	kexPrevAt     time.Time
	kexLast       time.Time
	kexBackoff    kexBackoff // escalating wait for unproven sources; see kexBackoffFirst

	// Owner handshakes get their own allowance. An own_init is not a PIN
	// guess: it carries an Ed25519 signature over a transcript bound to this
	// session and to the device's own key, so nobody without an enrolled
	// private key can produce one. What it can cost us is the verification,
	// so the bucket bounds that — and a proof that checks out refunds its
	// token (see handleOwnerInit), which means noise from strangers can never
	// use up an owner's ability to connect.
	ownMu     sync.Mutex
	ownTokens float64
	ownLast   time.Time
	// ownClock is the owner-handshake allowance's clock: the wall clock when
	// nil. A test holds it still, so how long a burst takes (a slow -race
	// run took 22 s for 32) never refills the bucket it is draining.
	ownClock func() time.Time
	// ownSeen is the viewer ephemerals an owner handshake has lately been
	// answered for. A device makes a fresh one for every connect, so one seen
	// again is a replay of an own_init: not answered, its token not given
	// back, and no window opened for viewers from before sealed frames.
	ownSeen map[string]time.Time

	// localActive gates whether pumpPTY echoes shell output to the host's
	// stdout. Set when Run() puts the local terminal into raw-attached mode
	// so the user can drive the shell from the agent's terminal directly.
	localActive bool
	// hostEscape closes when the host user presses Ctrl-] (or `reminal kill`
	// asks over the control socket); the main loop treats it the same as a
	// graceful shutdown signal so defers still run. Close it through
	// requestShutdown — more than one goroutine can reach for it.
	hostEscape     chan struct{}
	hostEscapeOnce sync.Once

	// startedAt is set once in Run() and used to keep session.Active's
	// started_at stable when we rewrite the file on viewer-count changes.
	startedAt time.Time

	// name + cwd are session identity. name comes from `reminal new --name` /
	// `reminal --name` (empty if unnamed). cwd starts as os.Getwd() at
	// construction but is refreshed from the shell's live working directory
	// (see refreshCwd) so `reminal list` follows the shell as it cd's.
	// Persisted into the active record; resolveActive also matches on them.
	name string
	cwd  string
	// metaMu guards title + lastActivity + cwd, which the pumpPTY and
	// meta-flush goroutines write while activeRecord reads them.
	metaMu       sync.Mutex
	relayPlace   protocol.RelayPlace // where the relay serves this session, as it last said (authenticate)
	title        string
	lastActivity time.Time
	// bracketedPaste is whether the foreground program asked for pasted text
	// to arrive wrapped in markers (DECSET 2004); pasteCarry holds the tail of
	// the last PTY chunk so a mode sequence split across two reads is still
	// seen. See inject.go.
	bracketedPaste atomic.Bool
	pasteCarry     []byte
	lastInput      time.Time // a person typing, not programs printing (session.Active.LastInput)
	// typing is whether keys left something unsent on the input line, for a
	// sleep to name as a loss (inputLine). Under metaMu.
	typing inputLine
	// justTyped is the agent last started by a line typed at the shell's
	// prompt (feedTyping), for its restore record before the agent is seen
	// in front (saveRestore). Under metaMu.
	justTyped typedAgent
	// restBase is the processes on its terminal when the agent in front
	// (restBaseFG, its attnFGAt) first came to rest, for a sleep to tell
	// what it left running since (noteRestBase). Under metaMu.
	restBase   map[procKey]bool
	restBaseFG time.Time
	// firstTurn is when the agent run in front (its attnFGAt) began its
	// first turn, by its hook or its screen: what it started from then is its
	// work, never its baseline. hookTurn is the same by its hook alone, which
	// never takes the agent starting up for a turn (ownHelpers). Under metaMu.
	firstTurn, hookTurn runFirst
	// attnState is the detected attention state of the foreground agent —
	// "working", "input" (awaiting the user), "done", or "" (no agent / bare
	// shell). Written by the attention detector goroutine, read by activeRecord
	// so `reminal list` shows which session needs you without attaching.
	attnState string
	// attnSince is when attnState last changed. How LONG a session has been
	// parked at a prompt says more than the state alone — it can't tell a
	// click-through from an hour of nobody looking.
	attnSince time.Time
	// attnFGAt is when attnFG last changed: a harness that has only just
	// started is drawing itself, and keys typed into it then are lost.
	attnFGAt time.Time
	// hookVersions: by agent, the version its binary in front said
	// (hookheal.go); guarded by metaMu.
	hookVersions hookHealVersion
	// attnTurnAt is when attnState last turned "working": a turn seen, by
	// the agent's hook or its screen. What says the conversation in front
	// was written at all (restore's NoTurn).
	attnTurnAt time.Time
	// agentGoneAt is when the attention probe saw an agent reminal can
	// resume leave the foreground (guarded by metaMu): what a restore
	// record's save judges a person's quit keys against (typedToQuit).
	agentGoneAt time.Time
	// fgFallback is the foreground found among the shell's children, where
	// the console cannot say (Windows), as of fgFallbackAt.
	fgFallback   string
	fgFallbackAt time.Time
	// attnShells is how many shells the foreground harness says it still has
	// running. Reported beside the state, not folded into it: a turn that ended
	// having left work going is still "done", and the count is what says whether
	// done means finished.
	attnShells int
	// attnAgents is how many subagents of its own it says it still has
	// running in the background (its hook; see attnHookBackground).
	attnAgents int
	// attnOther is the rest of the background work it says it still has
	// running, by kind ("monitor", "background process", "background work";
	// attn_background.go).
	attnOther map[string]int
	// attnScheduled is what it has set to run later, as its hook last said:
	// apart from the work running (session.Scheduled).
	attnScheduled *session.Scheduled
	// attnFG is the command in the terminal's foreground, as the attention
	// detector last saw it. Written to the session record so a list can tell
	// an agent from a plain terminal.
	attnFG string
	// attnPrevFG is the program that was in front before attnFG (never ""):
	// what a harness that just exited leaves its last words as
	// (noteHarnessHealth).
	attnPrevFG string
	// harness is whether the agent in this session can work at all — its
	// login; guarded by metaMu (harnesshealth.go).
	harness harnessHealth
	// limit is whether the agent here is held back by its service's usage
	// or rate limit, and until when; guarded by metaMu (harnesslimit.go).
	limit harnessLimitState
	// metaDirty is set by pumpPTY when title or lastActivity changed since
	// the last on-disk flush; the meta-flush loop clears it when it writes.
	// Keeps idle sessions from churning the active record.
	metaDirty atomic.Bool
	// metaKick asks metaFlushLoop for an immediate flush (buffered 1, best
	// effort) — used when the shell ANNOUNCES a cwd change via OSC so `list`
	// reflects a cd in ~instantly instead of at the next 10s tick.
	metaKick chan struct{}
	// cwdFromOsc marks that this shell emits cwd escapes (OSC 7 / OSC 9;9),
	// which are exact and event-driven; while true, the polled probe in
	// refreshCwd stands down so a stale poll can't overwrite a fresh event.
	// Guarded by metaMu.
	cwdFromOsc bool
	// curViewers caches the latest relay-reported viewer count so the
	// meta-flush loop can rewrite the record without losing it (the
	// viewer-count path passes the count explicitly; the meta path can't).
	curViewers atomic.Int32
	// OSC title-parser state, touched only by pumpPTY's goroutine. oscState
	// is the small state machine in feedTitle; oscBuf accumulates the body
	// of an in-progress OSC 0/2 sequence across PTY read boundaries.
	oscState int
	oscBuf   []byte
	// viewersMu guards viewers — the in-memory list of connect timestamps,
	// one per currently-attached viewer. We can't perfectly identify which
	// viewer disconnected (relay only sends a count delta), so we use a
	// truncate-from-end approximation: append on connect, drop newest on
	// disconnect. Imperfect but useful enough for `reminal clients`.
	viewersMu sync.Mutex
	viewers   []time.Time
	// pendingUploads holds in-flight chunked uploads keyed by upload_id.
	// Each viewer's upload arrives as a sequence of TypeUpload messages
	// (chunked because Cloudflare DOs cap WS frames at 1 MiB); we
	// reassemble in this map and finalize when all chunks have arrived.
	uploadsMu      sync.Mutex
	pendingUploads map[string]*pendingUpload
	// paused is set by `reminal stop` (via SIGUSR1). When set, the main
	// reconnect loop stops trying to reach the relay and the local shell
	// keeps running on the host terminal as a plain interactive session.
	paused atomic.Bool
	// recordMu makes "not paused, so write the record" one step against
	// pause's "paused, so clear it": without it a write that checked just
	// before a pause lands just after it, and the stopped session's record
	// is back, listed as sharing.
	recordMu sync.Mutex
	// afterPausedCheck, for tests, runs between that check and the write.
	afterPausedCheck func()

	// restarting marks a Windows hot restart in flight: the session record on
	// disk belongs to the SUCCESSOR process now, so this (old) agent's exit
	// paths must not clear it. The holder superseding our PTY connection makes
	// Run() return through the normal shell-exit cleanup concurrently with
	// executeRestart's own exit — both paths honor this flag. Never set on
	// Unix (exec-based restart runs no defers at all).
	restarting atomic.Bool
	// converting is the terminal phase of a FOREGROUND Windows restart: the
	// console is being handed to the in-process viewer. pumpHostStdin exits
	// on this (and only this) so a transient/failed restart never kills the
	// host keyboard permanently.
	converting atomic.Bool
	// notes holds this machine's window annotations, published by `reminal mcp`
	// over the control socket and mirrored to viewers. Nil until first use.
	notes *noteStore

	// outageSaid is whether this relay outage has been told to the terminal
	// yet. A session retries every 30s for as long as the relay is out of
	// reach, and a line printed on every try scrolls away what the person
	// had there: an outage is said once, and its end once. Only the Run
	// loop touches it.
	outageSaid bool

	// currentConnMu guards currentConn so the SIGUSR1 handler can close
	// the live WS the moment a pause is requested, instead of waiting up
	// to readDeadline (60s) for the read to time out.
	currentConnMu sync.Mutex
	currentConn   *websocket.Conn
	// relayLinkNow watches the relay socket runConnection serves; relayNext
	// is a second socket it switched to, for the next runConnection; the
	// last switch and how many came close together set the next link's
	// floor (relaylink.go).
	relayLinkNow  atomic.Pointer[relayLink]
	relayNextMu   sync.Mutex
	relayNext     *relayHandoff
	relaySwitchAt atomic.Int64
	relayDamp     atomic.Int32
	// relayNetDial and relayTLS stand in, in tests, for dialRelay's
	// connection (staggeredDial) and TLS configuration (the system's).
	relayNetDial func(ctx context.Context, network, addr string) (net.Conn, error)
	relayTLS     *tls.Config
	// localConns are the viewers attached on this machine (serveAttach,
	// under currentConnMu). They take no relay traffic, so what is pushed to
	// viewers rather than pulled from the screen (a notify, a download) is
	// written to each of them as well as to the relay (viewerConns).
	localConns map[*websocket.Conn]struct{}

	// sizeBook is the source of PTY geometry: each viewer's wrap, the
	// settled min of those wraps, and the last size applied to the PTY.
	// See viewersize.go. viewerCount (how many sockets are attached) is
	// separate — the relay only gives us a count, not which id left.
	sizeBook viewerSizeBook
	// joinSizeMu holds a viewer's size report and its resize of the PTY
	// together, for a snapshot waiting on that size (awaitJoinerSizes).
	joinSizeMu sync.Mutex
	// sight is which viewers have their terminal out of sight (viewersight.go).
	sight viewerSight

	viewerSizeMu sync.Mutex
	viewerCount  int

	// headless disables every interaction with the host terminal: no raw
	// mode, no host indicator (cursor color / window title / banner),
	// no host stdin pump, no Ctrl-] escape. The agent still owns its
	// PTY and broadcasts to viewers — it just runs invisibly. Set by
	// `reminal new` (which forks a detached child) and `reminal --headless`.
	headless bool
	// handshakeFD, if non-zero, is an fd inherited from the parent that
	// `reminal new` is reading from to learn the spawned session's
	// credentials. The headless agent writes a one-line JSON banner to
	// this fd and closes it once startup is complete, then the parent
	// process exits and the child detaches.
	handshakeFD int
	// handshakeAddr is the Windows counterpart: the parent's loopback listener
	// to dial and report to (see handshakeWriter).
	handshakeAddr string
	// handshakeOnce guards writeHandshake so it fires exactly once — on the
	// first successful relay registration, not before. Writing it earlier
	// let `reminal new` / the web "new session" button return credentials
	// for a session the relay didn't yet know about, so an immediate viewer
	// connect raced the child's registration and hit "session not found".
	handshakeOnce sync.Once
	// hsMu guards the handshake channel while the child says it is still
	// connecting (sayConnecting) and as its final line goes (writeHandshake):
	// hsDone once that line is written; hsFile the fd's file, kept open
	// between the lines (a second os.NewFile on it, closed, would close it).
	hsMu   sync.Mutex
	hsDone bool
	hsFile io.WriteCloser
	// replayDone is closed once a restored session's scrollback is replayed
	// into its screen (Run): what a viewer is answered from. nil before Run.
	replayDone chan struct{}
	// resumeGate is closed once the session's first try at the relay is
	// over, whatever came of it (releaseResume): a restored session's coding
	// agent is resumed only then (restoreStart), never in the race with the
	// session's own registration, and never held back by a relay that is
	// down or refusing.
	resumeGateOnce, resumeGateClose sync.Once
	resumeGateCh                    chan struct{}
	// resumed marks this Agent as taking over an already-running PTY
	// from a previous binary image via syscall.Exec hot-restart. When
	// true, Run() skips spawning a fresh shell and uses a.term as-is.
	resumed bool
	// resumeDump is scrollback carried across a hot restart (plaintext, then
	// re-encrypted under the new session key). Applied after initScreen so
	// the emulator and buffer match what viewers had before the exec.
	resumeDump *scrollbackDump
	// snapJoiners are the viewers owed a snapshot that can take it in parts
	// (true: paced, screen first), snapPlain whether one owed it cannot;
	// snapXfers the paced snapshots under way and snapWake their acks' signal
	// to the sender (snapshot_parts.go). snapSaid is the size a joiner said
	// on its resume (noteJoinerSize). Guarded by snapMu.
	snapMu      sync.Mutex
	snapJoiners map[string]bool
	snapSaid    map[string]termSize
	snapPlain   bool
	snapXfers   []*snapXfer
	snapWake    chan struct{}
	// histCache is the rendered scrollback the last dump carried, and
	// histKey what it was of (renderedHistory). Guarded by screenMu.
	histCache []string
	histKey   string
	// joinDeduped and joinFinal are the later stages of a join's history
	// (joinHistory), each with the key it is of: what dedupBlocks made of the
	// rendered history and its resize segments, and what dedupAgainstFrame
	// then made of that and the screen. Guarded by screenMu; never changed
	// once made, so handed out as they are.
	joinDeduped, joinFinal       []string
	joinDedupedKey, joinFinalKey string
	// hostOldState is the cooked-mode terminal state captured by
	// xterm.MakeRaw when Run() entered raw mode. Used by the hot-restart
	// path to restore the terminal before Exec'ing the new binary, so
	// the new agent's MakeRaw catches the right "previous" state for
	// its own restore-on-exit.
	hostOldState *xterm.State
	// saveStalled: the person has been told once that saves are paused.
	saveStalled bool
	// attnStop ends the attention detector (see startAttention).
	attnMu   sync.Mutex
	attnStop chan struct{}
	attnDone chan struct{} // closed when the detector has returned (stopAttention waits on it)
	// outSinceFree counts PTY output since memory was last handed back to
	// the OS (releaseAfterBurst).
	outSinceFree atomic.Int64
	// sleeping: this session is going to sleep (control "sleep"): a terminal
	// attaching now is told so and turned away, not let in to hold it open.
	sleeping atomic.Bool
	// shellPrinted is whether the shell has printed anything since it
	// started (pumpPTY): a restored session's resume waits for its prompt
	// (restoreStart). Set false where a shell is started (Run).
	shellPrinted atomic.Bool
	// typedMu guards typedHeld: what a person typed (a viewer, the host
	// terminal) while a restored session waits to type its resume, held in
	// order and typed after it (typeIn, releaseTyped), so the two never
	// interleave on the shell's line ("hiecho …").
	typedMu      sync.Mutex
	typedHolding bool
	typedHeld    []byte
	typedTimer   *time.Timer   // what was held typed anyway, typedHoldMax after its first key
	typedDone    chan struct{} // closed once nothing is held (releaseTyped)
	// resumeHold is closed once the wait for a restored session's resumed
	// agent is over and what it held is typed (holdForResumedAgent); under
	// typedMu. resumeUpFor and resumeHoldFor stand in for resumedAgentUp and
	// resumedAgentHoldMax in a test, on its own session only (set before
	// restoreStart, never changed while it runs).
	resumeHold chan struct{}
	// ptyGone: pumpPTY has returned, its terminal gone: a wait for what is
	// typed into it (holdForResumedAgent) ends.
	ptyGone       atomic.Bool
	resumeUpFor   func(a *Agent, since time.Time, quiet time.Duration) bool
	resumeHoldFor time.Duration
	// bgSaves counts restore-record saves under way off their caller's
	// goroutine (saveRestoreSoon).
	bgSaves sync.WaitGroup
	// attnKick wakes the detector (kickAttention), made on first use.
	attnKick     chan struct{}
	attnKickOnce sync.Once
	// stopControlFn is the cancel function returned by listenControl().
	// Hot-restart calls it explicitly so the new image can re-bind the
	// same control socket (PID is preserved across Exec, so the path
	// is the same).
	stopControlFn func()

	// Window mirroring: winBackend is the OS-specific window enumerate/
	// capture/input driver (built once via winOnce). winStreams, guarded by
	// winMu, maps a streaming window's id to its stop channel — several
	// windows can stream at once (the browser shows them as draggable panes),
	// so this is a set, not a single slot. winOps is a serialized work queue:
	// window enumeration and input injection shell out to osascript /
	// screencapture, which can take seconds, so they must NOT run on the
	// relay reader goroutine (that would freeze terminal I/O). A single
	// worker drains winOps in FIFO order, keeping keystrokes ordered while
	// never blocking the reader. See windows.go.
	winOnce    sync.Once
	winBackend windowBackend
	winMu      sync.Mutex
	winStreams map[string]chan struct{}
	// winSubs maps a window id to the set of viewer ids that asked for it, so
	// one viewer closing a pane cannot stop a stream another is watching.
	winSubs map[string]map[string]bool
	// winNoBands maps a window id to the viewers of it that cannot draw a
	// changed band (winbands.go) — "" for one too old to name itself.
	winNoBands map[string]map[string]bool
	// winAck maps a streaming window's id to a channel the viewer's frame acks
	// are delivered on, so streamWindow can pace to the viewer (see streamWindow).
	// Guarded by winMu.
	winAck map[string]chan uint64
	// winQuality carries browser-requested capture profiles to live streams.
	// The request is derived from the pane's rendered pixel size and the
	// browser's current network hint, so a large pane on a good link can be
	// sharp without forcing that cost on every viewer. Guarded by winMu.
	winQuality map[string]chan windowQuality
	// winKeyReq maps a streaming window's id to a flag a viewer raises when it
	// detects a gap in the H.264 frame sequence and needs a fresh keyframe to
	// resync. A flag rather than a channel: many gapped frames coalesce into
	// one key request. Guarded by winMu.
	winKeyReq map[string]*atomic.Bool
	// winFlush is raised when a viewer just sent input, so the relay batch
	// ships on the next access unit instead of waiting out wsFrameMinInterval.
	// A click's result frame otherwise sits up to 200ms in the batch — on top
	// of whatever the viewer was already playing out. It also wakes a stream
	// sitting out its frame floor (winInputSignal). Guarded by winMu.
	winFlush map[string]*winInputSignal
	// winCloseAsked records when a viewer last asked the host to close a
	// window (window_close), so its stream looks for it going at once instead
	// of on the idle liveness schedule (winStream.closeAsked). Guarded by winMu.
	winCloseAsked map[string]time.Time
	// viewerCaps records what each viewer announced it can decode, so a viewer
	// that never establishes P2P can still be sent video over the relay.
	// Guarded by rtcMu (it's populated from the same signalling path).
	viewerCaps map[string]viewerCap
	// winMenu marks a window whose right-click just opened a context menu. macOS
	// draws menus as SEPARATE windows, so a capture-by-window-id misses them; for
	// a short interval after a right-click we instead capture that window's screen
	// REGION (bounds snapshotted at the click), which composites the overlaid menu
	// into the frame. Cleared on the next click (menu dismissed / item chosen) or
	// on timeout. Guarded by winMu. See streamWindow / handleWindowInput.
	winMenu map[string]winMenuState
	// ownerNonces remembers the one-time proofs spent on privileged actions,
	// so a guest who decrypts an owner's request cannot replay it.
	ownerNonces ownerNonces

	// upgrade holds the state of a viewer-triggered upgrade. One machine, one
	// upgrade: a second viewer pressing the button joins the run in progress
	// and is replayed every step so far, rather than starting a second install
	// or being told "no".
	upgrade upgradeRun

	// winAwake holds a display-sleep inhibitor (caffeinate -d) while ANY window
	// is being mirrored, so the host can't idle-lock — a locked Mac drops
	// synthetic input, making remote window control silently dead. Held from the
	// first stream, released when the last stops. Guarded by winMu.
	winAwake func()
	// stayAwake holds a display-sleep inhibitor for the WHOLE session when the
	// "always unlocked" setting is on, so the host can't idle-lock even before a
	// viewer connects. Toggled at startup (settings/env) and live via the control
	// socket. Guarded by stayMu.
	stayMu    sync.Mutex
	stayAwake func()
	winOps    chan func()
	// Click-counting state for native double/triple-click detection. Touched
	// only by the single winOps worker goroutine, so it needs no lock.
	// Scroll-gesture tracking (winOps worker only): we raise the target window
	// once at the start of a gesture so scroll lands on it, then skip re-raising
	// during the gesture to keep it smooth.
	winInput inputState

	// WebRTC peer-to-peer frame transport. When a viewer can open a
	// DataChannel, window frames + acks flow directly to it instead of through
	// the (per-message-billed) relay. rtcPeers maps a viewer-chosen peer id to
	// its PeerConnection state; guarded by rtcMu. See webrtc.go.
	rtcMu    sync.Mutex
	rtcPeers map[string]*rtcPeer
	// termAck holds the acknowledgements of numbered terminal input owed
	// (termchannel.go).
	termAck termAcks
	// secrets is the open request_secret ask, if any (secretask.go).
	secrets secretStore
}

// AgentOptions configures startup behaviour. Zero-value runs the
// classic foreground agent (the default for plain `reminal`).
type AgentOptions struct {
	// Machine runs the agent as THIS MACHINE's owner channel rather than as a
	// session: no shell, no PIN, reachable only by enrolled owner devices. It
	// is what the daemon runs so a machine's windows, apps, stats, sessions
	// and upgrades are reachable with no session open. See machineagent.go.
	Machine bool
	// DaemonHost marks a Machine agent as running inside the standalone,
	// service-managed daemon (vs served in-process by a session/tunnel host).
	// Only meaningful with Machine; see Agent.daemonHost.
	DaemonHost bool
	// Headless skips every host-terminal interaction (raw mode, host
	// indicator, host stdin pump). Set by `reminal new` for detached
	// background sessions.
	Headless bool
	// HandshakeFD is an inherited fd to which the headless agent writes
	// a one-line JSON `{"id","pin","open_url","pid"}` once startup is
	// complete, then closes. Used by `reminal new` to learn the
	// spawned child's credentials before exiting. Zero means none.
	HandshakeFD int
	// HandshakeAddr is the Windows handshake channel (`--handshake-addr`):
	// the spawning parent's loopback listener to report credentials to.
	HandshakeAddr string
	// Resume, if non-nil, signals that this Agent is taking over an
	// already-running PTY from a previous binary image via the
	// hot-restart path. The session ID, PIN, and PTY are reused
	// verbatim instead of being freshly generated, so viewers
	// reconnect to the same session URL.
	Resume *ResumeState
	// RestoreRun is typed at the new shell's prompt when a session is
	// restored after its machine restarted (Resume with no PTY): the command
	// that resumes the coding agent it was running. See restore.go.
	RestoreRun string
	// RestoreNote is shown under the restore banner: why the agent was not
	// simply resumed (see resumePlan).
	RestoreNote string
	// RestorePlan, when set, works RestoreRun and RestoreNote out once the
	// session is up — see LoadRestoreState.
	RestorePlan func() (run, note string)
	// Name is an optional human-friendly label for the session, surfaced by
	// `reminal list` and usable in place of the ID. Set from
	// `reminal new --name` / `reminal --name`. Empty leaves the session
	// unnamed. Ignored on Resume (the name is recovered from the existing
	// record so it survives `reminal restart`).
	Name string
}

// currentCwd returns the process working directory for the active record,
// or "" if it can't be determined. Best-effort — an empty cwd just means
// `reminal list` omits the directory column for this session.
func currentCwd() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return wd
}

// NewAgent builds a foreground agent (no host-terminal isolation).
// Equivalent to NewAgentWith(version, AgentOptions{}).
func NewAgent(version string) (*Agent, error) {
	return NewAgentWith(version, AgentOptions{})
}

// NewAgentWith builds an agent with the given options. Headless mode is
// the only non-foreground variant today.
func NewAgentWith(version string, opts AgentOptions) (*Agent, error) {
	// A session starts on the binary now installed: its own agent plugins
	// brought up to it.
	HealOwnPlugins()
	if opts.Resume != nil {
		// Hot-restart path: reuse the previous binary's session ID,
		// PIN, AND the previously-registered pin_hash so the relay
		// recognises us as the same agent. Re-hashing would generate
		// a different bcrypt digest (random salt per call) which the
		// relay would reject with "session credentials mismatch".
		//
		// The session encryption key (sessionKey) is NOT carried
		// across the exec — the previous process's K is gone with it.
		// A fresh K is generated below; reconnecting viewers re-run
		// the EKE handshake on their next WS connection and pick up
		// the new K transparently.
		r := opts.Resume
		// A restore and a hot restart (the shell kept, r.PTY) alike.
		setLoginEnvSession(r.SessionID)
		sessionKey, err := crypto.NewSessionKey()
		if err != nil {
			return nil, err
		}
		box, err := crypto.NewBox(sessionKey)
		if err != nil {
			return nil, err
		}
		// Reattach credential. If the previous image carried a token forward,
		// this session is already on the new (token) scheme — reuse it and never
		// send pin_hash. If it didn't (we were hot-restarted BY an older binary
		// that predates tokens), this is a legacy pin_hash session: mint a token
		// now and flag a one-time pin_hash send so the relay can migrate us.
		token := r.Token
		migrate := false
		if token == "" {
			token, err = session.NewToken()
			if err != nil {
				return nil, err
			}
			migrate = true
		}
		ag := &Agent{
			sessionID:      r.SessionID,
			pin:            r.PIN,
			pinHash:        r.PinHash,
			token:          token,
			sendPinHash:    migrate,
			webURL:         config.WebURL(),
			shell:          config.Shell(),
			version:        version,
			box:            box,
			sessionKey:     sessionKey,
			revokedAt:      resumeRevokedBaseline(r),
			buf:            newScrollback(scrollbackBytes),
			hostEscape:     make(chan struct{}),
			pendingUploads: make(map[string]*pendingUpload),
			term:           r.PTY,
			startedAt:      r.StartedAt,
			resumed:        true,
			restoring:      r.PTY == nil,
			restoreWoke:    r.Woke,
			restoreRun:     opts.RestoreRun,
			restoreNote:    opts.RestoreNote,
			restorePlan:    opts.RestorePlan,
			resumeDump:     r.Dump,
			headless:       opts.Headless || r.Headless,
			handshakeFD:    opts.HandshakeFD,
			handshakeAddr:  opts.HandshakeAddr,
			name:           strings.TrimSpace(r.Name),
			cwd:            currentCwd(),
		}
		// Typed input the process before handed over (restart_term.go).
		ag.takeTermInput(r.Term)
		return ag, nil
	}
	id, err := session.NewID(8)
	if err != nil {
		return nil, err
	}
	if opts.Machine {
		return newMachineAgent(version, opts.DaemonHost)
	}
	setLoginEnvSession(id)
	pin, err := session.NewPIN(session.PINLength)
	if err != nil {
		return nil, err
	}
	sessionKey, err := crypto.NewSessionKey()
	if err != nil {
		return nil, err
	}
	box, err := crypto.NewBox(sessionKey)
	if err != nil {
		return nil, err
	}
	pinHash, err := session.HashPIN(pin)
	if err != nil {
		return nil, err
	}
	// Brand-new session: token-native from the first connect, so no PIN-derived
	// value ever reaches the relay. pinHash is kept in memory only (for a
	// possible future migration / legacy-relay fallback) and never sent.
	token, err := session.NewToken()
	if err != nil {
		return nil, err
	}

	return &Agent{
		sessionID:      id,
		pin:            pin,
		pinHash:        pinHash,
		token:          token,
		webURL:         config.WebURL(),
		shell:          config.Shell(),
		version:        version,
		box:            box,
		sessionKey:     sessionKey,
		revokedAt:      revisionsNow(),
		buf:            newScrollback(scrollbackBytes),
		hostEscape:     make(chan struct{}),
		pendingUploads: make(map[string]*pendingUpload),
		headless:       opts.Headless,
		handshakeFD:    opts.HandshakeFD,
		handshakeAddr:  opts.HandshakeAddr,
		name:           strings.TrimSpace(opts.Name),
		cwd:            currentCwd(),
	}, nil
}

// Run serves the session until it ends, and leaves word of how it ended
// (ended.go). A restart in place is not an ending: the process that takes
// over says its own.
func (a *Agent) Run() error {
	a.keepCrashOutput()
	err := a.run()
	// An open key ask ends with the session: its viewers and its caller are
	// told, and its audit line written.
	a.endSecrets()
	if !a.restarting.Load() {
		a.logEnded(err)
	}
	return err
}

func (a *Agent) run() error {
	// First thing, before anything below spawns a child of its own: collect any
	// child that died under a previous image of this process. A hot restart
	// keeps the PID and inherits the whole process group, so on a machine that
	// has been up for weeks this is where a long backlog finally goes away.
	reapInherited()

	// Correctness self-heal (idempotent): any real session should leave the
	// always-on background daemon installed — the machine's presence + stats
	// layer, and on macOS the one sh.reminal grant that performs all
	// window/desktop capture + input. Doing it off a real session rather than the
	// add-owner flow is what keeps a machine reachable from boot. Headless
	// sessions count: a user's `reminal new` on a fresh machine must still get
	// the daemon, and a session the daemon itself spawned makes this a cheap
	// no-op (the service is already installed, or the daemon is alive). Also a
	// no-op on a build that must not register a service — a macOS non-bundle or
	// an un-stamped "dev" binary.
	//
	// Async and panic-guarded: InstallDaemonService can take a couple of seconds
	// (launchd's bootstrap retry loop), and a `reminal new` parent is blocked on
	// the handshake fd until Run() proceeds — the credential output must not wait
	// on a service install. Nothing below depends on the daemon existing yet.
	a.goGuarded("ensure daemon", func() { EnsureDaemonInstalled(a.version) })
	// Banner goes to the host terminal only in foreground mode. Headless
	// agents have no terminal — credentials are delivered to the parent
	// `reminal new` process via the handshake fd and from there printed
	// to the user's calling shell.
	if !a.headless && !a.resumed {
		fmt.Println()
		// Green "HOST" badge sits inline at the top so even on macOS
		// Terminal.app — where we deliberately don't tint the cursor
		// (window-wide leak) — there's still an unmistakable visual cue that
		// THIS terminal is the source agent, not a viewer attached to one.
		fmt.Printf("  reminal — remote terminal · v%s · \x1b[1;32m[HOST]\x1b[0m %s\n",
			a.version, a.sessionID)
		fmt.Println()
		fmt.Printf("  Session:  %s\n", a.sessionID)
		fmt.Printf("  PIN:      %s\n", a.pin)
		fmt.Printf("  Open:     %s/?s=%s\n", a.webURL, a.sessionID)
		// One-tap join link with the PIN in the #p= fragment (auto-filled by
		// the web client, never sent to the server) — tap it from a phone.
		fmt.Printf("  Join:     %s/?s=%s#p=%s\n", a.webURL, a.sessionID, a.pin)
		fmt.Printf("  Connect:  reminal connect %s %s\n", a.sessionID, a.pin)
		fmt.Println()
		a.printQR()
		fmt.Println("  \x1b[1;32mHOST:\x1b[0m This terminal IS the shared shell — type away. Remote viewers join in parallel.")
		fmt.Println("  Press Ctrl-] to stop sharing (shell keeps running · Ctrl-] again to fully exit) · `reminal info` reprints join info")
		fmt.Println()
	}

	// Record this session for `reminal info`. Best-effort: failures here
	// shouldn't break agent startup. startedAt is stored on the Agent
	// (preserved across hot-restart) so later viewer-count rewrites
	// keep the same value.
	if !a.resumed {
		a.startedAt = time.Now()
	} else if !a.restoring || a.name == "" {
		// A hot restart, or a restore that has no name: what the record of
		// the process before says (takeOverRecord).
		a.takeOverRecord()
	}
	// This session's id is this process's while it runs (restoreguard.go):
	// nothing restores it meanwhile. Best effort — a Windows hot restart's
	// successor starts while its predecessor still holds it.
	_, _ = holdLive(a.sessionID)
	a.forgetDeadHarness()
	a.recordActive(0)
	// The daemon waits on this process from now on, to bring the session
	// back should it stop unexpectedly (autorestore.go).
	go askDaemonToWatch(a.sessionID, os.Getpid())
	// The session's copy of its screen is freed last, after everything that
	// still reads it on the way out (settleRestore's record of the session,
	// deferred just below, runs first).
	defer a.closeScreen()
	defer func() {
		if !a.restarting.Load() {
			// Only this agent's own record: another serving the same id
			// keeps its own (and the session coming back — settleRestore).
			_ = session.ClearActiveIfOwn(a.sessionID, os.Getpid())
			_ = session.ClearHookState(a.sessionID)
			a.settleRestore()
			releaseLive(a.sessionID)
		}
	}()
	// During a Windows hot restart, Run winds down the moment the successor
	// adopts the holder — potentially BEFORE the successor has written its
	// own record. If this process died right then, the record on disk would
	// briefly carry a dead pid, and a `reminal list` in that window would see
	// no session (and prune the file). Linger until executeRestart's os.Exit
	// ends us the moment the successor confirms registration; the timeout
	// only matters when the successor dies mid-handoff, so the old process
	// can't hang around forever as a ghost.
	defer func() {
		if !a.restarting.Load() {
			return
		}
		if a.localActive {
			// Foreground conversion: executeRestart turns this process into
			// an attached viewer and eventually os.Exit()s. Parking here
			// keeps main() from returning underneath it.
			select {}
		}
		time.Sleep(30 * time.Second)
	}()

	// Start the per-agent control socket so `reminal send <file>` (and any
	// other future sibling commands) can talk to us locally without going
	// through the relay.
	stopControl := a.listenControl()
	a.stopControlFn = stopControl
	defer stopControl()

	// Sign this session out of a revoke on its own, not only when told
	// (rekeyself.go).
	stopRevokeWatch := make(chan struct{})
	defer close(stopRevokeWatch)
	go a.watchRevokes(stopRevokeWatch, rekeyCheckEvery)

	// Apply the persisted "always unlocked" preference (or the env override) so
	// the host is already prevented from idle-locking before any viewer connects.
	if config.LoadSettings().StayUnlocked || os.Getenv("REMINAL_STAY_UNLOCKED") == "1" {
		a.setStayUnlocked(true)
	}
	defer a.setStayUnlocked(false)

	// Pass REMINAL_SESSION into the spawned shell so `reminal info` run
	// from inside this session can show THIS session's details (rather
	// than fall back to ~/.reminal/active.json, which gets ambiguous with
	// multiple agents or attach-vs-source contexts).
	// Skipped on hot-restart resume: the shell is already running inside
	// the inherited PTY; we just need to take over reading + writing.
	if !a.resumed || a.restoring {
		// Inject the session ID and join URL into the shell's env so
		// `reminal info` and the hooks know which session they are in.
		// Not the PIN: every program the shell starts would inherit it
		// (and keep it after a `reminal repin`); `reminal info` reads it
		// from the session's own record instead.
		openURL := fmt.Sprintf("%s/?s=%s", a.webURL, a.sessionID)
		term, err := pty.Start(a.shell,
			"REMINAL_SESSION="+a.sessionID,
			"REMINAL_SESSION_URL="+openURL,
		)
		if err != nil {
			return fmt.Errorf("start shell: %w", err)
		}
		defer term.Close()
		defer a.stopAttention() // runs before the PTY closes: no probe polls a closed file
		a.term = term
		a.shellPrinted.Store(false) // a new shell: it has printed nothing yet
		if cg := term.ShellCgroup(); cg != nil {
			a.shellCgroup = cg
			if !cg.OK {
				log.Printf("shell not started in %s: %s", cg.Dir, cg.Error)
			}
		}
	} else {
		// term was set in NewAgentWith from ResumeState.PTY.
		defer a.term.Close()
		defer a.stopAttention()
	}
	// Seed the record with the shell's actual working directory and persist
	// it now so `reminal list` is correct immediately instead of after the
	// first flush.
	a.refreshCwd()
	if !a.paused.Load() {
		a.recordActive(int(a.curViewers.Load()))
	}

	pty.HandleSignals()

	// Attach the host's local terminal to the PTY: raw mode, mirror PTY
	// output to stdout, pump host stdin to the PTY, follow SIGWINCH. This
	// turns `reminal` from a "display only" host into the same kind of
	// interactive shell `reminal connect` provides — no second terminal
	// needed, and remote viewers still join the same PTY in parallel.
	//
	// Skipped entirely in headless mode: the spawned background agent
	// has no terminal to attach to (its stdin is /dev/null) so anything
	// touching the host TTY would race with whatever shell the user
	// spawned us from.
	if !a.headless && xterm.IsTerminal(int(os.Stdin.Fd())) {
		oldState, terr := xterm.MakeRaw(int(os.Stdin.Fd()))
		if terr == nil {
			a.hostOldState = oldState
			// All three restores are skipped mid-hot-restart (Windows): the
			// console is being handed to the in-process viewer, which manages
			// its own raw mode and indicator — a late cooked-mode restore
			// here would clobber it.
			defer func() {
				if !a.restarting.Load() {
					_ = xterm.Restore(int(os.Stdin.Fd()), oldState)
				}
			}()
			// Registered after Restore so it runs before it (LIFO): disable any
			// terminal modes (e.g. color-scheme notifications) that inner
			// programs leaked onto the host terminal, so they don't spew stray
			// reports at the user's shell prompt after reminal exits.
			defer func() {
				if !a.restarting.Load() {
					resetLeakedTermModes()
				}
			}()
			setHostIndicator(a.sessionID)
			defer func() {
				if !a.restarting.Load() {
					clearHostIndicator()
				}
			}()
			a.localActive = true
			a.syncSizeToPTY()
			go a.pumpHostStdin()
			winCh, stopWinCh := watchResize()
			defer stopWinCh()
			go func() {
				for range winCh {
					a.syncSizeToPTY()
				}
			}()
		}
	}

	// Note: the headless startup handshake (writing the spawned session's
	// credentials to the inherited fd 3) is deliberately NOT done here. It fires
	// from signalRegistered — on relay registration when online (so the printed
	// URL is joinable the moment `reminal new` returns), or on the first failed
	// relay dial when offline (still prompt, and the session is locally
	// attachable). See serveRelay / signalRegistered.

	sessionStart := time.Now()
	// Deferred so it runs on every clean exit path — shell exit, agent
	// errors, signal-driven shutdown. Neutral wording ("session ended")
	// covers both shell-typed-exit and user-killed-reminal cases.
	// Skipped in headless mode (no host terminal to print to).
	if !a.headless {
		defer func() {
			if a.restarting.Load() {
				return // hot restart, not an ending — becomeViewer narrates it
			}
			agentNotify("\n  [%s] Session ended (v%s) · ran for %v\n  Run `reminal` again to start a new session.\n",
				time.Now().Format("15:04:05"),
				a.version,
				time.Since(sessionStart).Round(time.Second))
		}()
	}

	// Build the emulator before the pump starts so it sees output from the
	// very first byte (snapshot-on-attach; REMINAL_SNAPSHOT=0 disables it).
	a.initScreen()
	// A restored session's scrollback replayed behind its start, not ahead
	// of it: on a quarter of a CPU a full one took seconds (4.2 s for 3 MB,
	// and 13 s for a long one), every one of them before the session was
	// reachable — what whoever started it waited on. Its screen's lock is taken here,
	// before the pump starts, and let go when the replay is done: live output
	// waits for it (record holds that lock), so nothing interleaves with the
	// history; and a viewer's messages wait for it too (serveConn), so none
	// is answered from a screen or a ring half made.
	a.replayDone = make(chan struct{})
	if a.resumeDump != nil {
		a.screenMu.Lock()
		go func() {
			defer close(a.replayDone)
			defer StartMark("replay")
			defer a.unlockScreen()
			a.restoreResumedScrollbackLocked()
		}()
	} else {
		StartMark("replay")
		close(a.replayDone)
	}
	if a.restoring {
		a.holdTyped() // before any viewer can type: released by restoreStart
		go a.restoreStart()
	}

	// Created before the PTY pump starts: the pump's OSC sniffer kicks this
	// channel the moment the shell announces a cwd change.
	a.metaKick = make(chan struct{}, 1)

	// Housekeeping: clear socket litter left by crashed/killed predecessors.
	go sweepStaleSockets()

	shellExit := make(chan struct{})
	go func() {
		a.pumpPTY()
		close(shellExit)
	}()

	// Persist title / last-activity updates to the active record on a
	// throttle. Runs for both headless and foreground sessions so
	// `reminal list` ordering and `reminal prune` idle detection work
	// regardless of how the session was started. Stops when the shell exits.
	go a.metaFlushLoop(shellExit)
	go a.restoreLoop(shellExit)

	// Say at once when Windows puts up a prompt that blocks remote control
	// (administrator, sign-in, passkey), and when it is gone. No-op elsewhere.
	go a.watchSystemPrompts(shellExit)

	// Closed-lid mode's display watcher (macOS; no-op elsewhere): keeps a
	// virtual display up while the machine is headless so remote view/control
	// survive "unplug everything and shut the lid". Gated at runtime by the
	// closed-lid setting, which it re-reads every poll.
	// Its own stop, closed when the shell ends or Run returns, whichever is
	// first: a `reminal kill` unwinds Run before the shell is gone, and the
	// loop must still get to clean up (see the end of Run).
	vdisplayStop, vdisplayDone := make(chan struct{}), make(chan struct{})
	var stopVdisplay sync.Once
	go func() {
		<-shellExit
		stopVdisplay.Do(func() { close(vdisplayStop) })
	}()
	go func() { vdisplayLoop(vdisplayStop, false); close(vdisplayDone) }() // sessions defer to the daemon; see vdisplayLoop

	// Serve this machine's owner-derived directory channel so owners can list
	// every session across the machines they own (`reminal machines`). No-op
	// unless the machine has owners enrolled; the relay elects one host per
	// machine across all its sessions, so running it on every agent is safe.
	go runDirectoryHost(shellExit, false, a.version)

	// Uploads whose deadline passed while nothing was running — the session
	// that took them has long exited, and its timer with it.
	go func() { sweepUploadTTLs(time.Now()) }()

	// Serve this session on a local socket too, so a same-machine viewer can
	// attach with no relay — when the machine is offline, or just more directly.
	// See attach.go / serveConn.
	go a.serveAttach(shellExit)

	// Trap SIGINT/SIGTERM so the process exits via the normal return path
	// (defers fire: ClearActive, exit summary, keepawake stop). Default Go
	// behavior is to die immediately on these signals, skipping defers and
	// leaving stale ~/.reminal/active.json + orphaned caffeinate.
	sigCh := make(chan os.Signal, 1)
	notifyAgentSignals(sigCh)
	if !a.headless {
		// A foreground session's terminal closing (a tab closed) hangs it
		// up. Untrapped, SIGHUP ended this process on the spot: no defers,
		// so its saved session stayed behind and came back as if the
		// machine had restarted.
		a.termHost = findTermHost()
		notifyHangup(sigCh)
	}
	defer signal.Stop(sigCh)
	go func() {
		first := true
		for sig := range sigCh {
			if isHangupSignal(sig) {
				// Its terminal is gone: end the session the normal way, with
				// nothing said (there is nowhere to say it). Not counted
				// against the force-exit budget, so a shutdown's SIGTERM
				// after it still marks the session as one to bring back.
				if !a.hungUp.Swap(true) && a.term != nil {
					a.term.Hangup()
					_ = a.term.Close()
				}
				continue
			}
			if isPauseSignal(sig) {
				// `reminal stop` — stop broadcasting, keep the local
				// shell running. Doesn't count against the force-exit
				// budget; SIGINT/SIGTERM still need a double-tap.
				a.pause()
				continue
			}
			if !first {
				fmt.Fprintln(os.Stderr, "\n  Force exit.")
				a.logEndedAs("forced out: a second signal (%s) while shutting down", sig)
				os.Exit(130)
			}
			first = false
			a.endSignal.Store(sig.String())
			// Ended from outside — the machine shutting down, most likely:
			// the session is kept so it can be restored (see settleRestore).
			if sig != os.Interrupt {
				a.stopSignal.Store(true)
			}
			agentNotify("\n  [%s] %s received, shutting down… (press again to force exit)\n",
				time.Now().Format("15:04:05"), sig)
			// Its terminal hung up, as a machine going down hangs it up:
			// closing it alone does not end a shell idle at its prompt.
			a.term.Hangup()
			_ = a.term.Close()
		}
	}()

	// A spawned child: alive and still connecting, said to its parent until
	// its final line goes (spawnwait.go).
	connecting := make(chan struct{})
	go a.sayConnectingUntilReady(connecting)
	err := a.serveRelay(shellExit)
	close(connecting)
	if !a.restarting.Load() {
		a.sayEnded("%s", a.endReason(err))
	}
	// Leaving: give closed-lid mode's loop its moment to clean up (the lid
	// dimmer puts the screen's brightness back) before this process exits
	// underneath it.
	stopVdisplay.Do(func() { close(vdisplayStop) })
	select {
	case <-vdisplayDone:
	case <-time.After(vdisplayCleanupWait):
	}
	return err
}

// vdisplayCleanupWait bounds how long an ending session waits for closed-lid
// mode's loop: the lid dimmer's own stop grace (3s) and a little more.
const vdisplayCleanupWait = 5 * time.Second

// closeRelayConn hangs up with a WebSocket close frame before the socket
// goes. A bare TCP close was enough for a relay in the same process, but the
// hosted relay learned of a dead agent only when its next write to it
// failed — so a viewer went on seeing "connected" after the session was
// killed, until it typed or resized. The close frame is the standard word for
// "gone", and the relay passes it on to every viewer at once.
func closeRelayConn(conn *websocket.Conn, why string) {
	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, why), time.Now().Add(time.Second))
	_ = conn.Close()
}

// serveRelay keeps this agent connected to the relay until shellExit closes,
// reconnecting with backoff. Shared by a session (shellExit = the shell ended)
// and the machine channel (shellExit = the daemon is stopping).
func (a *Agent) serveRelay(shellExit <-chan struct{}) error {
	backoff := initialBackoff
	var downSince time.Time // when the relay last stopped being reachable at all
	defer a.dropRelayNext("session ended")
	for {
		select {
		case <-shellExit:
			return nil
		case <-a.hostEscape:
			return nil
		default:
		}

		// Paused via `reminal stop`: don't touch the relay; just sit and
		// let the PTY pumps continue serving the host terminal as a
		// plain local shell until shell exit / Ctrl-].
		if a.paused.Load() {
			a.dropRelayNext("paused")
			a.releaseResume() // no try at the relay while paused: nothing to wait for
			select {
			case <-shellExit:
				return nil
			case <-a.hostEscape:
				return nil
			}
		}

		start := time.Now()
		err := a.runConnection(shellExit)
		select {
		case <-shellExit:
			return nil
		case <-a.hostEscape:
			return nil
		default:
		}

		// The connection ended because a second socket answered when it
		// did not (relaylink.go): on with that one, nothing to wait for and
		// no outage to tell.
		if a.relayNextReady() {
			continue
		}

		// Release the `reminal new` parent when the relay is UNREACHABLE (offline
		// / nothing listening): the session is only locally attachable, so return
		// rather than hang out the handshake timeout. On a reachable relay,
		// runConnection already signalled after authenticate (session is
		// relay-joinable) — and a transient failure against a reachable relay is
		// deliberately NOT signalled here, so the parent waits for the retry's
		// registration and the printed URL is joinable the moment it returns.
		// sync.Once → a no-op once either path has fired. (afterAttempt)
		a.afterAttempt(err)

		// runConnection returned because pause() closed the WS — don't
		// log "Reconnecting…" or burn through backoff cycles.
		if a.paused.Load() {
			continue
		}

		if err == nil {
			err = errors.New("connection closed")
		}
		if time.Since(start) > stableThresh {
			backoff = initialBackoff
		}

		// Rate-limited path: the relay's edge (Cloudflare) has flagged
		// this client. Retrying at the normal 1–30s cadence just keeps
		// the throttle hot — switch to a 10-minute pause (or whatever
		// Retry-After advised) so the bucket can drain. We DON'T grow
		// `backoff` past initial on this branch; once the throttle
		// clears we want fast reconnects again.
		var rl *rateLimitedError
		if errors.As(err, &rl) {
			wait := rl.retryAfter
			if wait < rateLimitMinWait {
				wait = rateLimitMinWait
			}
			if !a.outageSaid {
				a.outageSaid = true
				agentNotify("  reminal: %s\n", humanize(err))
			}
			select {
			case <-shellExit:
				return nil
			case <-a.hostEscape:
				return nil
			case <-time.After(wait):
			}
			backoff = initialBackoff
			continue
		}

		if !a.outageSaid {
			a.outageSaid = true
			agentNotify("  reminal: %s Retrying until it is back.\n", humanize(err))
		}

		var wait time.Duration
		wait, backoff = relayWait(err, backoff, &downSince)
		select {
		case <-shellExit:
			return nil
		case <-a.hostEscape:
			return nil
		case <-time.After(wait):
		}
	}
}

// rateLimitMinWait is the floor for how long we wait after a 429.
// Cloudflare's throttle window is opaque; 10 min is long enough to
// drain in practice without making the user wait too long when they
// happen to start a session right at the tail of a previous burst.
const rateLimitMinWait = 10 * time.Minute

// syncSizeToPTY applies host-terminal geometry to the PTY when no viewer
// is attached. Called on startup and on host SIGWINCH. Once a viewer is
// connected, that wrap owns the PTY — a host WINCH is the kernel echoing
// our own Resize, or the user dragging the mirror window, not a wrap.
func (a *Agent) syncSizeToPTY() {
	a.viewerSizeMu.Lock()
	n := a.viewerCount
	a.viewerSizeMu.Unlock()
	if n > 0 {
		sizeLog("host WINCH ignored (%d viewers own geometry)", n)
		return
	}
	a.applyEffectiveSize()
}

// coalesceViewerResize records one viewer's wrap and resizes the PTY to
// the min of every wrap once the viewport is quiet. See viewersize.go.
// takeResize takes one viewer's resize report, on stream.
func (a *Agent) takeResize(stream uint32, rs protocol.Message) {
	if rs.Cols == 0 || rs.Rows == 0 {
		// No size: a tab whose terminal has nothing to measure (a view in
		// its place) says only whether it is in sight. Its tab is here all
		// the same. Never sizes the terminal.
		if rs.Viewer == "" {
			return
		}
		a.peerViewerSeen(rs.Viewer)
		a.noteStreamViewer(stream, rs.Viewer)
		if a.sight.note(rs.Viewer, rs.Away) {
			a.updateActiveViewers(int(a.curViewers.Load()))
		}
		return
	}
	// Each viewer reports its viewport (tagged with a per-tab id).
	// The PTY becomes min(widths)×min(heights) of the CURRENT
	// reports, so a laptop cannot overwrite a phone's keyboard-
	// open height and hide the input, and a closed keyboard can
	// still grow the PTY back. Reset happens when the last
	// viewer leaves (TypeClosed below).
	a.coalesceViewerResize(rs.Viewer, rs.Cols, rs.Rows)
	// Its tab is here, on the relay, on this stream: its direct
	// channel's grace ends, and the stream is its (term_link binds to it).
	a.peerViewerSeen(rs.Viewer)
	a.noteStreamViewer(stream, rs.Viewer)
	if a.sight.note(rs.Viewer, rs.Away) {
		a.updateActiveViewers(int(a.curViewers.Load()))
	}
	// Do not rebroadcast the PTY just because this wrap differs
	// from it. Web viewers already paint min(wrap, last PTY);
	// rebroadcasting on every mismatch re-enters adoptPty and
	// can ResizeObserver-report the painted grid as a new wrap.
	// applyEffectiveSize broadcasts when the PTY actually moves;
	// TypeConnected publishes it to a joining tab.
}

func (a *Agent) coalesceViewerResize(id string, cols, rows uint16) {
	if cols < minTermCols || rows < minTermRows {
		sizeLog("drop %s %dx%d (min is %dx%d)", id, cols, rows, minTermCols, minTermRows)
		return
	}
	// A snapshot waiting on this viewer's size (awaitJoinerSizes) sees it
	// reported only once the PTY has its size: then the resize it may wait
	// on is already the one this report makes.
	a.joinSizeMu.Lock()
	defer a.joinSizeMu.Unlock()
	first := a.sizeBook.report(id, cols, rows)
	sizeLog("recv %s %dx%d  %s first=%v", id, cols, rows, a.sizeBook.dump(), first)
	if first {
		a.applyEffectiveSize()
		return
	}
	a.sizeBook.schedule(func() { a.applyEffectiveSize() })
}

// joinerSizesIn says whether every one of ids has reported its size, as of
// a report that is through (coalesceViewerResize), or said on its resume a
// size that leaves the PTY as it is: its sealed report, when it comes,
// resizes nothing, so there is nothing for its snapshot to wait for. The
// size a resume says is never put on the PTY (it is not sealed).
func (a *Agent) joinerSizesIn(ids []string) bool {
	said := a.joinerSaidSizes(ids)
	a.joinSizeMu.Lock()
	defer a.joinSizeMu.Unlock()
	if a.sizeBook.hasAll(ids) {
		return true
	}
	if len(said) == 0 {
		return false
	}
	next, ok := a.sizeBook.sizeWith(ids, said)
	if !ok {
		return false
	}
	return a.ptyStaysAt(next)
}

// ptyStaysAt says whether applyEffectiveSize, asked for s, would leave the
// PTY as it is: s is the size last applied, or (where a size the PTY and its
// screen already have is not applied again) the size they have.
func (a *Agent) ptyStaysAt(s termSize) bool {
	if a.term == nil || !s.valid() {
		return false
	}
	if a.sizeBook.lastApplied() == s {
		return true
	}
	return runtime.GOOS != "windows" && a.ptyAndScreenAt(s.cols, s.rows)
}

// resetViewerSize forgets every wrap so a later viewer sizes the PTY to
// itself instead of inheriting a long-gone phone's keyboard-open height.
func (a *Agent) resetViewerSize() {
	a.sizeBook.clear()
	a.viewerSizeMu.Lock()
	a.viewerCount = 0
	a.viewerSizeMu.Unlock()
}

// applyEffectiveSize resizes the PTY to the settled min of every viewer's
// wrap (sizeBook). The host is a mirror: extra rows scroll, extra columns
// wrap. Live GetSize is not mixed in — a PTY resize changes that metric
// (scrollbar, SIGWINCH echo) and would SIGWINCH the app again.
//
// With no viewers attached, the PTY matches the host terminal.
//
// Safe to call from any path that thinks the size might have changed.
// Dedups against the last applied size so repeated calls are cheap.
func (a *Agent) applyEffectiveSize() {
	if a.term == nil {
		return
	}
	viewer := a.sizeBook.settledSize()
	var host termSize
	// Sample stdout only when it would actually own the PTY. Reading it
	// on the viewer path is how a Resize's echo became the next cap.
	if viewer.zero() {
		if c, r, err := xterm.GetSize(int(os.Stdout.Fd())); err == nil {
			host = termSize{uint16(c), uint16(r)}
		}
	}
	sz := effectivePTYSize(viewer, host)
	cols, rows := sz.cols, sz.rows
	if cols == 0 || rows == 0 {
		return
	}
	sizeLog("apply want %dx%d host %dx%d → pty %dx%d  %s",
		viewer.cols, viewer.rows, host.cols, host.rows, cols, rows, a.sizeBook.dump())
	if !a.sizeBook.setApplied(cols, rows) {
		sizeLog("skip pty already %dx%d", cols, rows)
		return
	}
	// The applied size is forgotten when the last viewer leaves, so one
	// coming back at the size the terminal still has lands here too. That is
	// no resize: the program does not redraw, and stamping ptyResizedAt
	// would hold the joiner's snapshot for a redraw that never comes. It is
	// still told the size. Windows resizes as before: ConPTY's echo of a
	// resize and the screen's re-anchoring go together there.
	if runtime.GOOS != "windows" && a.ptyAndScreenAt(cols, rows) {
		sizeLog("skip pty and screen already %dx%d", cols, rows)
		a.broadcastSize(cols, rows)
		return
	}
	// Bottom-anchor the emulator and mark WriteClearScreen on the pipe as
	// ConPTY echoing this Resize — BEFORE the PTY hears the new size. If
	// that opcode lands first, ED2 undoes the screen we just re-anchored.
	a.resizeScreen(cols, rows)
	a.ptyResizedAt.Store(time.Now().UnixNano())
	_ = a.term.Resize(cols, rows)
	// Tell every viewer the new PTY size so their xterm.js matches.
	// Without this, the agent shrinks the PTY for a small viewer (e.g.,
	// phone joining a desktop session), the shell formats output for
	// the new size, but the original-large viewer is still rendering
	// at its old size — cursor-positioning escape codes land in the
	// wrong column and the display goes garbled. Broadcasting keeps
	// every screen in sync with what the shell actually thinks.
	a.broadcastSize(cols, rows)
}

// ptyAndScreenAt says whether the PTY and the copy of its screen are both
// already cols by rows.
func (a *Agent) ptyAndScreenAt(cols, rows uint16) bool {
	if c, r, err := a.term.Getsize(); err != nil || c != cols || r != rows {
		return false
	}
	a.screenMu.Lock()
	defer a.screenMu.Unlock()
	return a.screen == nil || (a.screen.Width() == int(cols) && a.screen.Height() == int(rows))
}

// viewerJoined re-publishes the PTY size so a freshly-joined viewer can size
// its terminal to match (viewers already there no-op it).
//
// It never resizes the PTY. It used to jiggle it (rows+1, then back) when
// the first viewer came, so the shell redrew a prompt that might have
// scrolled out of the replay; the joiner's snapshot (snapshot.go) paints the
// screen since. Every switch back to a session, or open of it, is a first
// viewer (a parked socket is not counted), so the jiggle sent the program
// two SIGWINCHes at an unchanged size: an inline TUI (pi in tuiMode
// "regular") redrew its whole history twice, and Ink-based ones (Claude
// Code) their whole screen. A real change of size still resizes it
// (applyEffectiveSize), once.
func (a *Agent) viewerJoined() {
	applied := a.sizeBook.lastApplied()
	if applied.cols > 0 && applied.rows > 0 {
		a.broadcastSize(applied.cols, applied.rows)
	}
}

// broadcastSize publishes the PTY's current (cols, rows) to every
// attached viewer. They mirror it via term.resize() so cursor escape
// sequences land at the right positions. Best-effort: no return value,
// no retry — if the WS is mid-reconnect the next applyEffectiveSize()
// (triggered on resume) will catch them up.
//
// Sentinel (0, 0) means "tell me your size" — sent when the lone
// remaining viewer needs to re-report its viewport so the agent can
// grow the PTY back after the smallest viewer left. Viewers handle
// it by refitting + sendResize-ing their own viewport dimensions.
func (a *Agent) broadcastSize(cols, rows uint16) {
	// Must not use protocol.Message: Cols/Rows are omitempty, so the
	// (0, 0) "re-report your wrap" sentinel would serialize as {} and
	// the remaining viewer would never grow after a smaller one left.
	payload, err := json.Marshal(struct {
		Cols uint16 `json:"cols"`
		Rows uint16 `json:"rows"`
	}{cols, rows})
	if err != nil {
		return
	}
	enc, err := a.box.Encrypt(payload)
	if err != nil {
		return
	}
	sizeLog("broadcast %dx%d", cols, rows)
	// Every viewer, those attached on this machine included: the (0, 0)
	// sentinel follows forgetting every viewer's wrap, so one that never
	// hears it is left out of the next size, and a smaller terminal here
	// was grown past.
	_ = a.toViewers(protocol.Message{Type: protocol.TypeResize, Data: enc})
}

// signalRegistered releases the parent (`reminal new`) handshake the first time
// we know how the session is reachable — whichever comes first:
//   - relay registration succeeded (runConnection, right after authenticate) —
//     the session is joinable over the relay, so the printed URL works now;
//   - the first relay attempt failed (serveRelay) — the relay is unreachable
//     (offline), but the session is still locally attachable, so release rather
//     than hang.
//
// It deliberately does NOT fire merely because the local socket bound: that
// returned `reminal new` before the relay had the session, so an immediately-
// opened URL 404'd ("session not found or not ready"). The sync.Once makes all
// later calls no-ops, so reconnects and the second path don't re-signal. No-op
// for non-spawned agents (handshakeFD 0).
func (a *Agent) signalRegistered() {
	a.releaseResume()
	if a.handshakeFD == 0 && a.handshakeAddr == "" {
		return
	}
	a.handshakeOnce.Do(a.writeHandshake)
}

// resumeReady is closed once the session's first try at the relay is over
// (releaseResume).
func (a *Agent) resumeReady() chan struct{} {
	a.resumeGateOnce.Do(func() { a.resumeGateCh = make(chan struct{}) })
	return a.resumeGateCh
}

// releaseResume lets a restored session's agent be resumed; once.
func (a *Agent) releaseResume() {
	c := a.resumeReady()
	a.resumeGateClose.Do(func() { close(c) })
}

// afterAttempt is what one try at the relay that ended with err releases:
// the resume, whatever the outcome (registered, unreachable, refused, timed
// out, another agent still registered after a restart — none of them keeps
// a session's agent from coming back); and the parent's handshake, only for
// an unreachable relay (a reachable one signalled at authenticate).
func (a *Agent) afterAttempt(err error) {
	a.releaseResume()
	if isRelayUnreachable(err) {
		a.signalRegistered()
	}
}

// writeHandshake emits the agent's credentials to the parent process's
// inherited pipe (fd 3) and closes it. `reminal new` blocks on this pipe
// so the user's prompt only returns once the background session is up
// and ready to accept viewers. Best-effort — a closed pipe (parent
// already exited) is logged but doesn't break the headless agent.
func (a *Agent) writeHandshake() {
	StartMark("register") // reachable (or the relay found unreachable)
	a.markAwake()
	payload := map[string]any{
		"id":       a.sessionID,
		"pin":      a.pin,
		"open_url": fmt.Sprintf("%s/?s=%s", a.webURL, a.sessionID),
		"pid":      os.Getpid(),
		"phases":   startPhasesNow(), // its start in parts (startphases.go)
	}
	if a.shellCgroup != nil {
		payload["shell_cgroup"] = a.shellCgroup
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	a.hsMu.Lock()
	defer a.hsMu.Unlock()
	a.hsDone = true
	f := a.hsFile
	if f == nil {
		if f, err = handshakeWriter(a.handshakeFD, a.handshakeAddr); err != nil {
			return
		}
	}
	_, _ = f.Write(append(data, '\n'))
	_ = f.Close()
}

// sayConnecting tells the parent, before the final line, that this child is
// alive and still connecting to the relay (spawnwait.go): the parent then
// waits past spawnHandshakeTimeout. The fd channel only: the Windows one
// takes one line, and says nothing before it.
func (a *Agent) sayConnecting() {
	if a.handshakeFD <= 0 || !hsProgressOn {
		return
	}
	a.hsMu.Lock()
	defer a.hsMu.Unlock()
	if a.hsDone {
		return
	}
	if a.hsFile == nil {
		f, err := handshakeWriter(a.handshakeFD, "")
		if err != nil {
			return
		}
		a.hsFile = f
	}
	line, _ := json.Marshal(hsProgress{Progress: "connecting", ID: a.sessionID})
	_, _ = a.hsFile.Write(append(line, '\n'))
}

// sayConnectingUntilReady says it at once, then every spawnProgressEvery,
// until the final line has gone (or stop).
func (a *Agent) sayConnectingUntilReady(stop <-chan struct{}) {
	if a.handshakeFD <= 0 || !hsProgressOn {
		return
	}
	t := time.NewTicker(spawnProgressEvery)
	defer t.Stop()
	for {
		a.sayConnecting()
		a.hsMu.Lock()
		done := a.hsDone
		a.hsMu.Unlock()
		if done {
			return
		}
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}

// takeOverRecord reads back, on a hot restart, what the session's record
// says that the restart does not hand over itself. On Unix, hot-restart
// preserves the PID, so the prior record is still on disk and valid. On
// Windows the name arrives via the resume env instead; that value was
// applied in the constructor. The old record's pid may be dead there by
// now, so it is read without the liveness pruning of ReadActiveByID: it is
// still this session's own record. A restore's record is a dead process's
// and is read as before, only while that process is alive.
//
// When the session was last active and when a person last typed come from
// the record too: the new image starts with neither, and its first record
// (written right after this) said idle since the session started, and
// never typed in. A session used minutes before a restart then listed as
// idle for weeks, and one typed into a moment before read as quiet to the
// daemon moving sessions onto a newer binary (followQuiet).
func (a *Agent) takeOverRecord() {
	prev, ok := session.PeekActiveByID(a.sessionID)
	if !ok || prev.ID != a.sessionID || (a.restoring && !prev.Alive()) {
		return
	}
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	if a.name == "" {
		a.name = prev.Name
	}
	if prev.LastActivity.After(a.lastActivity) {
		a.lastActivity = prev.LastActivity
	}
	if prev.LastInput.After(a.lastInput) {
		a.lastInput = prev.LastInput
	}
}

// activeRecord builds the session.Active value the agent writes to
// ~/.reminal/active.json. Used at startup and on every viewer-count
// transition so `reminal info` and the attach-to-existing prompt see a
// live count.
func (a *Agent) activeRecord(viewers int) session.Active {
	a.metaMu.Lock()
	title := a.title
	last := a.lastActivity
	lastIn := a.lastInput
	name := a.name
	cwd := a.cwd
	attn := a.attnState
	attnSince := a.attnSince
	attnFG := a.attnFG
	attnFGAt := a.attnFGAt
	attnShells := a.attnShells
	attnAgents := a.attnAgents
	attnOther := maps.Clone(a.attnOther)
	attnScheduled := a.attnScheduled
	relayPlace := a.relayPlace
	var resetsAt time.Time
	if attn == harnessLimited {
		resetsAt = a.limit.resetsAt
	}
	a.metaMu.Unlock()
	if last.IsZero() {
		last = a.startedAt
	}
	return session.Active{
		ID:           a.sessionID,
		PIN:          a.pin,
		OpenURL:      fmt.Sprintf("%s/?s=%s", a.webURL, a.sessionID),
		PID:          os.Getpid(),
		StartedAt:    a.startedAt,
		PidStartedAt: session.SelfStartTime(),
		PidIdent:     session.SelfIdentity(),
		ShellPID:     a.shellPID(),
		ShellIdent:   a.shellIdent(),
		Headless:     a.headless,
		Viewers:      viewers,
		RelayAt:      relayPlace.At,
		RelayEdge:    relayPlace.Edge,
		Away:         a.sight.awayOf(viewers),
		Name:         name,
		Cwd:          cwd,
		Title:        title,
		LastActivity: last,
		LastInput:    lastIn,
		Version:      a.version,
		Attn:         attn,
		AttnSince:    attnSince,
		ResetsAt:     resetsAt,
		Fg:           attnFG,
		FgSince:      attnFGAt,
		Shells:       attnShells,
		Agents:       attnAgents,
		Other:        attnOther,
		Scheduled:    attnScheduled,
	}
}

// commitOscCwd records a cwd the SHELL announced via escape sequence — exact
// and event-driven, so it also kicks an immediate record flush. Once a shell
// proves it emits these, the polled probe stands down for the session.
func (a *Agent) commitOscCwd(path string) {
	path = strings.TrimSpace(path)
	if path == "" || len(path) > 1024 {
		return
	}
	a.metaMu.Lock()
	changed := path != a.cwd
	a.cwd = path
	a.cwdFromOsc = true
	a.metaMu.Unlock()
	if changed {
		a.metaDirty.Store(true)
		if a.metaKick != nil {
			select {
			case a.metaKick <- struct{}{}:
			default: // a kick is already pending — coalesce
			}
		}
	}
}

// parseOSC7 extracts a filesystem path from an OSC 7 file:// URI. Parsed by
// hand rather than url.Parse: the emitters are shell prompt hooks whose
// escaping is best-effort, and a path with a space or '#' must still land.
// Windows URIs arrive as file:///C:/dir — the leading slash before the drive
// letter is URI syntax, not path.
func parseOSC7(raw string) string {
	raw = strings.TrimSpace(raw)
	rest, ok := strings.CutPrefix(raw, "file://")
	if !ok {
		return ""
	}
	// Drop the authority (hostname) — everything before the first slash.
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[i:]
	} else {
		return ""
	}
	if dec, err := url.PathUnescape(rest); err == nil {
		rest = dec
	}
	if len(rest) >= 3 && rest[0] == '/' && rest[2] == ':' {
		rest = rest[1:] // /C:/x → C:/x
	}
	return rest
}

// refreshCwd updates the recorded cwd from the shell's live working directory
// so `reminal list` follows cd's instead of showing the launch dir. The PID is
// read fresh each call (not cached) because after a hot-restart it comes from
// the terminal's foreground process group, which changes as programs come and
// go. Best-effort — if the lookup fails the previous value is kept.
func (a *Agent) refreshCwd() {
	if a.term == nil {
		return
	}
	a.metaMu.Lock()
	fromOsc := a.cwdFromOsc
	a.metaMu.Unlock()
	if fromOsc {
		return // the shell announces its cwd itself — don't fight it with a poll
	}
	if c := shellCwd(a.term.Pid()); c != "" {
		a.metaMu.Lock()
		a.cwd = c
		a.metaMu.Unlock()
	}
}

// setName changes the session's display name (from `reminal rename`, via the
// control socket) and persists the active record immediately so `reminal list`
// reflects it without waiting for the next throttled flush. Guarded by metaMu
// since activeRecord reads a.name from other goroutines.
func (a *Agent) setName(name string) {
	a.metaMu.Lock()
	// Names arrive from other hands too and are shown in lists, viewers
	// and terminals: text only.
	a.name = sanitizeTitle(name)
	a.metaMu.Unlock()
	if !a.paused.Load() {
		a.recordActive(int(a.curViewers.Load()))
	}
}

// updateActiveViewers refreshes the on-disk viewer count. No-op when paused
// (active.json is intentionally absent during pause).
func (a *Agent) updateActiveViewers(viewers int) {
	a.curViewers.Store(int32(viewers))
	if a.paused.Load() {
		return
	}
	a.recordActive(viewers)
}

// markActivity stamps the last-PTY-output time and flags the record dirty so
// the meta-flush loop rewrites it. Called from pumpPTY on every output chunk;
// the actual disk write is throttled by metaFlushLoop so a busy shell doesn't
// rewrite active-*.json on every read.
func (a *Agent) markActivity(now time.Time) {
	a.metaMu.Lock()
	a.lastActivity = now
	a.metaMu.Unlock()
	a.metaDirty.Store(true)
	a.kickAttention()
}

// noteInput records that a person typed — if it really was a person. Both
// input paths (the host terminal and a viewer) go through here, so the rule
// lives in one place: when it was written out at each site, resolving a merge
// around them left one site marking input unconditionally, which cancels
// typedByPerson while every test still passes.
func (a *Agent) noteInput(data []byte) {
	if keys := personKeys(data); len(keys) > 0 {
		a.markInput()
		a.feedTyping(keys)
	}
}

// feedTyping follows what keys did to the input line (inputLine).
func (a *Agent) feedTyping(keys []byte) {
	a.metaMu.Lock()
	before := a.typing.started.at
	a.typing.feed(keys)
	a.typing.at = time.Now()
	// A line sent that starts an agent, with no agent in front (typed at
	// the shell's prompt, not to an agent): the agent is starting now. Its
	// restore record says so at once, not when the agent is first seen in
	// front (its first output, a moment later): killed in between, it was
	// taken for a plain shell and never brought back.
	started := false
	if t := a.typing.started; !t.at.Equal(before) {
		if _, agentInFront := resumers[a.attnFG]; !agentInFront {
			a.justTyped, started = t, true
		}
	}
	a.metaMu.Unlock()
	if started {
		a.saveRestoreSoon(a.saveRestore)
	}
}

// saveRestoreSoon runs save (a restore record's save) off this goroutine,
// counted in bgSaves, so what waits for a session to be done (a test's
// cleanup before its home is removed) waits for it too.
func (a *Agent) saveRestoreSoon(save func()) {
	a.bgSaves.Add(1)
	go func() {
		defer a.bgSaves.Done()
		save()
	}()
}

// noteTurn is a turn the agent's hook said began at t (inputLine.turnBegan).
func (a *Agent) noteTurn(t time.Time) {
	a.metaMu.Lock()
	a.typing.turnBegan(t)
	a.noteFirstTurnLocked(t)
	a.hookTurn.note(t, a.attnFGAt)
	a.metaMu.Unlock()
}

// markInput stamps when a person last typed, for the record; throttled to
// disk like markActivity — except the first input after a pause, written at
// once: whatever reads the record (a list of who is at which session) hears
// that someone came back now, not at the next flush.
func (a *Agent) markInput() {
	now := time.Now()
	a.metaMu.Lock()
	back := now.Sub(a.lastInput) >= inputFlushAfter
	a.lastInput = now
	a.metaMu.Unlock()
	a.metaDirty.Store(true)
	if back {
		select {
		case a.metaKick <- struct{}{}:
		default:
		}
	}
}

// inputFlushAfter is the pause after which input is written to the record at
// once (markInput).
const inputFlushAfter = 2 * time.Second

// feedTitle drives a tiny state machine over PTY output to capture the latest
// terminal title the shell sets via OSC 0 (icon+title) or OSC 2 (title) —
// "ESC ] (0|2) ; <text> (BEL | ESC \)". Most shells set this to the cwd or the
// running command, giving `reminal list` a recognisable "running: …" hint for
// free. Runs in pumpPTY's goroutine; oscState/oscBuf are owned by it.
func (a *Agent) feedTitle(p []byte) {
	const (
		oscIdle    = iota
		oscEsc     // saw ESC, expecting ']'
		oscBody    // inside OSC body, collecting until BEL or ST
		oscBodyEsc // inside OSC body, saw ESC, expecting '\' (ST)
	)
	for _, c := range p {
		switch a.oscState {
		case oscIdle:
			if c == 0x1b {
				a.oscState = oscEsc
			}
		case oscEsc:
			if c == ']' {
				a.oscState = oscBody
				a.oscBuf = a.oscBuf[:0]
			} else {
				a.oscState = oscIdle
			}
		case oscBody:
			switch c {
			case 0x07: // BEL terminator
				a.commitTitle()
				a.oscState = oscIdle
			case 0x1b:
				a.oscState = oscBodyEsc
			default:
				if len(a.oscBuf) < 512 { // cap: titles are short; ignore overruns
					a.oscBuf = append(a.oscBuf, c)
				}
			}
		case oscBodyEsc:
			if c == '\\' { // ST terminator (ESC \)
				a.commitTitle()
				a.oscState = oscIdle
			} else if c == 0x1b {
				a.oscState = oscEsc // a fresh escape; abandon this OSC
			} else {
				a.oscState = oscIdle
			}
		}
	}
}

// commitTitle parses an accumulated OSC body ("Ps;Pt") and, if it's a title
// set (Ps 0 or 2) that changed, stores the sanitized text and flags the
// record dirty for the next meta flush.
func (a *Agent) commitTitle() {
	s := string(a.oscBuf)
	i := strings.IndexByte(s, ';')
	if i < 0 {
		return
	}
	switch ps := s[:i]; ps {
	case "7":
		// OSC 7 (file://host/path) — the shell announcing its cwd; emitted by
		// VS Code / Apple Terminal shell integrations.
		a.commitOscCwd(parseOSC7(s[i+1:]))
		return
	case "9":
		// OSC 9;9;<path> — the Windows Terminal / ConEmu cwd convention; our
		// PowerShell prompt hook emits it (see install.ps1).
		rest := s[i+1:]
		if j := strings.IndexByte(rest, ';'); j >= 0 && rest[:j] == "9" {
			a.commitOscCwd(strings.Trim(rest[j+1:], `"`))
		}
		return
	case "0", "2":
		// title-setting OSC — handled below
	default:
		return // e.g. OSC 1 icon, OSC 12 cursor
	}
	title := sanitizeTitle(s[i+1:])
	if title == "" {
		return
	}
	a.metaMu.Lock()
	changed := title != a.title
	a.title = title
	a.metaMu.Unlock()
	if changed {
		a.metaDirty.Store(true)
	}
}

// sanitizeTitle trims whitespace, strips control characters, and caps length
// so a hostile or noisy title can't break `reminal list`'s layout.
func sanitizeTitle(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	out := b.String()
	const max = 120
	if len(out) > max {
		out = out[:max]
	}
	return strings.TrimSpace(out)
}

// metaFlushLoop periodically persists title/last-activity changes to the
// active record. Throttled (and dirty-gated) so an actively-used shell rewrites
// at most once per tick and an idle one not at all. Stops when stop is closed
// (Run's shellExit). No-op while paused — active-*.json is intentionally
// absent during `reminal stop`.
func (a *Agent) metaFlushLoop(stop <-chan struct{}) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	flush := func() {
		if a.paused.Load() {
			return
		}
		if a.metaDirty.Swap(false) {
			// A cd shows up as PTY output (the new prompt), so a dirty
			// record is exactly when the cwd may have changed — refresh
			// it before persisting.
			a.refreshCwd()
			a.recordActive(int(a.curViewers.Load()))
		}
	}
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			flush()
		case <-a.metaKick:
			// The shell announced a cwd change — reflect it now. Kicks are
			// human-paced (one per cd), so no extra throttling needed.
			flush()
		}
	}
}

// syncViewerList reconciles the in-memory viewer connect-timestamp list to
// the new count broadcast by the relay. We can't perfectly identify which
// viewer left (the relay only sends a delta), so the approximation:
//   - on a connect event, append now() and truncate from the end if we
//     somehow over-counted
//   - on a disconnect event, drop newest entries until len matches count
//
// The oldest connect timestamps stay accurate; the newest may be a bit off
// but `reminal connections` is "good enough for the host to see who's
// watching", not a precise audit log.
func (a *Agent) syncViewerList(targetCount int, isConnect bool) {
	a.viewersMu.Lock()
	defer a.viewersMu.Unlock()
	if isConnect {
		a.viewers = append(a.viewers, time.Now())
	}
	if targetCount < 0 {
		targetCount = 0
	}
	if len(a.viewers) > targetCount {
		a.viewers = a.viewers[:targetCount]
	}
	// On disconnect events, len could already be < targetCount if we missed
	// a connect — pad with now() so the count still matches. Better than
	// lying about it being empty.
	for len(a.viewers) < targetCount {
		a.viewers = append(a.viewers, time.Now())
	}
}

// snapshotViewers returns a copy of the viewer connect-timestamp list.
func (a *Agent) snapshotViewers() []time.Time {
	a.viewersMu.Lock()
	defer a.viewersMu.Unlock()
	out := make([]time.Time, len(a.viewers))
	copy(out, a.viewers)
	return out
}

// pendingUpload buffers in-flight chunks for a single multi-part upload.
// One entry per upload_id; deleted on completion or after the staleTimer
// fires (no new chunk within uploadStaleTimeout).
type pendingUpload struct {
	name       string
	ttlSeconds int
	total      int            // total chunks expected
	chunks     map[int][]byte // index -> decoded bytes
	bytes      int            // running sum of decoded chunk bytes (bounds memory)
	startedAt  time.Time
	staleTimer *time.Timer
	// progress notice is sent at the start; final notice on completion
}

// uploadStaleTimeout drops an upload that goes more than this long
// without receiving another chunk. Generous enough to survive slow
// mobile uploads but short enough that crashed viewers don't pin memory.
const uploadStaleTimeout = 60 * time.Second

// maxUploadTTLSeconds caps the viewer-supplied TTL on uploads. Past
// this a time.Duration cast overflows (int64 nanoseconds capped at
// ~292 years), and even short of overflow there's no meaningful
// distinction between "kept for a decade" and "kept forever". One
// year is the longest TTL that still feels like an auto-delete.
const maxUploadTTLSeconds = 365 * 24 * 60 * 60

// uploadChunkMaxBytes caps decoded chunk size. Web client picks 256 KB
// chunks to stay well under the Cloudflare DO 1 MiB WS message limit
// (with base64 + encryption overhead).
const uploadChunkMaxBytes = 768 * 1024

// maxUploadChunks bounds the viewer-supplied chunk count so make(map, Total)
// can't be steered into a multi-GB preallocation (Total is attacker-controlled;
// an unbounded value like 2e9 OOMs the host on the first chunk). Derived from a
// conservative 64 KiB floor chunk so it never rejects a legitimate ≤100 MiB
// upload even if a client chunks far smaller than the 256 KiB web default.
// Accumulated bytes are bounded separately and exactly (see pendingUpload.bytes).
const minUploadChunkFloor = 64 * 1024
const maxUploadChunks = downloadMaxBytes / minUploadChunkFloor

// handleUpload decrypts a TypeUpload message and either finalizes a
// single-shot upload (no upload_id) or routes a chunk into the
// pendingUploads buffer. On the final chunk we write the assembled
// bytes to ~/Downloads/reminal/ and broadcast a notice to every viewer
// (including the host terminal). All errors surface via broadcastNotice
// so the user can see what went wrong.
func (a *Agent) handleUpload(encData string) {
	plaintext, err := a.box.Decrypt(encData)
	if err != nil {
		a.broadcastNotice(fmt.Sprintf("upload failed: decrypt: %v", err))
		return
	}
	var payload struct {
		UploadID   string `json:"upload_id"`
		Index      int    `json:"index"`
		Total      int    `json:"total"`
		Name       string `json:"name"`
		Content    string `json:"content"` // base64
		TTLSeconds int    `json:"ttl_seconds"`
	}
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		a.broadcastNotice(fmt.Sprintf("upload failed: parse: %v", err))
		return
	}
	if payload.Name == "" {
		a.broadcastNotice("upload failed: missing filename")
		return
	}
	safe := filepath.Base(payload.Name)
	// filepath.Base still yields "..", ".", "/", or "" for degenerate names;
	// ".." in particular resolves filepath.Join(dir, safe) to dir's PARENT, so
	// an authenticated viewer could steer the write one level above the intended
	// ~/Downloads/reminal. Reject every degenerate element (".." was missing).
	if safe == "." || safe == ".." || safe == "/" || safe == "" {
		a.broadcastNotice("upload failed: invalid filename")
		return
	}
	// Strip control characters before the name reaches broadcastNotice
	// (which renders to the host terminal AND to viewer terminals).
	// Without this an authenticated viewer could upload a file named
	// "\x1b[2J" or "\x07\x1b]0;hacked\x07" and disrupt the host's
	// display every time we log progress. filepath.Base does not
	// sanitize control bytes — they're legal in POSIX filenames.
	safe = stripControlChars(safe)
	if safe == "" {
		a.broadcastNotice("upload failed: invalid filename (control chars only)")
		return
	}
	chunk, err := base64.StdEncoding.DecodeString(payload.Content)
	if err != nil {
		a.broadcastNotice(fmt.Sprintf("upload failed: bad base64: %v", err))
		return
	}
	if len(chunk) > uploadChunkMaxBytes {
		a.broadcastNotice(fmt.Sprintf("upload failed: chunk too large (%d bytes)", len(chunk)))
		return
	}

	// Single-shot path: no upload_id (or total==1). Bypass the
	// pendingUploads map entirely so old clients keep working.
	if payload.UploadID == "" || payload.Total <= 1 {
		a.finalizeUpload(payload.UploadID, safe, chunk, payload.TTLSeconds)
		return
	}

	// Chunked path. Validate then add to pending map.
	if payload.Total > maxUploadChunks {
		a.broadcastNotice(fmt.Sprintf("upload failed: too many chunks (%d; max %d)", payload.Total, maxUploadChunks))
		return
	}
	if payload.Index < 0 || payload.Index >= payload.Total {
		a.broadcastNotice(fmt.Sprintf("upload failed: bad chunk index %d/%d", payload.Index, payload.Total))
		return
	}

	a.uploadsMu.Lock()
	up, ok := a.pendingUploads[payload.UploadID]
	if !ok {
		up = &pendingUpload{
			name:       safe,
			ttlSeconds: payload.TTLSeconds,
			total:      payload.Total,
			chunks:     make(map[int][]byte, payload.Total),
			startedAt:  time.Now(),
		}
		id := payload.UploadID
		up.staleTimer = time.AfterFunc(uploadStaleTimeout, func() {
			a.uploadsMu.Lock()
			stale, still := a.pendingUploads[id]
			if still {
				delete(a.pendingUploads, id)
			}
			a.uploadsMu.Unlock()
			if still {
				a.broadcastNotice(fmt.Sprintf("upload %q timed out after %s (%d/%d chunks)",
					stale.name, uploadStaleTimeout, len(stale.chunks), stale.total))
			}
		})
		a.pendingUploads[payload.UploadID] = up
		a.broadcastNotice(fmt.Sprintf("receiving %s (%d chunks)…", safe, payload.Total))
	}
	// Late chunks reset the stale timer. Duplicates are ignored.
	if _, dup := up.chunks[payload.Index]; !dup {
		// Bound accumulated memory exactly: a hostile client can claim a large
		// Total (up to maxUploadChunks) and send full-size chunks, so the chunk
		// count cap alone permits far more than downloadMaxBytes. Abort the
		// upload the moment its decoded bytes would exceed the file cap.
		if up.bytes+len(chunk) > downloadMaxBytes {
			up.staleTimer.Stop()
			delete(a.pendingUploads, payload.UploadID)
			a.uploadsMu.Unlock()
			a.broadcastNotice(fmt.Sprintf("upload %q aborted: exceeds %s", up.name, humanByteSize(downloadMaxBytes)))
			return
		}
		up.chunks[payload.Index] = chunk
		up.bytes += len(chunk)
	}
	up.staleTimer.Reset(uploadStaleTimeout)
	complete := len(up.chunks) == up.total
	if complete {
		up.staleTimer.Stop()
		delete(a.pendingUploads, payload.UploadID)
	}
	a.uploadsMu.Unlock()

	if !complete {
		return
	}

	// Assemble in index order. Total decoded size has already been
	// bounded per-chunk above, and the web client enforces a max-file
	// cap — but we still protect against pathological totals.
	totalBytes := 0
	for _, c := range up.chunks {
		totalBytes += len(c)
	}
	assembled := make([]byte, 0, totalBytes)
	for i := 0; i < up.total; i++ {
		assembled = append(assembled, up.chunks[i]...)
	}
	// finalizeUpload writes the file to disk and broadcasts an ack —
	// for a 100 MB upload, the disk write alone can take hundreds of
	// ms on a slow disk. Run it in a goroutine so the WS reader loop
	// can keep processing the viewer's keystrokes, resizes, and
	// pings without a perceptible stall right after a big upload.
	id, name, ttl := payload.UploadID, up.name, up.ttlSeconds
	go a.finalizeUpload(id, name, assembled, ttl)
}

// finalizeUpload writes the assembled bytes to ~/Downloads/reminal/ and
// schedules TTL deletion. Shared by the single-shot and chunked paths.
// uploadID is the originating viewer's upload ID — when present, we
// broadcast a TypeUploadAck so the viewer can auto-paste the path into
// the shell at the cursor.
func (a *Agent) finalizeUpload(uploadID, safe string, raw []byte, ttlSeconds int) {
	home, err := os.UserHomeDir()
	if err != nil {
		a.broadcastNotice(fmt.Sprintf("upload failed: %v", err))
		return
	}
	dir := filepath.Join(home, "Downloads", "reminal")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		a.broadcastNotice(fmt.Sprintf("upload failed: mkdir: %v", err))
		return
	}
	path, err := writeUnique(filepath.Join(dir, safe), raw, 0o644)
	if err != nil {
		a.broadcastNotice(fmt.Sprintf("upload failed: write: %v", err))
		return
	}

	// Best-effort: copy the absolute path to the host's clipboard so the
	// user can paste it straight into whatever app needs it (Claude Code,
	// `cat`, image-handling commands, etc.). Silent no-op if no clipboard
	// tool is available (headless Linux without xclip/wl-copy).
	clipNote := ""
	if copyToClipboard(path) {
		clipNote = " · path copied to host clipboard"
	}

	// Tell the originating viewer the resolved path so it can auto-type
	// it at the shell cursor — the part the user is actually here for
	// (uploading from a phone, then needing the path in `cat`, `claude`,
	// etc., is otherwise painful to copy off the terminal on a small
	// screen). Broadcast — non-originating viewers ignore via upload_id.
	a.broadcastUploadAck(uploadID, path)

	if ttlSeconds > 0 {
		// Cap at one year. A viewer-supplied ttl_seconds of, say,
		// 9999999999 would overflow time.Duration (int64 nanoseconds,
		// max ≈ 292 years) once multiplied by time.Second — time.AfterFunc
		// would then fire with an undefined duration, potentially
		// auto-deleting the file immediately. Anything past a year is
		// indistinguishable from "kept forever" anyway.
		if ttlSeconds > maxUploadTTLSeconds {
			ttlSeconds = maxUploadTTLSeconds
		}
		ttl := time.Duration(ttlSeconds) * time.Second
		a.broadcastNotice(fmt.Sprintf("uploaded %s (%s) · auto-delete in %s%s",
			path, humanByteSize(len(raw)), ttl, clipNote))
		// Write the deadline down before arming the timer. AfterFunc lives in
		// this process, and the person it was promised to is often about to
		// close the session: without a record, ending the session cancelled
		// the deletion and the file stayed on the host for good. The daemon
		// (and the next agent to start) sweeps the record — see uploadttl.go.
		rememberUploadTTL(path, time.Now().Add(ttl))
		time.AfterFunc(ttl, func() {
			if err := os.Remove(path); err != nil {
				if os.IsNotExist(err) {
					forgetUploadTTL(path)
					return
				}
				a.broadcastNotice(fmt.Sprintf("auto-delete failed for %s: %v", path, err))
				return // leave the record: the sweeper tries again
			}
			forgetUploadTTL(path)
			a.broadcastNotice(fmt.Sprintf("auto-deleted %s (TTL %s expired)", path, ttl))
		})
	} else {
		a.broadcastNotice(fmt.Sprintf("uploaded %s (%s) · kept forever%s",
			path, humanByteSize(len(raw)), clipNote))
	}
}

// stopControlListener tears down the per-agent Unix control socket so a
// follow-up process (the new image after a hot-restart Exec) can re-bind
// the same path. Safe to call multiple times.
func (a *Agent) stopControlListener() {
	if a.stopControlFn != nil {
		a.stopControlFn()
		a.stopControlFn = nil
	}
}

// broadcastUploadAck tells viewers an upload completed, scoped by the
// originating upload_id. Sent over the same encrypted channel as
// TypeNotify / TypeDownload. Non-originating viewers will see the
// message but ignore it (their pendingUploadIDs set doesn't contain
// this ID). Best-effort: no error path — if we can't send, the viewer
// just sees the in-band "[reminal] uploaded ..." notice and selects
// the path manually as before.
func (a *Agent) broadcastUploadAck(uploadID, path string) {
	if uploadID == "" {
		return
	}
	payload, err := json.Marshal(struct {
		UploadID string `json:"upload_id"`
		Path     string `json:"path"`
	}{UploadID: uploadID, Path: path})
	if err != nil {
		return
	}
	enc, err := a.box.Encrypt(payload)
	if err != nil {
		return
	}
	_ = a.toViewers(protocol.Message{Type: protocol.TypeUploadAck, Data: enc})
}

// copyToClipboard puts `text` onto the host's clipboard via whichever
// tool the platform provides. Returns true on success, false otherwise
// (no tool found, exec error). Best-effort by design — clipboard is a
// nice-to-have for uploads, not a hard requirement.
func copyToClipboard(text string) bool {
	var candidates [][]string
	switch runtime.GOOS {
	case "darwin":
		candidates = [][]string{{"pbcopy"}}
	case "linux":
		// Wayland first (`wl-copy`), then X11 (`xclip`), then `xsel`.
		candidates = [][]string{
			{"wl-copy"},
			{"xclip", "-selection", "clipboard"},
			{"xsel", "--clipboard", "--input"},
		}
	case "windows":
		// Native Win32 clipboard (CF_UNICODETEXT) — clip.exe would mangle
		// non-ASCII text through the OEM codepage.
		return writeClipboardNative(text)
	default:
		return false
	}
	for _, cmd := range candidates {
		if _, err := exec.LookPath(cmd[0]); err != nil {
			continue
		}
		c := exec.Command(cmd[0], cmd[1:]...)
		stdin, err := c.StdinPipe()
		if err != nil {
			continue
		}
		if err := c.Start(); err != nil {
			continue
		}
		_, _ = stdin.Write([]byte(text))
		_ = stdin.Close()
		if err := c.Wait(); err == nil {
			return true
		}
	}
	return false
}

// writeUnique saves raw as a new file at p, or at the first free name
// after it as uniquePath names them, and returns where. Each name is
// created exclusively (O_EXCL): one already there — a link to somewhere
// else among them, even one pointing at nothing yet — is never written
// through, and neither is one made between the look and the write.
func writeUnique(p string, raw []byte, perm os.FileMode) (string, error) {
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 1; i <= 10000; i++ {
		cand := p
		if i > 1 {
			cand = fmt.Sprintf("%s-%d%s", base, i, ext)
		}
		f, err := os.OpenFile(cand, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(raw)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(cand)
			return "", err
		}
		return cand, nil
	}
	return "", fmt.Errorf("no free name for %s", filepath.Base(p))
}

// uniquePath returns the first non-existing variant of p — appends -2, -3,
// etc. before the extension if the file already exists.
func uniquePath(p string) string {
	if _, err := os.Stat(p); err != nil {
		return p
	}
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d%s", base, i, ext)
		if _, err := os.Stat(candidate); err != nil {
			return candidate
		}
	}
}

// stripControlChars removes C0 / C1 / DEL bytes from s. Used to sanitize
// viewer-supplied strings (filenames, names) before they reach a path
// that renders to a terminal — otherwise a malicious viewer could
// embed escape sequences in their upload's filename and disrupt the
// host's display (clear screen, change title, ring bell on a loop) the
// next time we log a notice mentioning the name.
func stripControlChars(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b == 0x7f {
			continue
		}
		out = append(out, b)
	}
	return string(out)
}

// humanByteSize renders an int as 1.2 KB / 47.93 MB style for human display.
func humanByteSize(n int) string {
	const (
		kb = 1000
		mb = 1000 * kb
		gb = 1000 * mb
	)
	switch {
	case n < kb:
		return fmt.Sprintf("%d B", n)
	case n < mb:
		return fmt.Sprintf("%.2f KB", float64(n)/kb)
	case n < gb:
		return fmt.Sprintf("%.2f MB", float64(n)/mb)
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/gb)
	}
}

// broadcastNotice writes a one-line dim status to the host's stdout AND
// appends it to the scrollback (so every connected viewer sees it too).
// Used for out-of-band agent events like file uploads.
func (a *Agent) broadcastNotice(text string) {
	line := fmt.Sprintf("\r\n\x1b[2m[reminal] %s\x1b[0m\r\n", text)
	if a.localActive {
		_, _ = os.Stdout.Write([]byte(line))
	}
	a.record([]byte(line))
}

// pause is invoked from the SIGUSR1 handler when the user runs
// `reminal stop`. It closes the live WS (if any) so the relay sees us go
// offline immediately, clears the on-disk session record so attach can't
// reach a non-broadcasting agent, and flips the paused flag so the main
// reconnect loop stops trying. The PTY pumps keep running, so the host
// terminal continues working as a plain local shell.
func (a *Agent) pause() {
	a.recordMu.Lock()
	if !a.paused.CompareAndSwap(false, true) {
		a.recordMu.Unlock()
		return // already paused
	}
	_ = session.ClearActiveIfOwn(a.sessionID, os.Getpid())
	a.recordMu.Unlock()
	_ = session.ClearHookState(a.sessionID)
	_ = session.ClearRestore(a.sessionID) // stopped on purpose: not to come back
	session.LogRestore(a.sessionID, "paused: sharing stopped (reminal stop), its shell goes on (pid %d)", os.Getpid())
	a.currentConnMu.Lock()
	if a.currentConn != nil {
		closeRelayConn(a.currentConn, "paused")
	}
	a.currentConnMu.Unlock()
	// Drop the [HOST] terminal chrome — Run()'s defer only fires on real
	// shutdown, but here Run() keeps going (local shell continues), so
	// without this the green cursor + "(host)" title would lie about
	// our state until the user finally types `exit`.
	if a.localActive {
		clearHostIndicator()
	}
	agentNotify("\n  [%s] Sharing stopped. Local shell continues — type `exit` or Ctrl-] to quit.\n",
		time.Now().Format("15:04:05"))
}

// agentNotify writes a one-line dim status to stdout. Used for operational
// events (viewer connect/disconnect, reconnect retries, shutdown signals,
// exit summary) so they read as background metadata against the shell's own
// output rather than competing content. Initial banner stays at full
// brightness because that's the info the user actively needs to see.
//
// Always emits CRLF line endings — most agentNotify calls happen while
// the host terminal is in raw mode (set by Run's MakeRaw), where a bare
// LF moves the cursor down without returning to column 0, producing a
// staircase where each subsequent line is indented further right than
// the last. The defer order also means the exit-summary notify runs
// BEFORE xterm.Restore, so even the final "session ended" line needs
// this treatment. Writing CRLF in cooked mode is harmless — the tty
// driver tolerates the extra CR.
func agentNotify(format string, args ...interface{}) {
	s := fmt.Sprintf(format, args...)
	// Normalise any pre-existing \r\n to \n first, then expand back to
	// \r\n, so callers can write either and we always emit the right one.
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\n", "\r\n")
	fmt.Print("\x1b[2m" + s + "\x1b[0m")
}

// sizeLog traces wrap → min → PTY. Off unless REMINAL_SIZELOG is set, so
// a live session can `REMINAL_SIZELOG=1 reminal restart` and watch which
// hop is wrong without a special build.
func sizeLog(format string, args ...interface{}) {
	if os.Getenv("REMINAL_SIZELOG") == "" {
		return
	}
	agentNotify("  [size] "+format+"\n", args...)
}

// printQR renders a scannable QR for the join URL with the PIN in the URL
// fragment (#p=...). The fragment never leaves the phone — it's read by the
// page's JS to autofill the PIN field, giving a one-tap join from mobile.
func (a *Agent) printQR() {
	out := bannerOut()
	joinURL := fmt.Sprintf("%s/?s=%s#p=%s", a.webURL, a.sessionID, a.pin)
	fmt.Fprintln(out, "  Scan to join from your phone:")
	fmt.Fprintln(out)
	printJoinQR(out, joinURL)
	fmt.Fprintln(out)
}

// pumpPTY reads the PTY forever, encrypts each chunk and stores it in the
// resolveSeedGeometry picks the geometry the snapshot emulator and history
// rebuild start from. Precedence: the size a viewer last applied → the live
// PTY's own size → an 80x24 fallback. The PTY step is what matters on hot-restart
// resume: no viewer has reported a size yet, but the inherited PTY still carries
// the dimensions the shell is rendering at. Without it initScreen seeds 80x24, so
// every byte emitted before the first viewer resize replays through the history
// rebuild at the wrong height and mis-anchors into duplicated scrollback.
func resolveSeedGeometry(lastCols, lastRows uint16, ptySize func() (uint16, uint16, error)) (uint16, uint16) {
	if lastCols > 0 && lastRows > 0 {
		return lastCols, lastRows
	}
	if ptySize != nil {
		if c, r, err := ptySize(); err == nil && c > 0 && r > 0 {
			return c, r
		}
	}
	return 80, 24
}

// initScreen sets up the headless emulator used for snapshot-on-attach, unless
// REMINAL_SNAPSHOT=0 disables it (falling back to raw replay). Sized to the
// current PTY size; kept in sync by feedScreen / resizeScreen.
func (a *Agent) initScreen() {
	if os.Getenv("REMINAL_SNAPSHOT") == "0" {
		return
	}
	a.scrollbackLines = config.SnapshotScrollbackLines()
	a.scrollbackBytes = config.SnapshotScrollbackBytes()
	var ptySize func() (uint16, uint16, error)
	if a.term != nil {
		ptySize = a.term.Getsize
	}
	cols, rows := a.screenGeometry()
	// A session started in the background has no size at all until someone
	// opens it: no host terminal gave it one and no viewer has. Programs that
	// size themselves to the terminal then draw NOTHING — Codex and the
	// Antigravity CLI sit on a blank screen until a viewer arrives, while
	// Claude Code and cursor-agent fall back to 80x24 of their own accord. It
	// starts at the size the emulator here is seeded with, so what it draws is
	// what a viewer is later shown.
	if ptySize != nil {
		if c, r, err := ptySize(); err == nil && (c == 0 || r == 0) {
			_ = a.term.Resize(cols, rows)
		}
	}
	if scr, err := newSessionScreen(int(cols), int(rows), a.scrollbackLines); err != nil {
		// No copy of the screen to join from: viewers are given the raw
		// replay instead, as with REMINAL_SNAPSHOT=0.
		log.Printf("no screen copy for joins: %v", err)
	} else {
		a.screenMu.Lock()
		a.screen = scr
		a.sbLen = 0 // fresh emulator: the shrink watch starts from empty
		a.screenMu.Unlock()
		if a.buf != nil {
			// The size the ring's first output was written at: a restart
			// replays it from there (replayDump).
			a.buf.SetBase(int(cols), int(rows))
		}
	}

	// Attention detector: classifies working/awaiting-input/done for `reminal
	// list`. Always runs; REMINAL_ATTENTION_PROBE adds a raw-sample log. See
	// attention_probe.go.
	a.startAttention()
}

// screenGeometry is the size a copy of the screen is made at: the size last
// applied to the terminal, else the terminal's own (resolveSeedGeometry).
func (a *Agent) screenGeometry() (cols, rows uint16) {
	var ptySize func() (uint16, uint16, error)
	if a.term != nil {
		ptySize = a.term.Getsize
	}
	applied := a.sizeBook.lastApplied()
	return resolveSeedGeometry(applied.cols, applied.rows, ptySize)
}

// record is the single path that commits a chunk of plaintext output to both
// the emulator and the scrollback buffer, under screenMu. Doing both under one
// lock keeps the invariant the snapshot relies on: the emulator's state always
// corresponds exactly to the buffer through its latest seq, so a snapshot can be
// tagged with that seq without duplicating or dropping a chunk on the joiner.
func (a *Agent) record(p []byte) {
	a.screenMu.Lock()
	p = a.conhostClear.feed(p)
	a.rebuildScreenLocked()
	if a.screen != nil {
		_, _ = a.screen.Write(p)
		a.dropFailedScreenLocked()
	}
	if a.screen != nil {
		a.noteScrollbackLen()
	}
	// Before the append that wakes the sender: a joiner's snapshot waiting
	// on a resize's redraw reads these when it is woken (settleAfterResize).
	now := time.Now().UnixNano()
	a.outputAt.Store(now)
	if bytes.Contains(p, syncEnd) {
		a.syncEndAt.Store(now)
	}
	if enc, err := a.box.Encrypt(p); err == nil {
		a.buf.Append(enc)
	}
	a.unlockScreen()
}

// noteScrollbackLen watches the emulator's scrollback for a SHRINK and, on one,
// forgets every resize segment. Segment positions are absolute scrollback
// indices, valid only while scrollback grows (the emulator never reflows it, and
// eviction at the cap keeps the length pinned, not shrinking). One thing does
// shrink it: ESC[3J, erase-scrollback — rare on Unix (`clear` at the end of a
// session), routine on Windows, where conhost's PowerShell shim emits
// ESC[H ESC[2J ESC[3J whenever the shell blanks its whole buffer, which
// PowerShell does on resize. Left stale, those indices point past the end of the
// rendered history and dropResizeRepaints slices with from > to — the
// "slice bounds out of range [12:0]" panic that killed Windows sessions the
// moment a viewer resized. Caller holds screenMu.
func (a *Agent) noteScrollbackLen() {
	n := a.screen.HistoryLen()
	if n < a.sbLen {
		a.resizeSegs = nil
		a.segsGen++
	}
	a.sbLen = n
}

// resizeSeg is one resize's repaint fingerprint: the scrollback position where its
// frame-overflow can land, a generous bound on how far it can reach, and the word
// stream of the screen that was being repainted (see Agent.resizeSegs).
type resizeSeg struct {
	start   int      // scrollback length at the resize — overflow lands at/after here
	maxOver int      // overflow can't exceed this many lines (frame height, re-wrap slack)
	words   []string // word stream of the screen captured at the resize
}

// regionWords returns the word stream of lines[from:to] (bounds clamped).
func regionWords(lines []string, from, to int) []string {
	if from < 0 {
		from = 0
	}
	if to > len(lines) {
		to = len(lines)
	}
	// from > to is not merely a clamped range but a stale index: the caller's
	// segment positions predate a scrollback that has since shrunk. Return
	// nothing rather than panicking on an inverted slice — the empty word
	// stream simply contributes no corpus, so no line can be dropped by it.
	// (Windows: conhost's PowerShell shim emits ESC[3J on a whole-buffer clear,
	// which empties the emulator's scrollback under absolute segment indices.)
	if from > to {
		return nil
	}
	var w []string
	for _, l := range lines[from:to] {
		w = append(w, dedupWords(l)...)
	}
	return w
}

// maxResizeSegs bounds the fingerprint list; beyond it the oldest segments are
// forgotten (their copies, if any, just stay — bounded imperfection, never loss).
//
// Sizing: a segment must live as long as the stamps it guards remain in
// scrollback, and long-lived mobile sessions burn resizes fast (a keyboard
// open/close per message, plus reconnects — a 32-segment window was exhausted
// within minutes of heavy use, leaving old stamps permanent). Each segment
// stores one screen's words (~500 words ≈ 4 KB), so 1024 segments cost a few
// MB of memory at worst; snapshot-time matching stays cheap because segment
// regions partition the scrollback (total region work is O(lines), and the
// per-segment shingle build is bounded by maxResizeSegWords). Measured: a
// snapshot over 20k lines with 1024 live segments builds in well under 100ms,
// and snapshots only run on reconnect / quiesce-refresh, never per keystroke.
const maxResizeSegs = 1024

// maxResizeSegWords caps one segment's captured word stream so an exotic
// (very tall) screen can't make segments arbitrarily heavy.
const maxResizeSegWords = 1200

// resizeScreen keeps the emulator's dimensions in step with the PTY so the
// snapshot matches the size viewers render at.
func (a *Agent) resizeScreen(cols, rows uint16) {
	if cols == 0 || rows == 0 {
		return
	}
	a.screenMu.Lock()
	// Read under the lock: a screen that failed is dropped mid-session
	// (dropFailedScreenLocked).
	if a.screen == nil {
		a.screenMu.Unlock()
		return
	}
	defer a.kickAttention() // after the screen lock is let go
	// Arm before the emulator changes size so a racing PTY read cannot
	// apply the shim to the pre-anchor screen.
	a.resizedAt = time.Now()
	a.armResizeClearGuardLocked()
	// Fingerprint the frame the app is ABOUT to repaint: capture the pre-resize
	// screen's words (width-invariant — re-wrapping moves line breaks, not words)
	// and where in scrollback the repaint's overflow would land. The overflow of a
	// re-wrapped frame can exceed the old row count (narrower = taller), so the
	// positional bound is generous — the WORD match is what makes dropping safe.
	prevRows := a.screen.Height()
	var fw []string
	for _, r := range strings.Split(a.screen.Render(), "\n") {
		fw = append(fw, dedupWords(r)...)
		if len(fw) >= maxResizeSegWords {
			fw = fw[:maxResizeSegWords]
			break
		}
	}
	// Resize as the viewer's terminal does (sessionScreen.Resize): a shrink
	// drops the rows under the cursor and scrolls the top off into history,
	// a grow reveals history back onto the screen, a width change re-wraps.
	// Lines move between the screen and the scrollback, so the segment's
	// scrollback position is taken AFTER it. Those moved rows are real
	// history; only the app's later repaint is overflow this segment may
	// drop, and recording the position beforehand would put genuine content
	// inside the drop window.
	a.screen.Resize(int(cols), int(rows))
	if a.dropFailedScreenLocked() {
		a.unlockScreen()
		return
	}
	// Segments are in lines as the program wrote them, which a resize
	// re-wraps but never renumbers (History). A grow pulls lines back out of
	// scrollback, though: one that would leave an older segment past the
	// end of the history forgets them all, or dropRepaints would slice past
	// it. And the rows it holds change with the width, so their count is
	// taken again rather than read as a clear (noteScrollbackLen).
	// Not counted when the segments would be stale for a join anyway
	// (staleSegs: a history as long as the bound in rows), and counted
	// without formatting the whole history when not (HistoryLines).
	if a.scrollbackLines > 0 && a.screen.HistoryLen() >= a.scrollbackLines {
		a.resizeSegs = nil
		a.segsGen++
		a.sbLen = a.screen.HistoryLen()
		if a.buf != nil {
			a.buf.AppendResize(int(cols), int(rows))
		}
		a.unlockScreen()
		return
	}
	cur := a.screen.HistoryLines()
	if a.screen.TakePruned() {
		// The history's oldest lines went (its byte budget): every older
		// segment's position moved. This one counts from the top as it is.
		a.resizeSegs = nil
	}
	for _, s := range a.resizeSegs {
		if s.start > cur {
			a.resizeSegs = nil
			break
		}
	}
	a.sbLen = a.screen.HistoryLen()
	a.resizeSegs = append(a.resizeSegs, resizeSeg{start: cur, maxOver: prevRows*4 + 8, words: fw})
	if len(a.resizeSegs) > maxResizeSegs {
		a.resizeSegs = a.resizeSegs[len(a.resizeSegs)-maxResizeSegs:]
	}
	a.segsGen++
	if a.buf != nil {
		// Marker for a restart's replay: bytes after this point were emitted
		// for the new geometry. Under screenMu so it orders correctly against
		// record()'s appends.
		a.buf.AppendResize(int(cols), int(rows))
	}
	a.unlockScreen()
}

// armResizeClearGuardLocked records that WriteClearScreen on the PTY
// stream is ConPTY echoing THIS Resize, not application output.
// Caller holds screenMu.
func (a *Agent) armResizeClearGuardLocked() {
	if filterHostMirror {
		a.conhostClear.arm()
	}
}

// snapshotFrame returns the encrypted snapshot of the current screen+scrollback
// and the seq it represents (everything through that seq). Built under screenMu
// with the latest seq read in the same critical section, so the frame and seq
// are consistent. Returns ("", 0) if snapshots are disabled or building fails.
// snapshotHistory renders the emulator's native scrollback for the reconnect snapshot.
//
// Three dedup passes run over it, in order, all lossless by construction:
//  1. dropResizeRepaints: per-resize captured-frame segments — position bounds the
//     search, content decides, and a row is dropped only if it also provably
//     re-occurs later. Kills cross-width resize-repaint stamps (see resizeSegs).
//  2. dedupBlocks: collapses paragraphs the app re-emitted VERBATIM (same word key);
//     keep-first, length-gated, plus truncated-prefix fragments of seen paragraphs.
//  3. dedupAgainstFrame: drops committed lines that are stale re-emissions of the
//     app's CURRENT frame. The content still paints in the frame at the snapshot's
//     bottom, so nothing the user could scroll to disappears.
//
// History note: a position-ONLY band drop (no content check) shipped once and was
// removed — on a fresh agent it swallowed the entire buffer ("nothing to scroll").
// TestSnapshotNeverDropsScrollback guards against that class regressing. Every drop
// rule since requires a content match; pure position is never sufficient.
// Caller holds screenMu.
func (a *Agent) snapshotHistory() []string {
	lines := a.screen.History() // uncapped: segment indices are absolute
	lines = a.dropResizeRepaints(lines)
	screen := a.screen.Render()
	return dedupAgainstFrame(dedupHistory(lines, a.resizeSegs, screen, a.scrollbackLines, true), strings.Split(screen, "\n"))
}

// dedupHistory is snapshotHistory's middle, of what it is given: the resize
// repaints dropped (unless dropped already: dropped), the newest maxLines
// kept, and dedupBlocks. A pure function of its arguments, so it runs outside
// screenMu (joinHistory).
func dedupHistory(lines []string, segs []resizeSeg, screen string, maxLines int, dropped bool) []string {
	if !dropped {
		lines = dropRepaints(lines, segs, screen)
	}
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return dedupBlocks(lines)
}

// dropResizeRepaints removes, for every resize EXCEPT the newest, the lines its frame
// repaint stamped into scrollback: within that resize's positional segment, exactly
// the lines whose words match the frame captured at that resize (see resizeSegs).
// The newest segment is the CURRENT frame's own overflow — the frame's top rows above
// the live screen — which the viewer needs, so it is never touched. Position bounds
// the search, captured-frame content decides — genuine output never matches, so it
// can never be dropped, no matter how it interleaves with a resize burst.
// Skipped entirely once the emulator may have evicted from the front of scrollback
// (absolute indices would be stale). Caller holds screenMu.
func (a *Agent) dropResizeRepaints(lines []string) []string {
	if a.staleSegs(len(lines)) {
		return lines
	}
	return dropRepaints(lines, a.resizeSegs, a.screen.Render())
}

// staleSegs says whether the resize segments are of no use for a history of n
// lines, and forgets them when its front may have been evicted (absolute
// indices would be stale). Caller holds screenMu.
func (a *Agent) staleSegs(n int) bool {
	if len(a.resizeSegs) < 2 {
		return true
	}
	if a.scrollbackLines > 0 && (n >= a.scrollbackLines || a.screen.HistoryLen() >= a.scrollbackLines) {
		a.resizeSegs = nil // eviction possible: indices stale, start fresh
		a.segsGen++
		return true
	}
	return false
}

// dropRepaints is dropResizeRepaints of what it is given: segs (at least two,
// none stale) and the live screen as rendered. Pure, so outside screenMu.
func dropRepaints(lines []string, segs []resizeSeg, screenRender string) []string {
	if len(segs) < 2 {
		return lines
	}
	drop := make([]bool, len(lines))
	// Existence corpus, built newest-to-oldest: a row may be dropped only if its
	// content provably appears again LATER — in a newer segment's region or on the
	// live screen. Stale repaint copies always do (that's what makes them stale);
	// a row pushed off the screen by a repaint (content ABOVE the app's frame,
	// whose pushed copy is the ONLY copy) never does, so it can never be lost —
	// even for apps whose repaint covers less than the captured screen.
	var scw []string
	for _, r := range strings.Split(screenRender, "\n") {
		scw = append(scw, dedupWords(r)...)
	}
	last := segs[len(segs)-1]
	corpus := buildShingles(scw)
	corpusWords := make(map[string]bool, len(scw))
	addWords := func(ws []string) {
		for _, w := range ws {
			corpusWords[w] = true
		}
	}
	addWords(scw)
	lastRegion := regionWords(lines, last.start, len(lines))
	addShingles(corpus, lastRegion)
	addWords(lastRegion)
	for i := len(segs) - 2; i >= 0; i-- {
		seg := segs[i]
		end := seg.start + seg.maxOver
		if nxt := segs[i+1].start; nxt < end {
			end = nxt
		}
		if end > len(lines) {
			end = len(lines)
		}
		if seg.start < 0 || seg.start >= end {
			continue
		}
		capMask := frameMatchedDropMask(lines[seg.start:end], seg.words)
		laterMask := coverageDropMask(lines[seg.start:end], corpus, corpusWords)
		for k := range capMask {
			if capMask[k] && laterMask[k] {
				drop[seg.start+k] = true
			}
		}
		// This segment's region is now "later" for every older segment.
		segRegion := regionWords(lines, seg.start, end)
		addShingles(corpus, segRegion)
		addWords(segRegion)
	}
	return compactDropped(lines, drop)
}

func (a *Agent) snapshotFrame() (string, uint64) {
	// Native reconstruction: a.screen faithfully emulates the real terminal, so its
	// scrollback + screen reproduce exactly what a viewer saw. Committed history that
	// scrolled past the app's re-render window is 1× by construction (never re-emitted),
	// and rows are clean — unlike the retired vviewWriter tall-replay, whose row
	// translation merged characters across resizes ("…resize eventme line…"). The
	// seam-cut in buildSnapshot trims the live frame's echo off the history tail.
	// (Verified against real Claude Code: on resize it repaints only its bounded frame,
	// ~one screen, not the whole session — so scrolled-off history is genuinely clean.)
	a.screenMu.Lock()
	if a.screen == nil {
		a.screenMu.Unlock()
		return "", 0
	}
	in := a.joinInputs()
	if a.dropFailedScreenLocked() {
		a.unlockScreen()
		return "", 0
	}
	latest := a.buf.LatestSeq()
	a.unlockScreen()
	// What a join paints is made from that copy, outside screenMu: output
	// and other viewers wait only for the copy, not for the render and the
	// dedup passes over the whole history (joinHistory).
	history := a.joinHistory(in)
	// Clamp the plaintext budget so the ENCRYPTED frame fits the relay's 1 MiB WS
	// limit. The snapshot is sent as ONE un-chunked frame (unlike uploads/downloads),
	// box.Encrypt base64-inflates it ~4/3, and the screen + message wrapper add more —
	// so a 2 MiB history budget (once the default) produced a ~1.1 MiB frame that the relay
	// (Cloudflare DO / SetReadLimit) drops, breaking reconnect for large-scrollback
	// sessions. maxSnapshotPlaintext keeps the frame safely under the cap; smaller
	// snapshots are unaffected.
	budget := a.scrollbackBytes
	if budget <= 0 || budget > maxSnapshotPlaintext {
		budget = maxSnapshotPlaintext
	}
	snap := paintSnapshot(in.view, history, nil, budget, false)
	if snap == "" {
		return "", 0
	}
	enc, err := a.box.Encrypt([]byte(snap))
	if err != nil {
		return "", 0
	}
	return enc, latest
}

// joinIn is what a join's snapshot is made of, copied under screenMu
// (joinInputs) so the rest needs no lock.
type joinIn struct {
	rows     []string    // the history (sessionScreen.History), shared: never changed once made
	histKey  string      // the screen's Gen it was made at: what renderedHistory's cache is keyed by
	segs     []resizeSeg // nil when of no use (staleSegs)
	segsGen  uint64
	maxLines int
	view     snapView
}

// joinInputs copies what a join needs. Cheap: one screen rendered, the rows'
// list and the segments copied, the history's key. Caller holds screenMu.
func (a *Agent) joinInputs() joinIn {
	rows := a.screen.History()
	in := joinIn{rows: rows, histKey: a.screen.HistoryKey(), maxLines: a.scrollbackLines, view: viewOf(a.screen)}
	if !a.staleSegs(len(rows)) {
		// Shared, not copied: a segment is never changed once made, and the
		// list is only appended to (past this one's length), trimmed or
		// dropped — each leaves what this slice sees as it was.
		in.segs = a.resizeSegs
	}
	in.segsGen = a.segsGen
	return in
}

// joinHistory is snapshotHistory of a join's copy, made outside screenMu and
// kept: each stage is reused while what it is of is unchanged, so a join to a
// session whose history and screen have not moved since the last renders
// nothing. The stages, and what each is keyed by:
//   - the rendered rows: the history (renderedHistory's cache, shared with the
//     hot-restart dump) — rendered capped at maxLines, which the scrollback
//     itself is capped at, so the same rows snapshotHistory renders uncapped;
//   - those with the resize repaints dropped, capped, dedupBlocks: and the
//     segments (segsGen), and the screen while there are segments to drop by
//     (dropRepaints reads it);
//   - that, dedupAgainstFrame: and the screen.
//
// Byte for byte what snapshotHistory gives for the same state
// (TestJoinHistoryIsSnapshotHistory).
func (a *Agent) joinHistory(in joinIn) []string {
	dedupKey, finalKey := joinKeys(in)
	a.screenMu.Lock()
	if a.joinFinal != nil && a.joinFinalKey == finalKey {
		h := a.joinFinal
		a.screenMu.Unlock()
		return h
	}
	var rendered, deduped []string
	if a.joinDeduped != nil && a.joinDedupedKey == dedupKey {
		deduped = a.joinDeduped
	} else if a.histCache != nil && a.histKey == in.histKey {
		rendered = a.histCache
	}
	a.screenMu.Unlock()
	if deduped == nil {
		if rendered == nil {
			rendered = in.rows
			if in.maxLines > 0 && len(rendered) > in.maxLines {
				rendered = rendered[len(rendered)-in.maxLines:]
			}
			a.screenMu.Lock()
			a.histCache, a.histKey = rendered, in.histKey
			a.screenMu.Unlock()
		}
		deduped = dedupHistory(rendered, in.segs, in.view.screen, in.maxLines, false)
	}
	final := dedupAgainstFrame(deduped, strings.Split(in.view.screen, "\n"))
	a.screenMu.Lock()
	a.joinDeduped, a.joinDedupedKey = deduped, dedupKey
	a.joinFinal, a.joinFinalKey = final, finalKey
	a.screenMu.Unlock()
	return final
}

// joinKeys are what joinHistory's later stages are kept by: everything each
// is made from (TestJoinKeysAreOfWhatTheStagesRead).
func joinKeys(in joinIn) (dedupKey, finalKey string) {
	dedupKey = in.histKey + "\x00" + strconv.FormatUint(in.segsGen, 10)
	if in.segs != nil {
		dedupKey += "\x00" + in.view.screen // dropRepaints reads the screen too
	}
	return dedupKey, dedupKey + "\x00" + in.view.screen
}

// scrollback. The sender goroutine drains the scrollback over the websocket.
func (a *Agent) pumpPTY() {
	buf := make([]byte, 4096)
	for {
		n, err := a.term.Read(buf)
		if n > 0 {
			// Record liveness + sniff the shell's window title so
			// `reminal list` can order recent-first and show a "running: …"
			// hint. Both are cheap and update in-memory only; the on-disk
			// rewrite is throttled by metaFlushLoop.
			a.markActivity(time.Now())
			a.outSinceFree.Add(int64(n))
			a.shellPrinted.Store(true)
			a.feedTitle(buf[:n])
			// Mirror to the host's stdout so the user typing at the agent
			// terminal sees the shell's output as if they had run it
			// directly. The same bytes go into scrollback for remote viewers —
			// hostMirror only filters what reaches the host TERMINAL, and never
			// modifies the chunk record() is about to take.
			if a.localActive {
				_, _ = os.Stdout.Write(a.hostMirror.forward(buf[:n]))
			}
			// Watched on the way past: whether the program wants pasted text
			// marked as pasted (see inject.go).
			a.sniffBracketedPaste(buf[:n])
			a.record(buf[:n])
		}
		if err != nil {
			a.ptyGone.Store(true)
			return
		}
	}
}

// requestShutdown asks Run() to wind the session down the graceful way: it
// returns, its defers close the PTY (which ends the shell) and hand the host
// terminal back — raw mode off, session chrome cleared, leaked modes reset.
// Idempotent, and safe from any goroutine: Ctrl-] and the control socket's
// "quit" both land here, and either may arrive first.
func (a *Agent) requestShutdown() {
	a.hostEscapeOnce.Do(func() { close(a.hostEscape) })
}

// pumpHostStdin reads the agent's local terminal stdin and writes each chunk
// straight into the PTY — making the host terminal an interactive shell, same
// as a `reminal connect` session would be. Ctrl-] (telnet's traditional
// escape) is intercepted: the byte itself is not forwarded, and the first
// press pauses sharing (closes the WS, kicks viewers) while keeping the
// local shell intact. A second press while already paused fully exits
// reminal. This way the user can stop broadcasting without losing the
// long-running command they have going inside the shell.
func (a *Agent) pumpHostStdin() {
	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		if a.converting.Load() {
			// The console now belongs to the in-process viewer becomeViewer
			// is starting; stop competing for stdin. The chunk in hand is
			// the wake-up nudge (or a doomed keystroke), not input to
			// forward.
			return
		}
		if a.restarting.Load() {
			// Handoff in flight but the console's fate isn't decided yet —
			// keep the pump ALIVE (a failed restart reclaims this session
			// and still needs a working keyboard), just don't forward: the
			// shell connection is (or is about to be) superseded. A read
			// error still ends the pump — spinning on an erroring stdin
			// would burn a core for the whole handoff window.
			if err != nil {
				return
			}
			continue
		}
		if n > 0 {
			data := buf[:n]
			a.noteInput(data)
			if i := bytes.IndexByte(data, escapeKey); i >= 0 {
				// Flush bytes before the escape to the PTY.
				if i > 0 {
					_, _ = a.typeIn(data[:i])
				}
				if a.paused.Load() {
					// Second Ctrl-] (already paused) — fully exit.
					a.requestShutdown()
					return
				}
				// First Ctrl-]: stop broadcasting but keep the
				// host terminal + PTY + running processes alive.
				a.pause()
				// Continue pumping any bytes that came AFTER the
				// escape (likely none — Ctrl-] is usually pressed
				// solo — but handle the edge case anyway).
				if rest := data[i+1:]; len(rest) > 0 {
					_, _ = a.typeIn(rest)
				}
			} else {
				_, _ = a.typeIn(data)
			}
		}
		if err != nil {
			return
		}
	}
}

// logPanicStack appends a recovered panic and its stack to
// ~/.reminal/panic.log. A recovered panic is invisible by design — the session
// simply reconnects — so without this the bug that caused it leaves no trace
// beyond a one-line notice. Best-effort: a session must never fail because its
// crash log couldn't be written.
func logPanicStack(what string, r interface{}) {
	// Where a session's end is read from (ended.go), a line says it went on
	// past a fault, and where the stack is.
	if id, _ := servedSession.Load().(string); id != "" {
		session.LogRestore(id, "recovered from a panic in %s: %v (pid %d); its stack is in panic.log", what, r, os.Getpid())
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(home, ".reminal", "panic.log"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "\n=== %s · %s · %v\n%s\n",
		time.Now().Format(time.RFC3339), what, r, debug.Stack())
}

// guardPanic runs fn and turns a panic into an error, tagged with what was
// running. The connection's goroutines use it so a fault in one pump costs a
// reconnect rather than the process — the same trade runConnection's own
// recover makes. The stack is written to the panic log for diagnosis; the
// error carries only the value, so the reconnect notice stays one line.
func guardPanic(what string, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			logPanicStack(what, r)
			err = fmt.Errorf("recovered from panic in %s: %v", what, r)
		}
	}()
	return fn()
}

// goGuarded runs fn on its own goroutine with panic recovery. runReader's
// guardPanic wraps the reader goroutine, but a panic in a CHILD goroutine
// escapes it (recover only fires in the same goroutine) — so a fault while
// handling untrusted, relay-forwarded input, or in a background self-heal, would
// otherwise crash the whole process (for the never-exiting daemon, until a
// reboot). Contain and log it instead, like the reader does.
func (a *Agent) goGuarded(what string, fn func()) {
	go func() { _ = guardPanic(what, func() error { fn(); return nil }) }()
}

func (a *Agent) runConnection(shellExit <-chan struct{}) (err error) {
	// A panic in a viewer-message handler (the read-loop dispatch below processes
	// untrusted input) must NOT crash the agent — that would kill the shell session
	// for the host and every viewer. Recover it into an error so the reconnect loop
	// re-establishes the connection instead. Registered first, so it runs LAST
	// (after the cleanup defers below) — the WS is closed and state reset before we
	// reconnect. Standard server resilience (cf. http.Server per-request recover).
	defer func() {
		if r := recover(); r != nil {
			logPanicStack("connection handler", r)
			err = fmt.Errorf("recovered from panic in connection handler: %v", r)
		}
	}()
	// Relay-only setup — none of this applies to a local (same-machine) attach,
	// which has no relay to register with and is its own audience (see serveConn
	// and serveAttach):
	//   - authenticate: prove control to the RELAY with our token. A second
	//     socket the last connection switched to (relaylink.go) has already.
	//   - currentConn: the live relay conn `reminal stop` closes on pause.
	//   - signalRegistered: release the spawn handshake once the relay has us —
	//     doing it here (not at Run start) closes the race where the web "new
	//     session" button connected before the child had registered. Fires once.
	//   - viewerCount reset: a count carried across a reconnect can be stale,
	//     most damagingly stale-high — streaming to a relay with nobody attached,
	//     each chunk a billable Durable Object request. Start at zero and let a
	//     surviving viewer re-prove itself with TypeResume.
	//   - relayLinkNow: the link watch that notices this socket going dark.
	next := a.takeRelayNext()
	if next == nil {
		t0 := time.Now()
		conn, err := a.dialRelay(context.Background())
		if err != nil {
			return err
		}
		if err := a.authenticate(conn); err != nil {
			_ = conn.Close()
			return err
		}
		next = &relayHandoff{conn: conn, took: time.Since(t0)}
	}
	conn := next.conn
	link := a.newRelayLink(conn, next.took)
	a.relayLinkNow.Store(link)
	defer a.endRelayLink(link)
	a.currentConnMu.Lock()
	a.currentConn = conn
	a.currentConnMu.Unlock()
	defer func() {
		a.currentConnMu.Lock()
		a.currentConn = nil
		a.currentConnMu.Unlock()
	}()
	a.signalRegistered()
	if a.outageSaid {
		a.outageSaid = false
		agentNotify("  reminal: back online.\n")
	}
	a.viewerSizeMu.Lock()
	a.viewerCount = 0
	a.viewerSizeMu.Unlock()

	return a.serveConn(conn, shellExit, false, link)
}

// serveConn runs the session protocol — the reader, sender, and ping pumps —
// over one already-open connection until the shell exits, the host escapes, or
// the connection drops. Shared by the relay path (runConnection) and the local
// attach listener (serveAttach). local=true marks a same-machine attach: its
// sender streams regardless of the relay's viewer count, since a local viewer
// is its own audience with no billable relay hop to gate on. link, on the
// relay path, watches the socket and pings it (relaylink.go); without one, a
// plain keepalive ping.
func (a *Agent) serveConn(conn *websocket.Conn, shellExit <-chan struct{}, local bool, link *relayLink) (err error) {
	// The read-loop dispatch processes untrusted viewer input; a handler panic
	// must not crash the agent (it would kill the host shell and every viewer).
	// Recover it into an error — the relay loop reconnects; a local attach just
	// drops that one connection.
	defer func() {
		if r := recover(); r != nil {
			logPanicStack("connection handler", r)
			err = fmt.Errorf("recovered from panic in connection handler: %v", r)
		}
	}()
	defer conn.Close()
	conn.SetReadLimit(maxRelayMessageBytes) // untrusted peer — bound frame size
	if local && a.sleeping.Load() {
		closeRelayConn(conn, "asleep") // going to sleep: it waits for the wake
		return nil
	}
	if local {
		a.addLocalConn(conn)
		defer a.removeLocalConn(conn)
	}

	cursorCh := make(chan uint64, 4)
	stop := make(chan struct{})
	var stopOnce sync.Once
	closeStop := func() { stopOnce.Do(func() { close(stop) }) }

	// Each pump needs its own recover — a defer here cannot catch a panic in a
	// goroutine it spawns. Not theoretical: a snapshot built over a scrollback
	// the shell had just erased once panicked inside runSender and took the whole
	// session (host shell included) down; converted to an error it costs one
	// reconnect instead.
	readerDone := make(chan error, 1)
	go func() {
		readerDone <- guardPanic("agent read loop", func() error { return a.runReader(conn, cursorCh) })
	}()
	senderDone := make(chan error, 1)
	go func() {
		// Its screen made first: a restored session's replay runs behind its
		// registration (Run), and a viewer is never sent anything from half of
		// it (nor from the ring before it is restored).
		if !a.waitReplayed(stop) {
			return
		}
		senderDone <- guardPanic("agent send loop", func() error { return a.runSender(conn, cursorCh, stop, local) })
	}()

	pingStop := make(chan struct{})
	var pingOnce sync.Once
	closePing := func() { pingOnce.Do(func() { close(pingStop) }) }
	if link != nil {
		go link.run(pingStop)
	} else {
		go a.runPing(conn, pingStop)
	}

	defer closeStop()
	defer closePing()

	select {
	case <-shellExit:
		// Say goodbye properly: the frame is what tells the relay, and through
		// it every viewer, that the agent is gone right now.
		closeRelayConn(conn, "session ended")
		return nil
	case <-a.hostEscape:
		// Host pressed Ctrl-]; close the live conn so the reader goroutine
		// returns immediately rather than blocking on its next read until the
		// read deadline fires.
		closeRelayConn(conn, "host stopped sharing")
		return nil
	case err := <-readerDone:
		return err
	case err := <-senderDone:
		return err
	}
}

func (a *Agent) authenticate(conn *websocket.Conn) error {
	// Always prove control with the high-entropy token. Only a legacy session
	// mid-migration also sends pin_hash (once) so the relay can match its old
	// credential before switching us to token-only.
	auth := protocol.Message{Type: protocol.TypeAuth, Token: a.token}
	if a.sendPinHash {
		auth.PinHash = a.pinHash
	}
	// Written without writeMu: nothing else writes to a socket before it is
	// authenticated, and a write stuck on the socket it replaces (a second
	// socket, relaylink.go) holds writeMu until that one is closed.
	data, err := json.Marshal(auth)
	if err != nil {
		return err
	}
	if err := a.writeRaw(conn, data); err != nil {
		return err
	}

	// The answer within a bound: a relay that took the socket and then
	// says nothing would otherwise hold this try for good.
	_ = conn.SetReadDeadline(time.Now().Add(relayHandshakeTimeout))
	_, raw, err := conn.ReadMessage()
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}

	var msg protocol.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		return fmt.Errorf("auth response: %w", err)
	}
	if msg.Type == protocol.TypeError {
		return relayError(msg.Error)
	}
	if msg.Type != protocol.TypeAuthOK {
		return fmt.Errorf("unexpected auth response: %s", msg.Type)
	}
	// Migration succeeded — the relay now holds our token. Stop sending pin_hash
	// so it stops crossing the wire on subsequent reconnects.
	a.sendPinHash = false
	// Where the relay serves this session, when it says: kept for the
	// session's record (reminal info).
	place := protocol.RelayPlace{}
	if p := msg.Relay.Clean(); p != nil {
		place = *p
	}
	a.metaMu.Lock()
	changed := a.relayPlace != place
	a.relayPlace = place
	a.metaMu.Unlock()
	if changed {
		// Into the record now: nothing else writes it until the session
		// next has something to note.
		a.recordActive(int(a.curViewers.Load()))
	}
	return nil
}

// handshakeMsg is what a viewer sends to get the session's key: answered
// whatever the screen is doing.
func handshakeMsg(t protocol.MessageType) bool {
	return t == protocol.TypePakeInit || t == protocol.TypeOwnerInit || t == protocol.TypeKexInit
}

// waitReplayed waits for a restored session's scrollback replay (Run) to be
// done; false if stop came first.
func (a *Agent) waitReplayed(stop <-chan struct{}) bool {
	if a.replayDone == nil {
		return true
	}
	select {
	case <-a.replayDone:
		return true
	case <-stop:
		return false
	}
}

// runReader processes messages from the relay: viewer input, resize, resume
// requests, and connection notifications.
func (a *Agent) runReader(conn *websocket.Conn, cursorCh chan uint64) error {
	link := a.relayLinkFor(conn)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(readDeadlineAgent))
		mt, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		if link != nil {
			link.heard(raw)
		}
		// Peers send JSON text; nothing else is a message.
		if mt != websocket.TextMessage || !exactTypeKey(raw) {
			continue
		}

		var msg protocol.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		bare := msg.Type != protocol.TypeSealed && protocol.ReadOnlyRequest(msg.Type) && msg.Data == ""
		msg, ok, legacyNow := a.admit(msg)
		if !ok {
			continue
		}
		// A restored session's replay still under way: a handshake is answered
		// now — it needs no screen, and a viewer waiting seconds for its key
		// gives up (an owner told it is not one) — and what needs the screen,
		// or comes after it, waits for the replay, in the order it came.
		if !handshakeMsg(msg.Type) && !a.waitReplayed(nil) {
			return nil
		}
		if legacyNow {
			// A viewer that predates sealed frames: from here everything is
			// written in both forms, and it is owed the screen it missed.
			select {
			case cursorCh <- 0:
			default:
			}
		}

		if !a.servesOnThisChannel(msg.Type) {
			// Wrong channel for this message — see servesOnThisChannel — or a
			// request this build has no handler for, which is worth saying
			// rather than leaving the caller to time out.
			a.refuseUnsupported(conn, msg)
			continue
		}
		if protocol.ReadOnlyRequest(msg.Type) {
			// Bare (no session key behind it): at bareReadPace.
			t, data := msg.Type, msg.Data
			if !bare || a.bare.take(t, func() { a.serveReadOnly(conn, t, "") }) {
				a.serveReadOnly(conn, t, data)
			}
			continue
		}
		switch msg.Type {
		case protocol.TypeDirRename:
			a.goGuarded("dir rename", func() { a.handleDirRename(conn, msg.Data) })
		case protocol.TypeDirRevokeSelf:
			a.goGuarded("dir revoke-self", func() { a.handleDirRevokeSelf(conn, msg.Data) })
		case protocol.TypeDirKill:
			a.goGuarded("dir kill", func() { a.handleDirKill(conn, msg.Data) })
		case protocol.TypeDirSleep:
			a.goGuarded("dir sleep", func() { a.handleDirSleep(conn, msg.Data) })
		case protocol.TypeDirFolders:
			a.goGuarded("dir folders", func() { a.handleDirFolders(conn, msg.Data) })
		case protocol.TypeDirIntegrate:
			a.goGuarded("dir integrate", func() { a.handleDirIntegrate(conn, msg.Data) })
		case protocol.TypeTermLink:
			// A viewer that handshook again goes on with its input count.
			a.linkTermInput(conn, msg.Stream, msg.Data)
		case protocol.TypeTermAck:
			// A viewer that takes acknowledgements of its input asks for
			// them; one timing a round trip says a nonce (answered at once).
			a.onTermAckRequest(conn, msg.Stream, msg.Data)
		case protocol.TypeData:
			// Numbered by its viewer: it is on the direct channel too, and
			// whichever copy comes first is typed (termchannel.go).
			if msg.Seq > 0 && msg.Stream != 0 {
				if err := a.typeTermInput(msg.Stream, msg.Seq, msg.Data, termAckPath{conn: conn}); err != nil {
					return err
				}
				continue
			}
			data, err := a.box.Decrypt(msg.Data)
			if err != nil {
				continue
			}
			a.noteInput(data)
			if _, err := a.typeIn(data); err != nil {
				return err
			}
		case protocol.TypeResize:
			plaintext, err := a.box.Decrypt(msg.Data)
			if err != nil {
				continue
			}
			var rs protocol.Message
			if json.Unmarshal(plaintext, &rs) != nil {
				continue
			}
			a.takeResize(msg.Stream, rs)
		case protocol.TypeResume:
			// FromSeq is the highest seq the viewer has received. We replay
			// everything with Seq > FromSeq, so the next seq to send is FromSeq+1.
			// If the viewer's seq is past anything we've ever emitted (most
			// commonly after a hot-restart, where this process started with a
			// zero seq counter while the viewer kept its tally from the
			// previous incarnation), reset to 0 so the viewer sees all our
			// new output instead of being silently filtered.
			cursor := msg.FromSeq + 1
			if cursor > a.buf.NextSeq() {
				cursor = 0
			}
			// A resume can only come from a live, authed viewer, so it also
			// reopens the sender gate after a reconnect: viewers that survived
			// our blip never re-auth (no TypeConnected fires for them), but
			// every one of them re-sends TypeResume when the relay announces
			// agent_online. Bump BEFORE pushing the cursor — runSender checks
			// the count as soon as the cursor lands, and seeing zero would make
			// it drop this viewer's only replay request on the floor. The next
			// TypeConnected/TypeClosed restores the exact count.
			a.viewerSizeMu.Lock()
			if a.viewerCount < 1 {
				a.viewerCount = 1
			}
			a.viewerSizeMu.Unlock()
			a.noteSnapshotJoiner(msg.Viewer, msg.Snap, msg.SnapAck, cursor)
			// The size it says, unsealed: never a resize of the PTY, only
			// whether its snapshot need wait for its sealed one.
			a.noteJoinerSize(msg.Viewer, msg.Cols, msg.Rows)
			pushCursor(cursorCh, cursor)
			// A viewer back: the open key ask, if any, again.
			go a.resendSecretAsk()
		case protocol.TypeSnapshotAck:
			plaintext, err := a.box.Decrypt(msg.Data)
			if err != nil {
				continue
			}
			var ack protocol.Message
			if json.Unmarshal(plaintext, &ack) != nil {
				continue
			}
			a.ackSnapshot(ack.Viewer, ack.Snap, ack.Seq)
		case protocol.TypePakeInit:
			// Inline, never on a goroutine of its own: the viewer sends its
			// resume right behind this, and counts on the answer — the key —
			// being written before the screen the resume asks for
			// (TestPakeInitIsAnsweredOnTheReader). An owner handshake below is
			// answered off the reader, and the viewer asks again for a screen
			// that came before its key.
			a.handlePakeInit(conn, msg.ExID, msg.Data, msg.FramesData, msg.Frames, msg.Src)
		case protocol.TypeKexInit:
			// Superseded by pake_init and no longer answered. A viewer that
			// only sends this needs updating to connect with a PIN.
		case protocol.TypeOwnerInit:
			// An enrolled device is connecting PIN-free. handleOwnerInit
			// verifies its owner signature, checks it's in owners.json, and
			// replies with a TypeOwnerResp carrying the machine signature +
			// wrapped session key — only if the device checks out.
			//
			// On its own goroutine, as TypeHostInfo above: it reads
			// owners.json and the machine key off disk, and the viewer only
			// waits a few seconds before deciding it isn't an owner at all.
			// Run inline, one slow handler ahead of it in the reader is
			// enough to make someone's own machine disown them.
			go a.handleOwnerInit(conn, msg)
		case protocol.TypeUpload:
			a.handleUpload(msg.Data)
		case protocol.TypeWindowNoteAct:
			a.handleNoteAct(msg)
		case protocol.TypeSpeechIn:
			// Voice: what a viewer said (typed in for it, as its keystrokes
			// would be), that it talked over the agent, or that it listens.
			a.handleSpeechIn(msg.Data)
		case protocol.TypeSecretAnswer:
			// request_secret: an owner's answer. Off the reader: it may
			// run the approved command for up to a minute.
			// Counted (secrets.work), so the session's end can wait for it.
			m := msg
			a.secrets.work.Add(1)
			go func() { defer a.secrets.work.Done(); a.handleSecretAnswer(m) }()
		case protocol.TypeSecretSeen:
			m := msg
			a.secrets.work.Add(1)
			go func() { defer a.secrets.work.Done(); a.handleSecretSeen(m) }()
		case protocol.TypeWindowCtl:
			d := msg.Data
			a.enqueueWinOp(func() { a.handleWindowCtl(d) })
		case protocol.TypeWindowInput:
			d := msg.Data
			a.enqueueWinOp(func() { a.handleWindowInput(d) })
		case protocol.TypeWindowAck:
			// Acks pace the frame streams (see streamWindow). Handle them
			// directly rather than via the serialized winOps queue so a pending
			// capture/input op can't delay the ack that unblocks the next frame.
			a.handleWindowAck(msg.Data)
		case protocol.TypeNewSession:
			go a.handleNewSession(conn, msg.Data)
		case protocol.TypeUpgrade:
			// Long-running and ends by re-execing this very process, so it
			// cannot run on the reader goroutine. The owner proof travels in
			// Data and is checked inside, before anything happens.
			go a.handleUpgrade(conn, msg.Data)
		case protocol.TypeSwitchChannel:
			// As an upgrade: long-running, ends in a re-exec, owner-proven inside.
			go a.handleSwitchChannel(conn, msg.Data)
		case protocol.TypeHelperInstall:
			// Waits on the person at the PC, so off the reader goroutine;
			// owner-proven inside, before anything runs.
			go a.handleHelperInstall(conn, msg.Data)
		case protocol.TypeAppOpen:
			d := msg.Data
			a.enqueueWinOp(func() { a.handleAppOpen(d) })
		case protocol.TypeWindowClose:
			d := msg.Data
			a.enqueueWinOp(func() { a.handleWindowClose(d) })
		case protocol.TypeWebRTCHello:
			// A viewer wants a peer-to-peer frame channel; reply with an offer.
			// Off the read loop: minting Cloudflare TURN creds is a network call
			// that must not stall terminal I/O.
			go a.handleWebRTCHello(conn, msg.Data, msg.Stream)
		case protocol.TypeWebRTCAnswer:
			a.handleWebRTCAnswer(msg.Data)
		case protocol.TypeWebRTCICE:
			a.handleWebRTCICE(msg.Data)
		case protocol.TypeConnected:
			if msg.Count > 0 {
				a.notify("  [%s] Viewer connected (%d active)\n",
					time.Now().Format("15:04:05"), msg.Count)
			} else {
				agentNotify("  [%s] Remote viewer connected\n",
					time.Now().Format("15:04:05"))
			}
			// A peer in its grace is still counted until its own viewer is
			// seen (peerViewerSeen): a viewer coming ends no one else's.
			a.updateActiveViewers(msg.Count + a.peersInGrace())
			a.syncViewerList(msg.Count, true)
			if msg.Count == 0 {
				a.forgetViewerCaps() // no watchers left; stale records must not outlive them
			}
			a.viewerSizeMu.Lock()
			a.viewerCount = msg.Count
			a.viewerSizeMu.Unlock()
			a.viewerJoined()
		case protocol.TypeClosed:
			// Why it went, on one line (the relay's code, reason and idle time,
			// and the page's reasons for that socket and for the one after
			// it): a silent socket on a phone's link told from a page closed
			// on purpose. In the session's events log (its only log; bounded),
			// never on the host's terminal.
			session.LogRestore(a.sessionID, "%s", viewerCloseLine(msg))
			// The count this close drops from, read first: the last viewer's
			// branch below forgets the sizes and the count with them
			// (resetViewerSize), and read after it, it was always 0, so the
			// only viewer leaving never gave its direct channel a grace.
			a.viewerSizeMu.Lock()
			closedFrom := a.viewerCount
			a.viewerSizeMu.Unlock()
			if msg.Count > 0 {
				agentNotify("  [%s] Viewer disconnected (%d still active)\n",
					time.Now().Format("15:04:05"), msg.Count)
			} else {
				a.notify("  [%s] Last viewer disconnected\n",
					time.Now().Format("15:04:05"))
				a.lastViewerLeft()
				// Reset the viewer-min so a fresh viewer joining
				// later can grow the PTY back to its size, instead
				// of staying pinned at whatever a long-gone phone
				// once asked for.
				a.resetViewerSize()
				a.applyEffectiveSize()
				// No one left to receive frames — stop all window streams so
				// we're not capturing the screen into the void, and release any
				// held mouse button / modifier so leaving the page can never
				// strand the host's desktop in a grab.
				//
				// Off the reader: closing a peer whose ICE never finished takes
				// pion about ten seconds, and this loop is what reads the next
				// viewer's handshake. Run inline, a device that came back within
				// those seconds — closing one tab, opening the session from the
				// map — had its owner handshake answered only once the teardown
				// returned, past the viewer's nine-second patience: "Couldn't
				// connect as an owner" for a device that owns the machine. The
				// peers are already out of the table under rtcMu, so a new
				// viewer's peers are untouched by the close in flight.
				// The window streams stop now. The peers each get their grace
				// below, as on any viewer leaving.
				go a.stopWindowStream("")
				// Must not be dropped: a drag that filled winOps and left a button
				// held is exactly when this fires, and a lost release strands the
				// host's desktop in a grab. Guaranteed-delivery, off the reader.
				go a.enqueueWinOpImportant(func() { a.releaseWindowInput() })
			}
			if msg.Count == 0 {
				a.forgetViewerCaps()
			}
			a.viewerSizeMu.Lock()
			prevCount := closedFrom
			a.viewerCount = msg.Count
			// Someone left and we cannot tell which id was theirs (the
			// relay only sends a count). Drop every stored wrap and
			// ask whoever is still here to re-publish, so a departed
			// phone's keyboard-open height cannot keep pinning the PTY.
			grace, rebroadcast := viewerCountDrop(prevCount, msg.Count)
			a.viewerSizeMu.Unlock()
			if rebroadcast || msg.Count == 0 {
				// Who is away is forgotten with the sizes, and reported
				// again with them.
				a.sight.clear()
			}
			if msg.Count == 0 {
				// No one is left to take the rest of a paced snapshot.
				a.dropSnapshotXfers()
			}
			if rebroadcast {
				sizeLog("viewer left, forget wraps  %s", a.sizeBook.dump())
				a.sizeBook.forgetWraps()
			}
			// A viewer's socket closed and the relay does not say whose: every
			// peer gets a grace (peersEnterGrace), and keeps its direct channel
			// only if its own viewer is seen again within it (its size, asked
			// for just below, or reported when it comes back). Meanwhile it
			// carries only the terminal: no frames, no desktop input.
			if grace {
				if n := a.peersEnterGrace(); n > 0 {
					agentNotify("  [%s] %d viewer direct channel(s) still open; closing in %ds unless that viewer comes back\n",
						time.Now().Format("15:04:05"), n, int(rtcViewerGrace/time.Second))
				}
			}
			a.updateActiveViewers(msg.Count + a.peersInGrace())
			a.syncViewerList(msg.Count, false)
			// Sentinel (cols=0, rows=0) means "tell me your size".
			if rebroadcast {
				a.broadcastSize(0, 0)
			}
		case protocol.TypeAgentOffline, protocol.TypeAgentOnline:
			// Informational only on the agent side.
		case protocol.TypeError:
			return relayError(msg.Error)
		case protocol.TypePing:
			_ = a.writeMsg(conn, protocol.Message{Type: protocol.TypePong})
		}
	}
}

// serveReadOnly answers a read-only request (protocol.ReadOnlyRequest): a
// list or a status sent back, nothing changed.
func (a *Agent) serveReadOnly(conn *websocket.Conn, t protocol.MessageType, data string) {
	switch t {
	case protocol.TypeDirQuery:
		// Own goroutine + panic guard: LocalDirectory can sample CPU (a
		// ~200ms `top`), which must not stall the reader carrying window
		// acks/keystrokes; writeMsg is mutex-guarded so the reply is safe.
		a.goGuarded("dir query", func() { a.handleDirQuery(conn, data) })
	case protocol.TypeWindowList:
		a.enqueueWinOp(func() { a.handleWindowList(conn) })
	case protocol.TypeHostInfo:
		// On its own goroutine: gathering stats can sample CPU (a ~200ms
		// `top` on macOS), which must not stall the reader that also carries
		// viewer keystrokes. writeMsg is mutex-guarded, so concurrent replies
		// are safe.
		go a.handleHostInfo(conn, data)
	case protocol.TypeChangelog:
		// Network round trip to the release API — its own goroutine so a
		// slow or rate-limited GitHub never stalls the reader carrying
		// viewer keystrokes.
		go a.handleChangelog(conn)
	case protocol.TypeAppList:
		a.enqueueWinOp(func() { a.handleAppList(conn) })
	}
}

// relayError is an error the relay sent, as the agent says it: plain text,
// since it is printed on the host's terminal and the relay is not trusted
// with that (no escape sequences, no line breaks, a bounded length).
func relayError(text string) error {
	return errors.New(plainText(text, 300))
}

// runSender waits for a resume from the viewer, then streams buffered output
// from that point. It keeps streaming new chunks as they're appended — but only
// while at least one viewer is attached; with none it parks until the next
// resume rather than pushing chunks the relay would forward to nobody.
// syncEnd ends a synchronized update (DEC mode 2026): a program's whole
// redraw, when it draws one as such (pi, Claude Code, codex).
var syncEnd = []byte("\x1b[?2026l")

// How long a joiner's snapshot waits for the redraw a resize of the PTY asks
// for: until the program has been quiet for resizeSettleQuiet since its
// output began (resizeSettleReact for it to begin), or has ended a
// synchronized update, and never past resizeSettleCap from the resize.
const (
	resizeSettleReact = 200 * time.Millisecond
	resizeSettleQuiet = 80 * time.Millisecond
	resizeSettleCap   = 300 * time.Millisecond
)

// joinSizeWait is how long a joiner's snapshot waits for that joiner's size.
const joinSizeWait = 300 * time.Millisecond

// awaitJoinerSizes waits, up to joinSizeWait, until every viewer owed a
// snapshot in parts has said its size. A page opening a session asks for its
// screen with the handshake and can say its size only once it has the key:
// the snapshot taken at once was at the size the PTY had (another viewer's,
// the host terminal's), then resized, then redrawn: two screens. A size that
// is never said (a view-only tab, one under the minimums) costs the wait once.
// A page that says its size on the resume as well, at the size the PTY
// already has, is not waited for (joinerSizesIn): no resize is coming.
func (a *Agent) awaitJoinerSizes(stop <-chan struct{}) {
	ids := a.snapshotJoinerIDs()
	if len(ids) == 0 || a.joinerSizesIn(ids) {
		return
	}
	deadline := time.NewTimer(joinSizeWait)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !a.joinerSizesIn(ids) {
		select {
		case <-stop:
			return
		case <-deadline.C:
			return
		case <-tick.C:
		}
	}
}

// settleAfterResize waits, before a joiner's snapshot is taken, for the
// program to redraw after a resize of the PTY under resizeSettleCap. A switch
// or an attach resizes the PTY to the viewer (its size comes before its
// resume), and the snapshot taken at once was the screen as it was at the
// old size: the viewer drew that, then the program's redraw on top of it,
// two screens for one switch. Taken once the redraw is in, the snapshot is
// the final screen. A program that does not redraw is waited for
// resizeSettleReact only. Only the sender waits (live output to other
// viewers, at most the cap): what is typed goes to the PTY from the reader,
// as ever.
func (a *Agent) settleAfterResize(stop <-chan struct{}, notify <-chan struct{}) {
	a.awaitJoinerSizes(stop)
	resized := a.ptyResizedAt.Load()
	if resized == 0 {
		return
	}
	left := time.Until(time.Unix(0, resized).Add(resizeSettleCap))
	if left <= 0 {
		return
	}
	capT := time.NewTimer(left)
	defer capT.Stop()
	for {
		if a.syncEndAt.Load() > resized {
			return
		}
		// Until its first output, the program is given resizeSettleReact to
		// start its redraw (one that renders a long history first says nothing
		// for a while); from then, resizeSettleQuiet of quiet ends it.
		quiet := time.Until(time.Unix(0, resized).Add(resizeSettleReact))
		if out := a.outputAt.Load(); out > resized {
			quiet = time.Until(time.Unix(0, out).Add(resizeSettleQuiet))
		}
		if quiet <= 0 {
			return
		}
		quietT := time.NewTimer(quiet)
		select {
		case <-stop:
			quietT.Stop()
			return
		case <-capT.C:
			quietT.Stop()
			return
		case <-quietT.C:
		case <-notify:
			quietT.Stop()
		}
	}
}

func (a *Agent) runSender(conn *websocket.Conn, cursorCh <-chan uint64, stop <-chan struct{}, local bool) error {
	notify := a.buf.Notify()
	acked := a.snapAcks()
	var cursor uint64
	sending := false

	for {
		if !sending {
			select {
			case <-stop:
				return nil
			case c := <-cursorCh:
				cursor = c
				sending = true
			case <-notify:
				// Parked, new output: a peer's grace may have begun after
				// it parked (the count drops before the grace starts), and
				// its channel is owed this output (below). Otherwise it stays
				// parked: going on without a resume, it sent from cursor 0
				// what no viewer asked for (a snapshot before a joiner was
				// noted, TestAPacedSnapshot...). Taking the notify here loses
				// nothing: it is one signal for any number of appends (a
				// channel of one, sent to without blocking, read only here),
				// and the resume that ends the park sends from its cursor on.
				if local || a.peersInGrace() == 0 {
					continue
				}
				sending = true
			}
		}

		// Every message the relay's Durable Object receives is a billable
		// request, and with no viewers it forwards terminal output to no one —
		// an unwatched `claude` session used to burn tens of thousands of DO
		// requests an hour this way. Park until the next TypeResume; scrollback
		// keeps accumulating, and a returning viewer catches up from its cursor
		// (or the snapshot below) exactly as on any reattach.
		// A local (same-machine) attach is its own audience — there's no relay
		// hop to gate on and no billable Durable Object request, so it streams
		// whether or not any RELAY viewer is watching. Only the relay path parks
		// on a zero viewer count.
		if !local && a.currentViewerCount() == 0 {
			// Unless a viewer's direct channel is in its grace: its viewer
			// may be there with its relay socket down (a phone), and the
			// channel is then all that carries its terminal
			// (sentTermOutput). The output goes on the channel only; the
			// relay, with no one to forward it to, gets nothing. Its viewer
			// back on the relay resumes from its own cursor as on any
			// reattach.
			if a.peersInGrace() > 0 {
				for _, e := range a.buf.From(cursor) {
					a.sendTerm(e.Seq, e.Data)
					cursor = e.Seq + 1
				}
				select {
				case <-stop:
					return nil
				case c := <-cursorCh:
					cursor = c
				case <-notify:
				case <-acked:
				case <-time.After(time.Second): // its grace over: park as below
				}
				continue
			}
			a.dropSnapshotXfers()
			sending = false
			continue
		}

		// Fresh attach (or a viewer that fell behind past what we still
		// buffer): instead of replaying the whole raw output history — which
		// the viewer's terminal re-executes mutation-by-mutation, the
		// "fast-forward replay" — send one snapshot that paints the current
		// screen + scrollback directly. Tagged with the latest seq so
		// up-to-date viewers drop it and only the new joiner applies it.
		if a.haveScreen() && a.snapshotOwed(cursor) {
			// Taken once the redraw the joiner's own resize asked for is in.
			a.settleAfterResize(stop, notify)
			// Joiners that asked for it get the whole history, compressed and
			// in parts addressed to them; anyone else owed a snapshot gets the
			// one plain frame as always (snapshot_parts.go).
			// Those that paint the screen first are sent it now, and their
			// history paced behind the live output below; the output goes on
			// from the older of the two snapshots (a viewer drops what its
			// own already shows).
			if joiners, paced := a.takeSnapshotJoiners(); len(joiners)+len(paced) > 0 {
				var from uint64
				if len(paced) > 0 {
					latest, err := a.startPacedSnapshot(conn, paced)
					if err != nil {
						return err
					}
					from = latest
				}
				if len(joiners) > 0 {
					latest, err := a.sendSnapshotParts(conn, joiners)
					if err != nil {
						return err
					}
					if from == 0 || (latest > 0 && latest < from) {
						from = latest
					}
				}
				if from > 0 {
					cursor = from + 1
				}
			} else if frame, latest := a.snapshotFrame(); frame != "" {
				if err := a.writeMsg(conn, protocol.Message{
					Type: protocol.TypeData,
					Data: frame,
					Seq:  latest,
				}); err != nil {
					return err
				}
				cursor = latest + 1
			}
		}

		entries := a.buf.From(cursor)
		for _, e := range entries {
			if err := a.writeMsg(conn, protocol.Message{
				Type: protocol.TypeData,
				Data: e.Data,
				Seq:  e.Seq,
			}); err != nil {
				return err
			}
			// And on the direct channel, where a viewer has one.
			a.sendTerm(e.Seq, e.Data)
			cursor = e.Seq + 1
		}

		// A part of each paced snapshot that may go, then round again for
		// whatever output came meanwhile: live output waits behind one part.
		more, err := a.pumpSnapshotParts(conn)
		if err != nil {
			return err
		}
		if more {
			select {
			case <-stop:
				return nil
			case c := <-cursorCh:
				cursor = c
			default:
			}
			continue
		}

		select {
		case <-stop:
			return nil
		case c := <-cursorCh:
			cursor = c
		case <-notify:
		case <-acked:
		}
	}
}

// kexBurst is how many PIN handshakes we answer back-to-back before the
// throttle bites — comfortably covers several viewers connecting at once plus
// a legit user fat-fingering the PIN a few times.
const kexBurst = 8

// kexRefill is how long it takes to earn back one kex token: the short-term
// pace, which keeps a burst of connects from being a burst of PIN attempts.
const kexRefill = 10 * time.Second

// kexLongBurst and kexLongRefill are the long-term allowance. Every PIN
// handshake we answer is one attempt at the PIN, and the short-term pace alone
// still allowed about 8,600 a day — close to one chance in a hundred, every
// day, against a six-digit PIN, on sessions that stay up for weeks. Real use
// is nowhere near this: thirty PIN connects in a row, then one every three
// minutes. Anything sustained beyond that is held to about 480 a day.
//
// It cannot be told apart from a person at handshake time, so it is a budget
// rather than a judgement. Owners connect without a PIN and never spend it.
const (
	kexLongBurst  = 30
	kexLongRefill = 3 * time.Minute
)

// allowKex reports whether we should answer another PIN handshake right now,
// taking one token from each allowance if so. A refused attempt is dropped
// silently (the viewer sees a handshake timeout and can retry later).
// Per-source pacing of the PIN-handshake allowance. A relay that tags each
// handshake with its source (Message.Src) lets the agent tell sources apart.
//
// A source is PROVEN once a sealed frame opens on a stream its handshake was
// issued: that needs the session key, so the PIN (or an owner key). Proven
// sources are remembered (kexProvenMax, least recently used dropped) until the
// agent process ends with its session key.
//
// With the machine-wide allowance comfortable, every source draws from it
// alone. Under pressure, with another source about:
//   - part of each bucket (kexReserve) is kept for proven sources: an unproven
//     one is refused once a bucket is down to that reserve;
//   - an unproven source has its own small share (kexSrcNewBurst, growing to
//     kexSrcBurst once proven) refilled at half the machine-wide rate, so one
//     source cannot take every token as it comes back.
//
// What stays true: a FIRST-time PIN user during a many-address attack can
// still be made to wait, because nothing tells them apart from the attack
// before they have proved the PIN once. Owner (PIN-free) devices are not
// affected; that is the answer for anyone who needs guaranteed access.
// Untagged handshakes have no share of their own and count as unproven.
const (
	kexSrcBurst    = 10
	kexSrcNewBurst = 4
	kexSrcRefill   = 2 * kexLongRefill
	kexSrcSources  = 1024
	kexProvenMax   = 64
	kexReserve     = 1.0 / 3
)

// The escalating backoff. A handshake from a source that has not proved the
// PIN is one guess, and those draw on an allowance of their own: kexLongBurst,
// back at one per kexBackoffMax. With it spent, each further one makes
// unproven sources wait before the next: kexBackoffFirst, then twice that, up
// to kexBackoffMax. Every kexBackoffMax of quiet after a wait ends takes one
// doubling back off; the allowance refills only once they are all gone. A
// handshake whose stream then proves the PIN (markProvenSource) was no guess,
// and gives its share back. So a guesser who never stops is held to about one
// a kexBackoffMax: some 24 a day, against the 480 the long-term allowance
// alone let through.
//
// It cannot tell a slow guesser from a person who has yet to prove the PIN, so
// a stranger who keeps guessing can make a FIRST-time PIN user wait up to
// kexBackoffMax. Sources that have proved the PIN, and owner (PIN-free)
// devices, are never held by it, and the session's terminal is told once each
// time it starts (kexBackoffNotice).
const (
	kexBackoffFirst = kexLongRefill
	kexBackoffMax   = time.Hour
)

const kexBackoffNotice = "  [%s] Someone is guessing this session's PIN: new PIN connections now wait (up to an hour). Devices that already connected, and owner devices, are not affected.\n"

// kexOwedMax is how many answered handshakes a proven source may have that
// have not proved the PIN, before it is no longer taken as proven. The relay
// tags each handshake with its source, so a relay guessing the PIN itself
// could tag its guesses with a source that proved it and skip the backoff;
// the same goes, more weakly, for a stranger behind a NAT shared with a
// proven phone. A real viewer's handshake proves the PIN a moment later
// (markProvenSource), paying its debt; a guess never does. So a borrowed
// source buys kexOwedMax guesses, then is unproven until a real viewer proves
// the PIN from it again, which pays back only one.
const kexOwedMax = 3

type kexBackoff struct {
	free  float64       // what is left of the allowance
	at    time.Time     // when free was last brought up to date; zero: never used
	level int           // doublings: 0 is no wait
	until time.Time     // unproven sources wait until then
	wait  time.Duration // the wait that ends at until
	told  bool          // the terminal has been told about this one
}

// update forgives one doubling per kexBackoffMax of quiet after the wait,
// then, with none left, refills the allowance for the time gone by.
func (b *kexBackoff) update(now time.Time) {
	if b.at.IsZero() {
		b.free, b.at = kexLongBurst, now
		return
	}
	if b.level > 0 && now.After(b.until) {
		if n := int(now.Sub(b.until) / kexBackoffMax); n > 0 {
			b.level = max(0, b.level-n)
			if b.level == 0 {
				b.wait, b.told = 0, false
			}
		}
	}
	if b.level == 0 {
		b.free = min(kexLongBurst, b.free+now.Sub(b.at).Seconds()/kexBackoffMax.Seconds())
	}
	b.at = now
}

// answered counts one answered unproven handshake; it reports whether this
// one started a wait the terminal has not been told about.
func (b *kexBackoff) answered(now time.Time) bool {
	b.update(now)
	if b.free >= 1 {
		b.free--
		return false
	}
	b.level++
	b.wait = kexBackoffFirst << min(b.level-1, 20)
	if b.wait > kexBackoffMax || b.wait <= 0 {
		b.wait = kexBackoffMax
	}
	b.until = now.Add(b.wait)
	tell := !b.told
	b.told = true
	return tell
}

// refund gives back the share of a handshake that turned out to be no guess.
func (b *kexBackoff) refund() {
	if !b.at.IsZero() && b.level == 0 {
		b.free = min(kexLongBurst, b.free+1)
	}
}

type kexSrcBucket struct {
	tokens float64
	at     time.Time
}

// noteSource remembers the two most recent distinct sources, so
// otherSourceSeen is a constant-time check. Callers hold kexMu.
func (a *Agent) noteSource(src string, now time.Time) {
	if src != a.kexLastSrc {
		a.kexPrevSrc, a.kexPrevAt = a.kexLastSrc, a.kexLastAt
		a.kexLastSrc = src
	}
	a.kexLastAt = now
}

// otherSourceSeen reports whether a source other than src asked within the
// share's refill window. Callers hold kexMu.
func (a *Agent) otherSourceSeen(src string, now time.Time) bool {
	const window = kexSrcBurst * kexSrcRefill
	if a.kexLastSrc != "" && a.kexLastSrc != src && now.Sub(a.kexLastAt) < window {
		return true
	}
	return a.kexPrevSrc != "" && a.kexPrevSrc != src && now.Sub(a.kexPrevAt) < window
}

// markProvenSource records that src proved the PIN, once per stream. The
// handshake that proved it was no guess: one from a proven source pays its
// debt (kexOwed), and any other, untagged ("") or not, gets its share of the
// backoff's allowance back.
func (a *Agent) markProvenSource(src string) {
	a.kexMu.Lock()
	defer a.kexMu.Unlock()
	if a.kexOwed[src] > 0 {
		a.kexOwed[src]-- // a proven source's handshake: it took nothing to give back
	} else {
		a.kexBackoff.refund()
	}
	if src == "" {
		return
	}
	if a.kexProven == nil {
		a.kexProven = map[string]time.Time{}
	}
	if _, ok := a.kexProven[src]; !ok && len(a.kexProven) >= kexProvenMax {
		var oldest string
		var at time.Time
		for k, t := range a.kexProven {
			if oldest == "" || t.Before(at) {
				oldest, at = k, t
			}
		}
		delete(a.kexProven, oldest)
		delete(a.kexOwed, oldest)
	}
	a.kexProven[src] = time.Now()
}

func (a *Agent) isProvenSource(src string) bool {
	_, ok := a.kexProven[src]
	return ok
}

// allowKex reports whether to answer another PIN handshake now.
func (a *Agent) allowKex(now time.Time) bool {
	ok, _ := a.allowKexFrom(now, "")
	return ok
}

// allowKexFrom takes one PIN-handshake token for src. When it cannot, retry
// is how long until one is likely to be there.
func (a *Agent) allowKexFrom(now time.Time, src string) (ok bool, retry time.Duration) {
	a.kexMu.Lock()
	ok, retry, tell := a.allowKexLocked(now, src)
	a.kexMu.Unlock()
	if tell {
		a.notify(kexBackoffNotice, now.Format("15:04:05"))
	}
	return ok, retry
}

// allowKexLocked is allowKexFrom with kexMu held; tell is whether to say the
// backoff has started.
func (a *Agent) allowKexLocked(now time.Time, src string) (ok bool, retry time.Duration, tell bool) {
	if a.kexLast.IsZero() {
		a.kexTokens = kexBurst
		a.kexLongTokens = kexLongBurst
	} else {
		elapsed := now.Sub(a.kexLast).Seconds()
		a.kexTokens = min(kexBurst, a.kexTokens+elapsed/kexRefill.Seconds())
		a.kexLongTokens = min(kexLongBurst, a.kexLongTokens+elapsed/kexLongRefill.Seconds())
	}
	a.kexLast = now

	proven := src != "" && a.isProvenSource(src)
	if proven && a.kexOwed[src] >= kexOwedMax {
		delete(a.kexProven, src)
		delete(a.kexOwed, src)
		proven = false
	}
	if !proven && now.Before(a.kexBackoff.until) {
		return false, a.kexBackoff.until.Sub(now), false
	}
	pressure := a.kexLongTokens < kexLongBurst/2
	var b *kexSrcBucket
	if src != "" {
		a.noteSource(src, now)
		if a.kexSrc == nil {
			a.kexSrc = map[string]*kexSrcBucket{}
		}
		share := float64(kexSrcNewBurst)
		if proven {
			share = kexSrcBurst
		}
		if b = a.kexSrc[src]; b == nil && len(a.kexSrc) < kexSrcSources {
			b = &kexSrcBucket{tokens: share, at: now}
			a.kexSrc[src] = b
		} else if b == nil {
			for k, o := range a.kexSrc {
				if now.Sub(o.at) >= kexSrcBurst*kexSrcRefill {
					delete(a.kexSrc, k)
				}
			}
		}
		if b != nil {
			b.tokens = min(share, b.tokens+now.Sub(b.at).Seconds()/kexSrcRefill.Seconds())
			b.at = now
			if pressure && b.tokens < 1 && a.otherSourceSeen(src, now) {
				return false, time.Duration((1 - b.tokens) * float64(kexSrcRefill)), false
			}
		}
	}
	// What an unproven source may draw down to; a proven one may use it all.
	floorShort, floorLong := 1.0, 1.0
	if !proven && pressure && a.otherSourceSeen(src, now) {
		floorShort += kexBurst * kexReserve
		floorLong += kexLongBurst * kexReserve
	}
	if a.kexTokens < floorShort || a.kexLongTokens < floorLong {
		wait := time.Duration((floorShort - a.kexTokens) * float64(kexRefill))
		if w := time.Duration((floorLong - a.kexLongTokens) * float64(kexLongRefill)); w > wait {
			wait = w
		}
		if wait < time.Second {
			wait = time.Second
		}
		return false, wait, false
	}
	a.kexTokens--
	a.kexLongTokens--
	if b != nil {
		b.tokens = max(0, b.tokens-1)
	}
	if proven {
		if a.kexOwed == nil {
			a.kexOwed = map[string]int{}
		}
		a.kexOwed[src]++
	} else {
		tell = a.kexBackoff.answered(now)
	}
	return true, 0, tell
}

// ownVerifyBurst is how many owner handshakes we will verify back-to-back.
// Wide on purpose: every viewer a device opens re-runs the handshake on each
// socket, and a phone that keeps losing its connection re-runs it on every
// reconnect. The old code spent the kex bucket here (8, one back per 10s),
// so a handful of reconnects locked a legitimate owner out for minutes and
// the viewer told them they did not own the machine.
const ownVerifyBurst = 32

// ownVerifyRefill is how long one owner-verify token takes to come back. Only
// unverifiable attempts ultimately spend one, so this paces a stranger's noise
// without ever pacing an owner.
const ownVerifyRefill = time.Second

// ownerBusyRetry is how long a TypeOwnerBusy asks a device to wait. Long
// enough that a retry arrives with a token waiting for it, short enough that
// a person reconnecting does not notice the pause.
const ownerBusyRetry = 1200 * time.Millisecond

// allowOwnerVerify reports whether we will verify another owner handshake now,
// taking a token if so. refundOwnerVerify puts it back once the proof checks
// out.
func (a *Agent) allowOwnerVerify(now time.Time) bool {
	a.ownMu.Lock()
	defer a.ownMu.Unlock()
	if a.ownLast.IsZero() {
		a.ownTokens = ownVerifyBurst
	} else {
		a.ownTokens += now.Sub(a.ownLast).Seconds() / ownVerifyRefill.Seconds()
		if a.ownTokens > ownVerifyBurst {
			a.ownTokens = ownVerifyBurst
		}
	}
	a.ownLast = now
	if a.ownTokens < 1 {
		return false
	}
	a.ownTokens--
	return true
}

func (a *Agent) refundOwnerVerify() {
	a.ownMu.Lock()
	defer a.ownMu.Unlock()
	if a.ownTokens < ownVerifyBurst {
		a.ownTokens++
	}
}

// pakeChannel separates the session handshake from every other use of CPace,
// so a session PIN and a copy/paste code can never be confused for each other.
const pakeChannel = "reminal-session-v3"

// pakeSID binds a handshake to this session and to this exchange, so an element
// from one handshake is no use in any other.
func pakeSID(sessionID string, exID []byte, frames bool) []byte {
	if frames {
		// The sealed-frames offer, bound into the key itself — first, so no
		// ex_id a relay makes up can turn the sid as before into this one
		// (a session id is never the label).
		return append([]byte(crypto.FramesLabel+"|"+sessionID+"|"), exID...)
	}
	return append([]byte(sessionID+"|"), exID...)
}

// handlePakeInit answers a viewer's PIN handshake with our CPace element and the
// session key, wrapped under the key we both derive. Past its allowance it
// answers pake_busy; on any other failure it is silent and the viewer times
// out.
func (a *Agent) handlePakeInit(conn *websocket.Conn, exIDHex, dataB64, framesB64 string, frames int, src string) {
	if ok, retry := a.allowKexFrom(time.Now(), src); !ok {
		// Say so, so the viewer waits and tries again instead of timing out.
		_ = a.writeMsg(conn, protocol.Message{Type: protocol.TypePakeBusy, ExID: exIDHex, RetryMS: int(retry / time.Millisecond)})
		return
	}
	exID, err := crypto.ParseExID(exIDHex)
	if err != nil {
		return
	}
	// The sealed-frames offer bound into the key (FramesData, the element
	// made with the sid that names it) is the one answered when it comes and
	// this agent seals: the answer to it is then as authenticated as the key.
	// Without it, the element as before — a viewer that does not bind its
	// offer, or predates sealed frames — answered as it always was.
	bound := frames > 0 && framesB64 != "" && a.frameKeys() != nil
	elemB64 := dataB64
	if bound {
		elemB64 = framesB64
	}
	viewerElem, err := base64.StdEncoding.DecodeString(elemB64)
	if err != nil || len(viewerElem) != crypto.CPaceElementBytes {
		return
	}
	st, mine, err := crypto.NewCPace([]byte(a.pin), []byte(pakeChannel), pakeSID(a.sessionID, exID, bound), false)
	if err != nil {
		return
	}
	key, err := st.Finish(viewerElem)
	if err != nil {
		return
	}
	// A revoke due: never the key from before it (rekeyself.go). The viewer
	// tries again and reaches the restarted session.
	if a.keyWithheld() {
		return
	}
	wrapped, err := crypto.WrapSessionKey(key, exID, a.sessionKey)
	if err != nil {
		return
	}
	// Before the answer: an older viewer's resume can follow it at once.
	a.handshakeWithout(frames)
	resp := protocol.Message{
		Type: protocol.TypePakeResp,
		ExID: exIDHex,
		Data: base64.StdEncoding.EncodeToString(mine),
		Wrap: base64.StdEncoding.EncodeToString(wrapped),
		Seal: a.sealInfoFor(frames, key, exID, src),
	}
	if bound {
		resp.Frames = 1 // which element was answered; the key says it anyway
	}
	_ = a.writeMsg(conn, resp)
	go a.resendSecretAsk()
}

// ownerEphWindow is how long an answered owner handshake's viewer ephemeral
// is remembered, and ownerEphMax how many at most (the oldest go first): a
// replay later than that, or past that many, costs its token like any other
// unproven attempt. An hour: a captured own_init replays at most that often.
const (
	ownerEphWindow = time.Hour
	ownerEphMax    = 4096
)

// ownerEphFresh records eph as answered now, reporting false when it was
// answered within ownerEphWindow: a replayed own_init.
func (a *Agent) ownerEphFresh(eph []byte) bool {
	now := time.Now()
	if a.ownClock != nil {
		now = a.ownClock()
	}
	a.ownMu.Lock()
	defer a.ownMu.Unlock()
	if a.ownSeen == nil {
		a.ownSeen = map[string]time.Time{}
	}
	k := string(eph)
	if t, ok := a.ownSeen[k]; ok && now.Sub(t) < ownerEphWindow {
		return false
	}
	oldest, at := "", now
	for kk, t := range a.ownSeen {
		if now.Sub(t) >= ownerEphWindow {
			delete(a.ownSeen, kk)
		} else if t.Before(at) {
			oldest, at = kk, t
		}
	}
	if len(a.ownSeen) >= ownerEphMax && oldest != "" {
		delete(a.ownSeen, oldest)
	}
	a.ownSeen[k] = now
	return true
}

// handleOwnerInit completes one PIN-free (owner) handshake for an enrolled
// device. Like handlePakeInit it's silent on every failure — a device that isn't
// enrolled, or a forged signature, simply gets no reply and times out. The
// session key is wrapped and sent ONLY after the device signature verifies and
// the device is confirmed in owners.json.
func (a *Agent) handleOwnerInit(conn *websocket.Conn, msg protocol.Message) {
	// The machine channel is answered for every enrolled device at once — a
	// phone, a laptop and a CLI all opening their Machines lists in the same
	// second — so it takes the directory's burst, not a session's.
	// Decoding is cheap, so it happens before we spend anything: garbage
	// costs a stranger an allowance they could otherwise drain for free.
	exID, err := crypto.ParseExID(msg.ExID)
	if err != nil {
		return
	}
	viewerEph, err := base64.StdEncoding.DecodeString(msg.Data)
	if err != nil || len(viewerEph) != crypto.PubKeyBytes {
		return
	}
	devicePub, err := base64.StdEncoding.DecodeString(msg.DevicePub)
	if err != nil || len(devicePub) != ed25519.PublicKeySize {
		return
	}
	deviceSig, err := base64.StdEncoding.DecodeString(msg.DeviceSig)
	if err != nil {
		return
	}
	// Verifying costs us, so it takes a token — and being over the allowance
	// is said out loud. A device that hears nothing at all is one we refused;
	// a device that hears "busy" knows to come back, which is what an owner
	// needs and what a stranger would learn by waiting anyway.
	if ok, wait := a.takeOwnerHandshake(); !ok {
		_ = a.writeMsg(conn, protocol.Message{
			Type:    protocol.TypeOwnerBusy,
			ExID:    msg.ExID,
			RetryMS: max(1, int(wait/time.Millisecond)),
		})
		return
	}
	// 1. Prove the sender controls this device key for THIS exchange. The
	//    sealed-frames offer signed in (FramesSig, over the transcript that
	//    names it) is the one taken when it comes and this agent seals; the
	//    answer to it is then signed with the rest. Without it, the transcript
	//    as before — a device that does not bind its offer, or predates it.
	bound := msg.Frames > 0 && msg.FramesSig != "" && a.frameKeys() != nil
	if bound {
		if deviceSig, err = base64.StdEncoding.DecodeString(msg.FramesSig); err != nil {
			return
		}
	}
	if !crypto.VerifyOwner(devicePub, crypto.OwnerClientTranscriptFor(a.sessionID, viewerEph, devicePub, bound), deviceSig) {
		return
	}
	// 2. And that the device is enrolled as an owner of this machine.
	if ok, err := IsOwner(devicePub); err != nil || !ok {
		return
	}
	// A proof seen before is a replay — it verifies, but its ephemeral's key
	// is not the replayer's to use: answered not, and its token kept.
	if !a.ownerEphFresh(viewerEph) {
		return
	}
	// The proof held: this is an owner, not load. Give the token back so an
	// owner's own reconnections can never throttle them out of their machine.
	a.refundOwnerHandshake()
	// 3. Complete the ECDH.
	peerKey, err := crypto.PeerPublicKey(viewerEph)
	if err != nil {
		return
	}
	eph, err := crypto.NewEphemeralKey()
	if err != nil {
		return
	}
	shared, err := eph.ECDH(peerKey)
	if err != nil {
		return
	}
	agentEph := eph.PublicKey().Bytes()
	// 4. Sign the server transcript with the machine identity key so the device
	//    can confirm it's the real host (verified against its pinned copy).
	machineKey, err := loadOrCreateMachineKey()
	if err != nil {
		return
	}
	machinePub := machineKey.Public().(ed25519.PublicKey)
	//    Offered sealed frames, the answer to that is signed with it.
	seal := a.sealInfoFor(msg.Frames, shared, exID, msg.Src)
	machineSig := crypto.SignOwner(machineKey, crypto.OwnerServerTranscriptFor(a.sessionID, viewerEph, agentEph, devicePub, machinePub, bound, seal))
	// 5. Deliver the session key (same one every viewer shares), unless a
	//    revoke is due: never the key from before it (rekeyself.go). The
	//    device tries again and reaches the restarted session.
	if a.keyWithheld() {
		return
	}
	wrapped, err := crypto.WrapSessionKey(shared, exID, a.sessionKey)
	if err != nil {
		return
	}
	a.handshakeWithout(msg.Frames)
	_ = a.writeMsg(conn, protocol.Message{
		Type:       protocol.TypeOwnerResp,
		ExID:       msg.ExID,
		Data:       base64.StdEncoding.EncodeToString(agentEph),
		MachinePub: base64.StdEncoding.EncodeToString(machinePub),
		MachineSig: base64.StdEncoding.EncodeToString(machineSig),
		Wrap:       base64.StdEncoding.EncodeToString(wrapped),
		Seal:       seal,
		Frames:     map[bool]int{true: 1}[bound], // which transcript was signed
	})
	a.resendSecretAsk() // an owner just joined: the open key ask, if any
}

func (a *Agent) writeMsg(conn *websocket.Conn, msg protocol.Message) error {
	// No live connection (an async reply after a drop, or a test with no
	// socket): there is nowhere to write to. Same rule as sendWindowMsg.
	if conn == nil {
		return errors.New("no connection")
	}
	if protocol.Sealable(msg.Type) {
		if k := a.frameKeys(); k != nil {
			return a.writeSessionMsg(conn, k, msg)
		}
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	return a.writeRaw(conn, data)
}

// exactTypeKey reports whether a message names its type only as "type".
// encoding/json matches field names without regard to case, so a key such as
// "TYPE" would otherwise be read as the type too; the relays count messages by
// the exact key, and the agent reads them the same way.
func exactTypeKey(raw []byte) bool {
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil {
		return false
	}
	for k := range keys {
		if k != "type" && strings.EqualFold(k, "type") {
			return false
		}
	}
	return true
}

// writeRaw writes one encoded message. Callers hold writeMu.
func (a *Agent) writeRaw(conn *websocket.Conn, data []byte) error {
	t0 := time.Now()
	_ = conn.SetWriteDeadline(t0.Add(wsWriteWait))
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		return err
	}
	if l := a.relayLinkFor(conn); l != nil {
		l.wrote(data, time.Since(t0))
	}
	return nil
}

func (a *Agent) runPing(conn *websocket.Conn, stop <-chan struct{}) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if err := a.writeMsg(conn, protocol.Message{Type: protocol.TypePing}); err != nil {
				return
			}
		}
	}
}

// pushCursor non-blockingly delivers the latest from_seq to the sender,
// replacing any older queued value so the sender always reacts to the newest
// resume request.
func pushCursor(ch chan uint64, seq uint64) {
	for {
		select {
		case ch <- seq:
			return
		default:
			// Drain the oldest entry to make room, then try again.
			select {
			case <-ch:
			default:
				return
			}
		}
	}
}

func encryptResize(box *crypto.Box, cols, rows uint16, viewer string) (string, error) {
	payload, err := json.Marshal(protocol.Message{Cols: cols, Rows: rows, Viewer: viewer})
	if err != nil {
		return "", err
	}
	return box.Encrypt(payload)
}
