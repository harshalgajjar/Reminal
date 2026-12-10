package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reminal/internal/session"
)

func TestClassifyAttn(t *testing.T) {
	tests := []struct {
		name        string
		agentActive bool
		tail        string
		settledMs   int64
		want        string
	}{
		{"no foreground program is no badge", false, "harshal@box %", 5000, ""},
		{"active + churning is working", true, "Thinking… (12s · esc to interrupt)", 200, "working"},
		{"active + settled on approval is input", true, "Do you want to proceed?\n❯ 1. Yes\n  2. No", 3000, "input"},
		{"active + settled y/n is input", true, "Run this command? (y/n)", 2500, "input"},
		{"active + settled no prompt is done", true, "> \n? for shortcuts", 4000, "done"},
		{"active + settled yes/no is input", true, "Apply edit to main.go? (yes/no)", 2000, "input"},
		{"working overrides prompt text while churning", true, "Do you want to proceed?", 300, "working"},
		// Claude Code's AskUserQuestion chooser — a settled option list is a
		// prompt even though Claude fired Stop (→ done) to yield for it.
		{"AskUserQuestion chooser is input", true, "❯ 1. Build the detector\n  2. Verify only\nEnter to select · ↑/↓ to navigate · Esc to cancel", 3000, "input"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyAttn(tt.agentActive, tt.tail, tt.settledMs); got != tt.want {
				t.Errorf("classifyAttn() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAttentionProbeTail(t *testing.T) {
	tests := []struct {
		name   string
		render string
		n      int
		want   string
	}{
		{
			name:   "drops trailing blank viewport rows and right-trims",
			render: "one   \ntwo\n\n\n",
			n:      5,
			want:   "one\ntwo",
		},
		{
			name:   "keeps only the last n content rows",
			render: "a\nb\nc\nd\n",
			n:      2,
			want:   "c\nd",
		},
		{
			name:   "blank lines between content are preserved",
			render: "prompt>\n\ntyping\n",
			n:      5,
			want:   "prompt>\n\ntyping",
		},
		{
			name:   "all blank yields empty",
			render: "\n\n\n",
			n:      3,
			want:   "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := attentionProbeTail(tt.render, tt.n); got != tt.want {
				t.Errorf("attentionProbeTail() = %q, want %q", got, tt.want)
			}
		})
	}
}

// A harness with no lifecycle hooks gives us nothing but the screen, so every
// shape of approval prompt it can show has to be recognised here. These are
// transcribed from real sessions; a stuck session that reads as "done" is one
// nobody comes to help.
func TestPromptCuesCoverEachHarness(t *testing.T) {
	cursorApproval := `$  ls -la /home/parallels/work/ && echo "no backend dir" in .

Run this command?
Not in allowlist: echo
→ Run (once) (y)
  Add Shell(echo) to allowlist? (tab)
  Run Everything (shift+tab)
  Skip & tell the agent what to do instead (esc or n)`

	claudeApproval := `Do you want to proceed?
❯ 1. Yes
  2. No, and tell Claude what to do differently (esc)`

	for name, tail := range map[string]string{
		"cursor-agent approval": cursorApproval,
		"claude approval":       claudeApproval,
	} {
		if !attnLooksLikePrompt(tail) {
			t.Errorf("%s was not recognised as a prompt — a session stuck on it reads as done", name)
		}
		if got := classifyAttn(true, tail, attnSettleMs+1); got != "input" {
			t.Errorf("%s classified as %q, want input", name, got)
		}
	}

	// The working spinner must NOT read as a prompt, or every busy agent would
	// look like it needs you.
	working := `· Booping… (2s · esc to interrupt)`
	if attnLooksLikePrompt(working) {
		t.Error("the working spinner was read as a prompt")
	}
	// Ordinary output that merely mentions running something is not a prompt.
	if attnLooksLikePrompt("I will run this command in a moment and report back") {
		t.Error("prose about running a command was read as a prompt")
	}
}

// Prose ABOUT approvals is not a request for one. Agents talk about approving,
// confirming and permissions constantly, and each false positive made a
// finished session read as "needs you".
func TestProseAboutApprovalIsNotAPrompt(t *testing.T) {
	prose := []string{
		"Acknowledged — no action needed, this just confirms frontend has everything they need.",
		"Approve only what the task you delegated plainly requires; anything destructive, escalate.",
		"I approved the read-only lookup; frontend should continue on its own now.",
		"It asked for permission earlier and lead granted it.",
		"I noted that only you can approve it, so I will wait for your go-ahead.",
		"The request was interrupted, so I retried it and it went through.",
		"I closed the other session and started a new conversation for this.",
		"Backend is built and both obligations are closed.",
	}
	for _, line := range prose {
		if attnLooksLikePrompt(line) {
			t.Errorf("prose read as a prompt: %q", line)
		}
	}
	// The real things must still register.
	for _, p := range []string{
		"Claude needs your permission to use Bash",
		"Do you want to proceed?\n❯ 1. Yes",
		"Run this command?\n→ Run (once) (y)",
		"Confirm? (y/n)",
		"This project's command check wanted to change this command, which it may not do for a cloud session. Approve the command as written?",
		"A link may open an app in the browser that can reach your computer's files or network, so only you can approve it.",
		"Request interrupted. Press R to retry.",
		"Cannot resume this conversation with provider 'openai': the background server is using 'azure'. Close the other session and retry, or start a new conversation.",
	} {
		if !attnLooksLikePrompt(p) {
			t.Errorf("a real prompt was not recognised: %q", p)
		}
	}
}

// cursor-agent's yolo mode prints "Run Everything" in its footer on every
// screen; that is a mode label, not a question.
func TestYoloFooterIsNotAPrompt(t *testing.T) {
	if attnLooksLikePrompt("  Auto                    Run Everything\n  ~/work/frontend") {
		t.Fatal("the mode label read as a prompt")
	}
	if !attnLooksLikePrompt("Run this command?\n→ Run (once)  (y)") {
		t.Fatal("the real approval prompt must still be recognised")
	}
}

// The kernel's name for a process is often not the program: Node renames its
// main thread, so cursor-agent is "MainThread", and the command line is what
// says which agent it is.
func TestProgramFromArgsFindsTheAgentBehindTheName(t *testing.T) {
	cases := []struct {
		args []string
		comm string
		want string
	}{
		{[]string{"/home/u/.local/bin/cursor-agent", "--use-system-ca", "/home/u/.local/share/cursor-agent/versions/1/index.js", "-f"}, "MainThread", "cursor-agent"},
		{[]string{"node", "/usr/lib/node_modules/@google/gemini/bin/gemini.js"}, "node", "gemini"},
		{[]string{"python3", "ingest.py"}, "python3", ""},
		{[]string{"/opt/tool/bin/thing", "serve"}, "MainThread", "thing"},
		// pi renames itself, so it is argv[0] when it is really pi. Everywhere
		// else, two letters is a filename: a session running one of these is not
		// an agent session and must not be read or listed as one.
		{[]string{"pi"}, "pi", "pi"},
		{[]string{"python3", "pi.py"}, "python3", ""},
		{[]string{"vim", "pi.txt"}, "vim", ""},
		{[]string{"python3", "-m", "pi"}, "python3", ""},
		{[]string{"node", "/home/u/src/pi/server.js"}, "node", ""},
		{[]string{"ls", "pi"}, "ls", ""},
	}
	for _, c := range cases {
		if got := programFromArgs(c.args, c.comm); got != c.want {
			t.Errorf("programFromArgs(%v, %q) = %q, want %q", c.args, c.comm, got, c.want)
		}
	}
}

// Every agent `reminal integrate` sets up has to be one reminal can recognise
// on sight. Being on this list is what makes reminal read the session's screen
// instead of the stream it was painted with (programScreenText), and an agent
// that draws on the main screen — pi's default, and no alternate screen to give
// it away — reads as a plain terminal until it is named here. That failure is
// quiet: `read_transcript` still answers, just with cursor-move debris instead
// of what is on the screen.
func TestEveryIntegratedAgentIsRecognisedOnSight(t *testing.T) {
	// The binaries cmd/reminal/integrate.go looks for.
	for _, bin := range []string{"claude", "codex", "agy", "opencode", "cursor-agent", "gemini", "qwen", "amp", "pi"} {
		if !isAgentProgram(bin) {
			t.Errorf("%s is integrated but not a known agent program: its screen will not be read", bin)
		}
	}
}

// Claude Code draws the spaces between words as cursor moves, so its dialogs
// render with none; they are prompts all the same.
func TestPromptWithoutSpacesIsAPrompt(t *testing.T) {
	trust := "ClaudeCode'llbeabletoread,edit,andexecutefileshere.\nSecurityguide\n" +
		"❯No,exit\nYes,Itrustthisfolder\nEntertoconfirm·Esctocancel"
	if !attnLooksLikePrompt(trust) {
		t.Fatal("Claude Code's trust dialog, drawn without spaces, was not seen as a prompt")
	}
	styled := "   Yes, I trust this folder\n\n \x1b[38;5;246mEnter\x1b[m \x1b[38;5;246mto\x1b[m \x1b[38;5;246mconfirm\x1b[m " +
		"\x1b[38;5;246m·\x1b[m \x1b[38;5;246mEsc\x1b[m \x1b[38;5;246mto\x1b[m \x1b[38;5;246mcancel\x1b[m"
	if !attnLooksLikePrompt(styled) {
		t.Fatal("Claude Code's trust dialog, as rendered with its styling, was not seen as a prompt")
	}
	if attnLooksLikePrompt("Donethechangesareinandthetestspass.\n❯\n────\n⏵⏵bypasspermissionson") {
		t.Fatal("a finished turn drawn without spaces read as a prompt")
	}
}

func TestResolveAttn(t *testing.T) {
	now := time.Now()
	hook := func(state string, agoSec int) *session.HookState {
		return &session.HookState{State: state, TS: now.Add(-time.Duration(agoSec) * time.Second)}
	}
	cases := []struct {
		name       string
		screen     string
		hs         *session.HookState
		lastOutput time.Time
		want       string
	}{
		// No hook at all: the screen is the only word.
		{"no hook falls back to screen", "working", nil, now, "working"},
		{"no hook, bare shell", "", nil, now, ""},

		// A fresh hook is authoritative.
		{"fresh working hook", "done", hook("working", 1), now, "working"},
		{"fresh input hook is honoured", "done", hook("input", 1), now.Add(-30 * time.Second), "input"},

		// THE BUG: answering an in-chat question resumes the turn with no hook
		// event, so "input" goes stale while the agent works. Output long after
		// the hook disproves the "stopped" claim.
		{"stale input + output after = resumed (screen knows)", "working", hook("input", 300), now, "working"},
		{"stale input + output after, screen blind (Windows)", "", hook("input", 300), now, "working"},
		{"stale done + output after = resumed", "working", hook("done", 300), now, "working"},

		// A genuinely waiting agent emits nothing, so lastActivity stays behind
		// the hook and "needs you" must survive — however long you take.
		{"waiting agent keeps needs-you (no output since)", "done", hook("input", 600), now.Add(-601 * time.Second), "input"},
		{"idle done stays done", "done", hook("done", 600), now.Add(-601 * time.Second), "done"},

		// Output inside the grace is the prompt being painted, not a resume.
		{"output within grace is not a resume", "done", hook("input", 2), now.Add(-1 * time.Second), "input"},

		// A visible prompt still corrects a "done" hook (the question case).
		{"screen prompt beats done hook", "input", hook("done", 1), now.Add(-30 * time.Second), "input"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _ := resolveAttn(c.screen, c.hs, c.lastOutput, time.Time{}, 0, c.screen == "input", false, false, false, false, false)
			if got != c.want {
				t.Errorf("resolveAttn(screen=%q, false, false) = %q, want %q", c.screen, got, c.want)
			}
		})
	}
}

// The three ways a hook is not to be believed, each seen on a real session:
// written by a harness that has since exited, "working" over a screen that has
// not moved for a minute and a half, and "done" under a chooser drawn at the
// bottom of the screen.
func TestResolveAttnDisbelievesAHookWhenTheScreenKnowsBetter(t *testing.T) {
	now := time.Now()
	hook := func(state string, ago time.Duration) *session.HookState {
		return &session.HookState{State: state, TS: now.Add(-ago)}
	}
	cases := []struct {
		name   string
		screen string
		hs     *session.HookState
		fgAt   time.Time
		idleMs int64
		prompt bool
		want   string
	}{
		// A "working" left by a turn that died; python3 started after it.
		{"hook older than the foreground is ignored", "done", hook("working", 40*time.Second), now.Add(-12 * time.Second), 0, false, "done"},
		{"hook newer than the foreground is believed", "done", hook("working", 0), now.Add(-12 * time.Second), 0, false, "working"},
		// A working harness animates; this one has not drawn anything.
		{"silent working falls back to the screen", "done", hook("working", 0), time.Time{}, hookWorkingSilentMs + 1, false, "done"},
		{"a working harness that just drew is believed", "done", hook("working", 0), time.Time{}, 1000, false, "working"},
		// Claude Code fires Stop when it yields for a question.
		{"a chooser at the bottom beats done", "input", hook("done", time.Second), time.Time{}, 0, true, "input"},
		{"a question only in the transcript above does not", "input", hook("done", time.Second), time.Time{}, 0, false, "done"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _ := resolveAttn(c.screen, c.hs, now.Add(-30*time.Second), c.fgAt, c.idleMs, c.prompt, false, false, false, false, false)
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// The screen is read as TEXT. A harness that colours its dialog, or draws the
// spaces between words as cursor moves, is still asking you something — and a
// session sitting on a question that reads as "done" is the whole problem the
// needs-you state exists to solve.
func TestPromptsAreSeenThroughStylingAndSpacing(t *testing.T) {
	styled := "   Yes, I trust this folder\n\n \x1b[38;5;246mEnter\x1b[m \x1b[38;5;246mto\x1b[m " +
		"\x1b[38;5;246mconfirm\x1b[m \x1b[38;5;246m·\x1b[m \x1b[38;5;246mEsc\x1b[m \x1b[38;5;246mto\x1b[m \x1b[38;5;246mcancel\x1b[m"
	if !attnLooksLikePrompt(styled) {
		t.Error("a dialog drawn in colour was not seen as a prompt")
	}
	spaceless := "ClaudeCode'llbeabletoread,edit,andexecutefileshere.\n❯No,exit\nYes,Itrustthisfolder\nEntertoconfirm·Esctocancel"
	if !attnLooksLikePrompt(spaceless) {
		t.Error("a dialog drawn without spaces was not seen as a prompt")
	}
	// cursor-agent has no lifecycle hooks, so its approval is only ever seen
	// on the screen.
	cursorApproval := "Run this command?\nNot in allowlist: echo\n→ Run (once) (y)\n  Skip & tell the agent what to do instead (esc or n)"
	if !attnLooksLikePrompt(cursorApproval) {
		t.Error("cursor-agent's approval was not seen as a prompt")
	}
	if got := classifyAttn(true, cursorApproval, attnSettleMs+1); got != "input" {
		t.Errorf("cursor-agent's approval classified as %q, want input", got)
	}
	for _, notAPrompt := range []string{
		"· Booping… (2s · esc to interrupt)",
		"I will run this command in a moment and report back",
		"this just confirms the build is green; no approval needed",
		"Donethechangesareinandthetestspass.\n❯\n────\n⏵⏵bypasspermissionson",
	} {
		if attnLooksLikePrompt(notAPrompt) {
			t.Errorf("read as a prompt: %q", notAPrompt)
		}
	}
}

// Claude Code's footer says "esc to interrupt" only while a turn is running.
// Its Stop hook can fire the moment its words end, before a tool it called
// has finished, and a quiet tool call draws nothing for the screen to go on:
// a message typed into that session then cut the tool call short.
func TestBusyFooterKeepsATurnWorking(t *testing.T) {
	running := "  ⎿  Running… (1m 48s · timeout 5m)\n✶ Drizzling… (1m 50s · ↓ 131 tokens)\n❯ \n" +
		"  ⏵⏵ bypass permissions on (shift+tab to cycle) · esc to interrupt · ← for ag…"
	resting := "✻ Worked for 2m 32s · done 3:44 PM\n❯ \n  ⏵⏵ bypass permissions on (shift+tab to cycle) · ← for agents"
	styled := "\x1b[2m⏵⏵ bypass permissions on\x1b[m · \x1b[2mesc\x1b[m \x1b[2mto\x1b[m \x1b[2minterrupt\x1b[m"
	spaceless := "⏵⏵bypasspermissionson(shift+tabtocycle)·esctointerrupt·←foragents"
	for name, tail := range map[string]string{"running": running, "styled": styled, "spaceless": spaceless} {
		if !attnLooksBusy(tail) {
			t.Errorf("%s: the footer was not read as busy", name)
		}
	}
	if attnLooksBusy(resting) {
		t.Error("the resting footer was read as busy")
	}
	// The trust dialog says how to cancel, not how to interrupt: a question.
	if attnLooksBusy("❯No,exit\nYes,Itrustthisfolder\nEntertoconfirm·Esctocancel") {
		t.Error("the trust dialog was read as busy")
	}
	now := time.Now()
	hook := &session.HookState{State: "done", TS: now.Add(-time.Second)}
	if got, src := resolveAttn("done", hook, now.Add(-2*time.Second), time.Time{}, 0, false, true, false, false, false, false); got != "working" || src != "screen(busy)" {
		t.Fatalf("a done hook under a busy footer read as %q (%s), want working (screen(busy))", got, src)
	}
	if got, _ := resolveAttn("done", hook, now.Add(-2*time.Second), time.Time{}, 0, false, false, false, false, false, false); got != "done" {
		t.Fatalf("without the footer a fresh done hook should stand, got %q", got)
	}
	if got, _ := resolveAttn("input", hook, now.Add(-2*time.Second), time.Time{}, 0, true, true, false, false, false, false); got != "input" {
		t.Fatalf("a question on screen still wins over the footer, got %q", got)
	}
}

// The shell count is read off real footers, including the ones that made this
// worth reporting: a turn that has ended and still has work running. The strings
// below were taken from live sessions, not invented.
// claudeBox is the bottom of Claude Code's screen down to the footer: the
// input box between its two rules.
const claudeBox = "────────────────────────────────────────\n❯ \n────────────────────────────────────────"

// roundBox is an input box drawn with rounded corners and sides.
const roundBox = "╭──────────────────────────────────────╮\n│ > \u00a0                                   │\n╰──────────────────────────────────────╯"

func TestShellCountReadsTheFooterAndNotTheTranscript(t *testing.T) {
	cases := []struct {
		name string
		tail string
		want int
	}{
		{"claude mid-turn, one shell",
			"⏵⏵ bypass permissions on · 1 shell · esc to interrupt · ← 2 agents · ↓ to manage", 1},
		{"claude mid-turn, several",
			"⏵⏵ bypass permissions on · 2 shells · esc to interrupt · ← 2 agents · ↓ to m", 2},
		{"claude with subagents",
			"⏵⏵ bypass permissions on · 4 shells · /tasks to see subagents · esc to interrupt", 4},
		{"the case this is for: the turn ended, the work did not",
			"⏵⏵ bypass permissions on · 1 shell · ← 2 agents · ↓ to manage", 1},
		// A turn's summary sits above the prompt, and stays there after its
		// shell has ended: read as live, it kept a session that had stopped
		// reading as working on its shells for half an hour. The footer says
		// it while it is so.
		{"a turn's summary above the prompt is not the footer",
			"✻ Baked for 15s · done 8:38 PM · 1 shell still running\n" + claudeBox + "\n  ⏵⏵ bypass permissions on · ← 2 agents", 0},
		{"…and the footer under it still counts",
			"✻ Baked for 15s · done 8:38 PM · 1 shell still running\n" + claudeBox + "\n  ⏵⏵ bypass permissions on · 1 shell · ← 2 agents\n      ✔ Update installed · Restart to update", 1},
		{"a status line the agent wrote above the prompt, no count in the footer",
			"● Status · 3 shells · all green\n" + claudeBox + "\n  ⏵⏵ bypass permissions on · esc to interrupt", 0},
		{"backgrounded from the tool row",
			"⏺ in the background (↓ to manage)· 1 shell · esc to interrupt", 1},
		{"nothing running",
			"⏵⏵ bypass permissions on · esc to interrupt · ← 2 agents · ↓ to manage", 0},
		{"a plain shell's prompt", "harshal@mac ~/src %", 0},
		// "Ran N shell commands" is a count of commands that have FINISHED, and it
		// appears in transcripts constantly. Reading it as work still running
		// would put a permanent count on every session that ever ran a command.
		{"finished commands are not running shells", "Ran 2 shell commands", 0},
		{"…even punctuated the way the footer is", "· Ran 3 shell commands", 0},
		// This one is the guard's whole reason to exist: it has the footer's exact
		// shape, and still means commands that finished.
		{"footer-shaped, but a count of finished commands", "· 2 shell commands were run", 0},
		{"zero is not a count", "⏵⏵ bypass permissions on · 0 shells · esc to interrupt", 0},
		// Both of these render the identical "· 1 shell", so a guard that looks
		// the matched text up again instead of using the match's own position
		// tests the footer against the decoy and reports nothing at all.
		{"a decoy of the same shape sits above the footer",
			"⎿ · 1 shell command was run\n⏵⏵ bypass permissions on · 1 shell · ← 2 agents", 1},
		// No box seen: the whole tail, as before the footer was read alone —
		// a count on a footer row that is not the last is still read…
		{"no box: a footer's count on a row above its last",
			"⏵⏵ bypass permissions on · 3 shells · ← 2 agents\n      ✔ Update installed · Restart to update", 3},
		// …and a rule the agent drew in its own output (a markdown "---") is
		// not a box: what is under it is not taken for the footer alone.
		{"a rule in the output, no box: not taken for the box's",
			"⏵⏵ bypass permissions on · 2 shells\n────────────────────────────────────────\n✔ Update installed", 2},
		{"a rule in the output above the box: the box's rules still found",
			"● Status · 3 shells · all green\n────────────────────────────────────────\nsome text\n" + claudeBox + "\n  ⏵⏵ bypass permissions on · esc to interrupt", 0},
		// A rounded box (╭──╮ │ > │ ╰──╯), as some versions draw theirs.
		{"a rounded box: a turn's summary above it is not the footer",
			"✻ Baked for 15s · 1 shell still running\n" + roundBox + "\n  ⏵⏵ bypass permissions on · ← 2 agents", 0},
		{"…and the footer under a rounded box counts",
			"✻ Baked for 15s · 1 shell still running\n" + roundBox + "\n  ⏵⏵ bypass permissions on · 2 shells", 2},
		// A box of a few rows (a long line typed in wraps) over a footer of a
		// few: more than the prompt rows together, its top rule still found
		// in the taller tail, so what is typed in the box is never read as
		// the footer's count.
		{"a tall box over a tall footer: the count is the footer's, not the box's",
			"✻ Baked for 15s · done 8:38 PM\n────────────────────────────────────────\n❯ run the build and say how it went\n  then compare · 3 shells of it\n────────────────────────────────────────\n  ⏵⏵ bypass permissions on · 1 shell · ← 2 agents\n  ✔ Update installed\n  ctrl+t to show todos", 1},
		{"…and in the footer's own rows, below it",
			claudeBox + "\n⏵⏵ bypass permissions on · 2 shells · ← 2 agents\n⎿ · 2 shell commands were run", 2},
	}
	for _, c := range cases {
		if got := attnShellCount(true, c.tail); got != c.want {
			t.Errorf("%s: attnShellCount = %d, want %d\n  tail: %s", c.name, got, c.want, c.tail)
		}
	}
}

// A count is only as live as the program that drew it. When a harness exits its
// last footer stays in the scrollback until something scrolls past it, so a
// session back at its own shell would go on reporting the dead harness's shells
// — which is the stuck pill again, in the count instead of the state.
func TestShellCountExpiresWithTheProgramThatDrewIt(t *testing.T) {
	// The exact screen a harness leaves behind when it exits: its footer is
	// still there, but the foreground is the user's shell again.
	leftBehind := claudeBox + "\n⏵⏵ bypass permissions on · 4 shells · ← 2 agents · ↓ to manage"

	if got := attnShellCount(true, leftBehind); got != 4 {
		t.Errorf("with an agent in the foreground the count should be read: got %d, want 4", got)
	}
	if got := attnShellCount(false, leftBehind); got != 0 {
		t.Errorf("a dead harness's footer still reported %d shells; a session at its own shell has none", got)
	}
}

// A harness at rest under its own words: whatever the agent said above its
// empty input box — a question, an instruction to press Enter — is not a
// prompt. The box itself says the harness is waiting for its next message.
func TestTheAgentsOwnWordsAboveItsInputBoxAreNotAPrompt(t *testing.T) {
	rule := strings.Repeat("─", 60)
	for _, said := range []string{
		"⏺ Typed it in; press Enter once the typed text appears.",
		"⏺ Do you want to keep the old name? I left it as is for now.",
		"⏺ The installer asks (y/n) before it overwrites anything.",
		"⏺ Proceed? Only if the tests pass — they do.",
	} {
		claude := said + "\n\n" + rule + "\n❯\u00a0\n" + rule + "\n  ⏵⏵ bypass permissions on (shift+tab to cycle) · ← 2 agents"
		if attnLooksLikePrompt(claude) {
			t.Errorf("Claude Code at rest read as a prompt:\n%s", claude)
		}
		if got := classifyAttn(true, claude, 5000); got != "done" {
			t.Errorf("Claude Code at rest classified %q:\n%s", got, claude)
		}
		gemini := said + "\n╭" + rule + "╮\n│ >   Type your message or @path/to/file │\n╰" + rule + "╯\n~/proj   no sandbox   gemini-2.5-flash"
		if attnLooksLikePrompt(gemini) {
			t.Errorf("Gemini at rest read as a prompt:\n%s", gemini)
		}
		// The box's top rule scrolled out of the rows read: an empty prompt
		// line above the bottom rule is enough.
		cut := said + "\n❯\n" + rule + "\n  ? for shortcuts"
		if attnLooksLikePrompt(cut) {
			t.Errorf("a box missing its top rule read as a prompt:\n%s", cut)
		}
		// What a person is typing into the box is not a prompt either.
		typing := said + "\n" + rule + "\n❯ answer (y/n) later\n" + rule + "\n  ? for shortcuts"
		if attnLooksLikePrompt(typing) {
			t.Errorf("text typed into the box read as a prompt:\n%s", typing)
		}
	}
}

// What a harness draws instead of its input box when it does ask still reads
// as a prompt.
func TestAChooserInPlaceOfTheInputBoxIsStillAPrompt(t *testing.T) {
	rule := strings.Repeat("─", 60)
	for _, screen := range []string{
		// a permission prompt
		"⏺ I'll run the tests.\n" + rule + "\n Bash command\n   go test ./...\n Do you want to proceed?\n ❯ 1. Yes\n   2. No, and tell Claude what to do differently\n Esc to cancel · Tab to amend",
		// AskUserQuestion
		"⏺ Two ways to do this.\n" + rule + "\n ☐ Approach\n Which one?\n ❯ 1. Event-driven\n   2. Polling\n Enter to select · ↑/↓ to navigate · Esc to cancel",
		// trust this folder (no rule at all)
		"Do you trust the files in this folder?\n❯ 1. Yes, proceed\n  2. No, exit\nEnter to confirm · Esc to cancel",
	} {
		if !attnLooksLikePrompt(screen) {
			t.Errorf("a real prompt was missed:\n%s", screen)
		}
		if got := classifyAttn(true, screen, 5000); got != "input" {
			t.Errorf("a real prompt classified %q:\n%s", got, screen)
		}
	}
}

// Restarting reminal does not restart the harness in the foreground: a hook
// that harness wrote is still its word. attnFGAt is when the program started,
// not when this process first looked.
func TestAHookOutlivesARestartOfReminalButNotOfTheHarness(t *testing.T) {
	started := time.Now().Add(-time.Hour) // the harness, long before reminal restarted
	hook := &session.HookState{State: "done", TS: time.Now().Add(-10 * time.Minute)}
	// The screen guessed "input" from the agent's prose; the hook said done.
	if s, src := resolveAttn("input", hook, hook.TS, started, 600000, false, false, false, false, false, false); s != "done" || src != "hook" {
		t.Errorf("the harness's own done was overruled after a restart: %s (%s)", s, src)
	}
	// A harness started after the hook: the hook was another program's.
	if s, _ := resolveAttn("input", hook, hook.TS, time.Now(), 600000, false, false, false, false, false, false); s != "input" {
		t.Errorf("a hook older than the program in the foreground was believed: %s", s)
	}
	// A resting hook stands however long the harness rests; a "working" one
	// does not outlast HookStateTTL.
	old := &session.HookState{State: "done", TS: time.Now().Add(-6 * time.Hour)}
	if s, src := resolveAttn("input", old, old.TS, started.Add(-6*time.Hour), 600000, false, false, false, false, false, false); s != "done" || src != "hook" {
		t.Errorf("a harness at rest for hours lost its done: %s (%s)", s, src)
	}
	stuck := &session.HookState{State: "working", TS: time.Now().Add(-time.Hour)}
	if s, _ := resolveAttn("done", stuck, time.Now(), started.Add(-6*time.Hour), 0, false, false, false, false, false, false); s != "done" {
		t.Errorf("an hour-old working outlived its TTL: %s", s)
	}
	// noteForeground takes the program's start from the kernel — not a
	// shell's, which would make a dead harness's last hook look current.
	sh := &Agent{}
	sh.noteForeground("zsh", os.Getpid())
	sh.metaMu.Lock()
	shAt := sh.attnFGAt
	sh.metaMu.Unlock()
	if time.Since(shAt) > time.Second {
		t.Errorf("a shell in the foreground took a start time from the kernel: %v", shAt)
	}
	if _, ok := session.ProcStartTime(os.Getpid()); !ok {
		t.Skip("process start times are not readable here")
	}
	before := time.Now()
	a := &Agent{}
	a.noteForeground("claude", os.Getpid())
	a.metaMu.Lock()
	at := a.attnFGAt
	a.metaMu.Unlock()
	if !at.Before(before) {
		t.Errorf("attnFGAt is when it was first seen (%v), not when it started", at)
	}
}

// A harness that reports each turn's start by its own hook (Claude Code, and
// the others hookTurns lists) moves off "done" or "needs you" only by that
// hook or its busy footer. Its screen moves at rest — a repaint when a viewer
// connects or resizes, a footer swapping "new task? /clear …" for "Update
// installed · Restart to update" — and each such move used to read
// "working", then "done": a turn nobody took, filed under While you were
// away. Seen on idle sessions, their hook's "done" hours old.
func TestARestingHarnessThatReportsItsTurnsIgnoresItsOwnRepaint(t *testing.T) {
	now := time.Now()
	done := &session.HookState{State: "done", TS: now.Add(-3 * time.Hour)}
	input := &session.HookState{State: "input", TS: now.Add(-5 * time.Minute)}
	// The footer just changed: the screen reads "working" for a beat.
	if s, src := resolveAttn("working", done, now, time.Time{}, 0, false, false, true, false, false, false); s != "done" || src != "hook" {
		t.Fatalf("a repaint of a resting claude read as %q (%s), want done (hook)", s, src)
	}
	if s, _ := resolveAttn("working", input, now, time.Time{}, 0, true, false, true, false, false, false); s != "input" {
		t.Fatalf("a repaint under a question read as %q, want input", s)
	}
	// A turn shows itself: the busy footer — after a fresh prompt, or after a
	// permission answer, whose hook still says "needs you".
	if s, _ := resolveAttn("working", done, now, time.Time{}, 0, false, true, true, false, false, false); s != "working" {
		t.Fatalf("a busy footer after done read as %q, want working", s)
	}
	if s, src := resolveAttn("working", input, now, time.Time{}, 0, false, true, true, false, false, false); s != "working" || src != "screen(busy)" {
		t.Fatalf("work after a permission answer read as %q (%s), want working (screen(busy))", s, src)
	}
	// A harness that does not report its turns keeps the resumed reading.
	if s, src := resolveAttn("working", done, now, time.Time{}, 0, false, false, false, false, false, false); s != "working" || src != "screen(resumed)" {
		t.Fatalf("output after done from a harness without turn hooks read as %q (%s), want working (screen(resumed))", s, src)
	}
}

// The background work a hook said it left running stands only when said at
// rest, by the harness in the foreground now, while an agent is there.
func TestAttnHookBackgroundIsBelievedOnlyFromTheHarnessAtRest(t *testing.T) {
	now := time.Now()
	bg := &session.Background{Shells: 1, Agents: 3}
	for _, c := range []struct {
		name        string
		agentActive bool
		hs          *session.HookState
		fgAt        time.Time
		want        *session.Background
	}{
		{"done, said by this harness", true, &session.HookState{State: "done", TS: now, Background: bg}, now.Add(-time.Minute), bg},
		{"input (a prompt with work going)", true, &session.HookState{State: "input", TS: now, Background: bg}, time.Time{}, bg},
		{"a turn is running", true, &session.HookState{State: "working", TS: now, Background: bg}, time.Time{}, nil},
		{"said by a harness that has exited", true, &session.HookState{State: "done", TS: now.Add(-time.Hour), Background: bg}, now.Add(-time.Minute), nil},
		{"no agent in front", false, &session.HookState{State: "done", TS: now, Background: bg}, time.Time{}, nil},
		{"not said", true, &session.HookState{State: "done", TS: now}, time.Time{}, nil},
		{"no hook", true, nil, time.Time{}, nil},
	} {
		if got := attnHookBackground(c.agentActive, c.hs, c.fgAt); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

// A second copy of a harness that reports its turns by hook, started in a
// session whose first one's hook has spoken (that one suspended, or quit),
// and left at its prompt: until its own hook says a turn began, its screen
// moving — drawing itself as it starts, repainting at rest — is no turn.
// Each such move read "working", then "done", and the session was filed for
// review every time it repainted, for hours.
func TestASecondHarnessWithNoTurnYetIgnoresItsOwnRepaint(t *testing.T) {
	now := time.Now()
	old := &session.HookState{State: "done", TS: now.Add(-15 * time.Minute)}
	started := now.Add(-10 * time.Minute) // after the hook: another program's
	if s, src := resolveAttn("working", old, now, started, 0, false, false, true, true, false, false); s != "done" || src != "screen(no turn yet)" {
		t.Fatalf("a repaint of a second claude with no turn yet read as %q (%s), want done (screen(no turn yet))", s, src)
	}
	// Its first turn shows on the busy footer even before the hook is read.
	if s, src := resolveAttn("working", old, now, started, 0, false, true, true, true, false, false); s != "working" || src != "screen(busy)" {
		t.Fatalf("a second claude's busy footer read as %q (%s), want working (screen(busy))", s, src)
	}
	// A question it asks at its start (a trust-this-folder dialog) still
	// needs you.
	if s, _ := resolveAttn("input", old, now, started, 0, true, false, true, true, false, false); s != "input" {
		t.Fatalf("a second claude's question read as %q, want input", s)
	}
	// The hook that last spoke came from another kind of program, or none of
	// this one's ever did here: nothing says how its turns are marked, so the
	// screen is read as it was.
	if s, src := resolveAttn("working", old, now, started, 0, false, false, true, false, false, false); s != "working" || src != "screen" {
		t.Fatalf("a program whose hook never spoke here read as %q (%s), want working (screen)", s, src)
	}
	if s, src := resolveAttn("working", old, now, started, 0, false, false, false, true, false, false); s != "working" || src != "screen" {
		t.Fatalf("a harness without turn hooks read as %q (%s), want working (screen)", s, src)
	}
}

// OpenCode starting on a small machine: the screen as the shell left it, its
// command line last, for 20 to 35 s. Settled, yet not done: a line typed then
// is lost. At its prompt (its home view, a conversation; captured from
// OpenCode 1.19.3) it is done; other programs are as before.
func TestOpenCodeStartingIsNotDone(t *testing.T) {
	settled := int64(attnSettleMs + 1)
	starting := "user@box:/work$ opencode"
	home := "   ┃  Ask anything… \"Fix broken tests\"\n   ┃\n   ┃  Build · GPT-5.6 Terra Pro OpenAI\n" +
		"   ╹" + strings.Repeat("▀", 74) + "\n" +
		"                                                   tab agents  ctrl+p commands\n" +
		"  /work  ⊙ 1 MCP /status                                                1.19.3"
	chat := "  ┃  Incorrect API key provided: sk-STAND****eady.\n     ▣  Build · GPT-5.6 Terra Pro\n  ┃\n" +
		"  ┃  Build · GPT-5.6 Terra Pro OpenAI\n\x1b[38;5;75m  ╹\x1b[38;5;234m" + strings.Repeat("▀", 74) + "\x1b[0m\n" +
		"   /work                                           tab agents  ctrl+p commands"
	for _, tc := range []struct {
		prog, tail string
		settled    int64
		want       string
	}{
		{"opencode", starting, settled, "working"},
		{"opencode", home, settled, "done"},
		{"opencode", chat, settled, "done"},
		{"opencode", home, 100, "working"},
		{"opencode", "Run this command? (y/n)", settled, "input"},
		{"claude", starting, settled, "done"},
		{"", starting, settled, "done"},
	} {
		if got := classifyAttnFor(tc.prog, true, tc.tail, tc.settled, 0, false); got != tc.want {
			t.Errorf("%s, settled %d ms, %q: %q, want %q", tc.prog, tc.settled, tc.tail[max(0, len(tc.tail)-40):], got, tc.want)
		}
	}
	if got := classifyAttnFor("opencode", false, starting, settled, 0, false); got != "" {
		t.Errorf("no program in front: %q", got)
	}
	// Never drawn, past attnStartCap (hung, or gone without the shell back in
	// front): read as any program's screen, not at work for ever.
	if got := classifyAttnFor("opencode", true, starting, settled, attnStartCap, false); got != "done" {
		t.Errorf("never drawn, past the cap: %q, want done", got)
	}
	if got := classifyAttnFor("opencode", true, starting, settled, attnStartCap-time.Second, false); got != "working" {
		t.Errorf("never drawn, within the cap: %q, want working", got)
	}
	// Drawn already, its prompt now covered (a dialog): at work, however long.
	if got := classifyAttnFor("opencode", true, starting, settled, time.Hour, true); got != "working" {
		t.Errorf("a dialog over its prompt: %q, want working", got)
	}
}

// The count is read off the screen as the probe reads it: a box of a few rows
// over a footer of a few, more than the prompt rows together, under some of
// the conversation — what was typed in the box is never the footer's count.
func TestShellsOnScreenUnderATallBoxAndFooter(t *testing.T) {
	render := strings.Join([]string{
		"earlier output", "more earlier output",
		"✻ Baked for 15s · done 8:38 PM",
		"────────────────────────────────────────",
		"❯ run the build and say how it went",
		"  then compare · 3 shells of it",
		"────────────────────────────────────────",
		"  ⏵⏵ bypass permissions on · 1 shell · ← 2 agents",
		"  ✔ Update installed",
		"  ctrl+t to show todos",
	}, "\n")
	if got := attnShellsOnScreen(true, render); got != 1 {
		t.Fatalf("shells on screen = %d, want the footer's 1", got)
	}
}

// A question or an approval dismissed with Esc ends the turn by an
// interrupt, and Claude Code fires no Stop for an interrupt, so nothing after
// the question's "needs you" says the turn ended: the hook stays "input",
// and an idle notice a minute later says "input" again. The screen settles on
// the harness's own empty input box, no chooser, nothing running: at rest, so
// done, and its mail is typed in. A question or an approval still on screen
// (its chooser in place of the box) stays "needs you".
func TestAnEmptyInputBoxAtRestOverrulesAStaleNeedsYou(t *testing.T) {
	now := time.Now()
	rule := strings.Repeat("─", 60)
	// What the session showed after Esc on a question: the interrupt's
	// note, the turn's summary, the empty box and its footer.
	dismissed := "⏺ User declined to answer questions\n" +
		"✻ Worked for 2m 53s\n" +
		rule + "\n❯ \n" + rule + "\n" +
		"  ⏵⏵ bypass permissions on (shift+tab to cycle)\n" +
		"  ✔ Update installed · Restart to update"
	question := "⏺ Two ways to do this.\n" + rule + "\n ☐ Approach\n Which one?\n ❯ 1. Event-driven\n   2. Polling\n Enter to select · ↑/↓ to navigate · Esc to cancel"
	approval := "⏺ I'll run the tests.\n" + rule + "\n Bash command\n   go test ./...\n Do you want to proceed?\n ❯ 1. Yes\n   2. No, and tell Claude what to do differently\n Esc to cancel · Tab to amend"
	running := rule + "\n❯ \n" + rule + "\n  ⏵⏵ bypass permissions on (shift+tab to cycle) · esc to interrupt"
	typed := rule + "\n❯ fix the flaky test\n" + rule + "\n  ⏵⏵ bypass permissions on (shift+tab to cycle)"

	if !attnEmptyBoxAtBottom(dismissed) {
		t.Fatalf("the dismissed question's screen is not read as at rest:\n%s", dismissed)
	}
	for _, s := range []string{question, approval, typed} {
		if attnEmptyBoxAtBottom(s) {
			t.Errorf("read as an empty box at rest:\n%s", s)
		}
	}

	read := func(screen string, hookAgo time.Duration) (string, string) {
		hs := &session.HookState{State: "input", TS: now.Add(-hookAgo)}
		st, asking := classifyAttn(true, screen, 5000), attnLooksLikePrompt(screen)
		return resolveAttn(st, hs, hs.TS, time.Time{}, 5000, asking, attnLooksBusy(screen), true, true, attnEmptyBoxAtBottom(screen), attnPausedChooser(attentionProbeTail(screen, attnPausedRows)))
	}
	cases := []struct {
		name    string
		screen  string
		hookAgo time.Duration
		want    string
	}{
		{"question dismissed with Esc", dismissed, 4 * time.Minute, "done"},
		{"an idle notice again on the empty box", dismissed, 10 * time.Second, "done"},
		{"just after the hook, the box may be the question's before it draws", dismissed, time.Second, "input"},
		{"a question still on screen", question, 4 * time.Minute, "input"},
		{"an approval still on screen", approval, 4 * time.Minute, "input"},
		{"an answer carrying the turn on", running, 4 * time.Minute, "working"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, src := read(c.screen, c.hookAgo); got != c.want {
				t.Errorf("got %q (%s), want %q", got, src, c.want)
			}
		})
	}
}

// The same, on screens recorded from Claude Code (the layout and the
// interrupt's rows as drawn; the question's own words replaced): its
// AskUserQuestion chooser, and the screen after Esc dismissed it. The
// chooser is a question; after Esc, the empty box at the bottom is rest.
func TestARecordedQuestionDismissedWithEscReadsDone(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("testdata", "attn-screens", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	hs := &session.HookState{State: "input", TS: time.Now().Add(-4 * time.Minute)}
	at := func(screen string) string {
		bottom := attentionProbeTail(screen, attnPromptRows)
		st, asking := attnReadScreen("claude", true, screen, 5000, time.Hour, true)
		got, _ := resolveAttn(st, hs, hs.TS, time.Time{}, 5000, asking, attnLooksBusy(bottom), true, true, attnEmptyBoxAtBottom(bottom), attnPausedChooser(attentionProbeTail(screen, attnPausedRows)))
		return got
	}
	if got := at(read("claude-askuser-question.txt")); got != "input" {
		t.Errorf("the question on screen reads %q, want input", got)
	}
	if got := at(read("claude-askuser-dismissed.txt")); got != "done" {
		t.Errorf("the screen after Esc reads %q, want done", got)
	}
}

// A chooser the model put up while paused needs the person even though a retry
// countdown under it keeps the screen moving and the hook still reads
// "working". Claude Code 2.1.335 draws this when its safeguards flag a
// message: a "Session paused" header, the reason, a numbered chooser, and a
// "Waiting for API response · will retry in …" spinner below it. A session sat
// about four hours at one of these read as working, and nobody was told.
func TestAPausedChooserOutranksItsRetrySpinner(t *testing.T) {
	// The screen shape, from the real bundle (the message's own words stand
	// in for the flagged one; the glyphs and layout are as drawn).
	safeguard := "⏺ Fable 5.2's safeguards stopped the response above · continuing once with that noted\n" +
		" Session paused\n" +
		" Fable 5.2's safeguards flagged this message. This sometimes happens with safe, ordinary requests. Details: [cyber]\n" +
		" ❯ 1. Switch to Opus 4.8\n" +
		"   2. Edit prompt and retry with Fable 5.2\n" +
		" ✻ Waiting for API response · will retry in 2m 40s · check your network"
	// Another paused chooser in the same release: out of usage credits, with
	// a header and a numbered chooser of its own.
	credits := "⏺ Session paused\n" +
		" You're out of usage credits.\n" +
		" ❯ 1. Continue on usage credits\n" +
		"   2. Switch to a different model\n" +
		" ✻ Waiting for API response · will retry in 1m 10s"

	if !attnPausedChooser(safeguard) {
		t.Errorf("the safeguard chooser is not recognized:\n%s", safeguard)
	}
	if !attnPausedChooser(credits) {
		t.Errorf("the usage-credits paused chooser is not recognized:\n%s", credits)
	}

	// Negatives: no false "needs you" on screens that are not a paused chooser.
	running := "⏺ Reading the files\n ✻ Thinking… · 12s · esc to interrupt"
	resumeByTyping := "⏺ Session paused. Start typing to resume. Uncommitted files may not carry over.\n────────\n❯ \n────────"
	prose := "⏺ Earlier the session paused for hours. The options were:\n" +
		"   1. switch the model\n   2. edit and retry\n" +
		" I'll just retry it myself now.\n────────\n❯ \n────────"
	quote := "⏺ The notice reads \"safeguards flagged this message\" — noting it.\n────────\n❯ \n────────"
	// A lead quoting a paused screen above its own idle input box: the quote,
	// chooser and all, is above the box, so only the box's footer is read.
	quotedAboveBox := "⏺ The screen I saw was:\n Session paused\n ❯ 1. Switch to Opus 4.8\n   2. Edit prompt and retry with Fable 5.2\n────────\n❯ \n────────\n  ⏵⏵ bypass permissions on"
	// A number typed into the box under "Start typing to resume": one option
	// (the box's own line), not a chooser.
	typedIntoResumeBox := "⏺ Session paused. Start typing to resume. Uncommitted files may not carry over.\n────────\n❯ 1. let me try this\n────────\n  ⏵⏵ bypass permissions on"
	for _, s := range []string{running, resumeByTyping, prose, quote, quotedAboveBox, typedIntoResumeBox} {
		if attnPausedChooser(s) {
			t.Errorf("read as a paused chooser, but is not:\n%s", s)
		}
	}

	// The chooser outranks a hook still at "working" and the moving screen.
	now := time.Now()
	working := &session.HookState{State: "working", TS: now}
	paused := attnPausedChooser(attentionProbeTail(safeguard, attnPausedRows))
	bottom := attentionProbeTail(safeguard, attnPromptRows)
	asking, busy := attnLooksLikePrompt(bottom), attnLooksBusy(bottom)
	// screenState is "working": the retry countdown keeps the screen unsettled.
	got, src := resolveAttn("working", working, now, time.Time{}, 0, asking, busy, true, true, false, paused)
	if got != "input" || src != "screen(paused)" {
		t.Errorf("a paused chooser with a working hook read %q (%s), want input screen(paused)", got, src)
	}
	// Without the paused signal the same screen reads "working" — which is the
	// bug this fixes: the spinner and the hook win, and the person is not told.
	if got, _ := resolveAttn("working", working, now, time.Time{}, 0, asking, busy, true, true, false, false); got != "working" {
		t.Errorf("sanity: without the paused signal the spinner should win, got %q", got)
	}
}
