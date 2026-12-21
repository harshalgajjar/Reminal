// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The screens each agent CLI really draws with no login, or with one it can
// no longer use — captured from the versions reminal installs (tmux, 120x40;
// testdata/harness-screens) — read as logged out, by that CLI only; and the
// same CLIs at work (logged in, or needing none) do not.
func TestAgentsLoginScreensAsTheyDrawThem(t *testing.T) {
	for _, c := range []struct {
		file, prog string
		out        bool
	}{
		// Cursor CLI 2026.10.14: its first screen, and its sign-in after a key.
		{"cursor-agent", "cursor-agent", true},
		{"cursor-first", "cursor-agent", true},
		// Cursor CLI 2026.12.15: q pressed at its sign-in, its QR code to
		// sign in from another device, taller than an 80x24 session: only
		// the code itself is on the screen, its heading scrolled off.
		{"cursor-qr", "cursor-agent", true},
		// Cursor CLI's Grok Build 2.0.15: its new sign-in chooser, read whether it
		// runs as grok (its binary) or as cursor-agent (the self-switched symlink).
		{"grok-signin", "grok", true},
		{"grok-signin", "cursor-agent", true},
		// Codex 0.162.1: its sign-in menu; signing in through the browser;
		// a key it can no longer use (its 401 on the first turn, a refusal:
		// harnessKeyRefusals).
		{"codex", "codex", true},
		{"codex-badkey", "codex", true},
		{"codex-expired", "codex", true},
		{"codex-expired-start", "codex", false},
		// Codex 0.167.2: its sign-in menu, reworded ("Choose how you want to
		// use Codex."), the page its "3. Sign in another way" opens, and
		// that page's "1. Use an OpenAI API key", asking for the key.
		{"codex-menu", "codex", true},
		{"codex-other", "codex", true},
		{"codex-key", "codex", true},
		// Codex 0.177: signing in by device code (as its TUI draws it).
		{"codex-device", "codex", true},
		// Gemini CLI 0.62.0: no way to sign in chosen; its Google sign-in
		// asking for the code; its API key dialog; a key it cannot use.
		{"gemini-first-start", "gemini", true},
		{"gemini-first", "gemini", true},
		{"gemini-badkey", "gemini", true},
		{"gemini-expired", "gemini", true},
		{"gemini-key-80", "gemini", true}, // the same in an 80-column session, wrapped
		{"gemini-expired-start", "gemini", false},
		// Qwen Code 0.24.7: its provider menu, and its ModelStudio step.
		{"qwen", "qwen", true},
		{"qwen-badkey", "qwen", true},
		// opencode 1.18.34 works with no login (its free models): at work.
		{"opencode-noupd", "opencode", false},
		// opencode 1.19.6 on its GitLab provider with no token, after a
		// message: its words in the conversation (a notice at the top of
		// the screen says the same for a few seconds, over them).
		{"opencode-gitlab-nokey", "opencode", true},
		// Cline 3.0.75 with no account: its first screen at 110 and 80
		// wide, and its device sign-in waiting for the code to be entered.
		{"cline-first", "cline", true},
		{"cline-first-80", "cline", true},
		{"cline-device", "cline", true},
		// Copilot CLI 1.0.106 with no login, at 120 and 80 wide; and at
		// rest on a provider of its own (COPILOT_PROVIDER_BASE_URL), which
		// needs none.
		{"copilot-signedout", "copilot", true},
		{"copilot-signedout-80", "copilot", true},
		{"copilot-byok", "copilot", false},
		// Factory Droid with no login (1.6.0), and 1.9.0 waiting for its
		// device code to be entered after "> Login".
		{"droid", "droid", true},
		{"droid-device", "droid", true},
		// Droid 1.17.1 in the languages it ships beside English (it draws
		// its screens in the language of LANG): the same two screens.
		{"droid-it", "droid", true},
		{"droid-it-device", "droid", true},
		{"droid-ja", "droid", true},
		{"droid-ja-device", "droid", true},
		{"droid-zh", "droid", true},
		{"droid-zh-device", "droid", true},
		{"droid-ko", "droid", true},
		{"droid-ko-device", "droid", true},
		// Droid 1.37.0 after "Sign in to a Factory Custom Deployment": the
		// host it asks for, its sign-in menu for that host, and a host it
		// could not reach.
		{"droid-custom-deployment", "droid", true},
		{"droid-custom-chooser", "droid", true},
		{"droid-custom-error", "droid", true},
		// Amp 0.0.1797609642 signing in (`amp login`): its device code,
		// waiting to be confirmed in the browser.
		{"amp-device", "amp", true},
		// Antigravity CLI 1.5.10 signing in from a machine with no browser:
		// its step waiting for the authorization code, and a code it could
		// not use ("Press any key to go back" — not a question for the
		// agent: it is still signed out).
		{"agy-code", "agy", true},
		{"agy-badcode", "agy", true},
		// Antigravity CLI 1.5.14: the same step with a message typed into
		// its field (the typed text takes the place of "authorization
		// code..."), and its page for a shell reached over SSH.
		{"agy-code-typed", "agy", true},
		{"agy-ssh-code", "agy", true},
		// Kiro CLI 3.4.0 with no login: its question, its login methods,
		// and its device code waiting to be confirmed.
		{"kiro-login", "kiro", true},
		{"kiro-method", "kiro", true},
		{"kiro-device", "kiro", true},
		// Kiro CLI 3.12.1 with no login, asked for one answer
		// (`kiro-cli chat --no-interactive`): its line as it exits, read
		// with it still in front and with the shell back.
		{"kiro-noninteractive", "kiro", true},
		{"kiro-noninteractive", "bash", true},
		// crush 1.0.0 with no account, signing in: Hyper's and GitHub
		// Copilot's device codes (Copilot's also from the model picker in
		// a chat, as a dialog), and ChatGPT's and Grok's browser step.
		{"crush-hyper-device", "crush", true},
		{"crush-copilot-device", "crush", true},
		{"crush-copilot-device-dialog", "crush", true},
		{"crush-chatgpt-browser", "crush", true},
		{"crush-grok-browser", "crush", true},
		// Claude Code 2.1.329 with an API key its organization turned off
		// (recorded against a stand-in API answering 403), its notice wrapped.
		{"claude-apikey-disabled-120", "claude", true},
		// pi 1.9.1 on the Google Interactions API (recorded against a
		// stand-in answering 401, and 403 for a token without the scopes
		// it needs): both end the turn on "Run /login to sign in again."
		{"pi-ultra-expired", "pi", true},
		{"pi-ultra-scope", "pi", true},
	} {
		raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", c.file+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		// Logged out as noteHarnessHealth reads it with c.prog in front: a
		// sign-in screen, or c.prog refusing the key it was given.
		tail := harnessTail(string(raw), harnessRowsFor(c.prog))
		if got := harnessProblemIn(tail, c.prog) || harnessKeyRefusedBy(tail, c.prog); got != c.out {
			t.Errorf("%s (%s): logged out %v, want %v", c.file, c.prog, got, c.out)
		}
		// Another agent's sign-in screen, seen on this one's (a tool's
		// output): not this one logged out.
		if other := harnessTail(string(raw), harnessRows); c.out && c.prog != "opencode" && (harnessProblemIn(other, "opencode") || harnessKeyRefusedBy(other, "opencode")) {
			t.Errorf("%s: read as opencode's own", c.file)
		}
	}
}

// An agent that comes up from its sign-in screen and then sits still at its
// prompt is read only a few times more (the screen is read when it may have
// changed): it is cleared harnessUpFor after the sign-in was first gone, at
// a read the probe is asked for (harnessReadAt) — never left "logged out",
// its mail held, for good. A notice seen once is confirmed a read later.
func TestALoggedInAgentThatSitsStillIsCleared(t *testing.T) {
	defer func(f func() time.Time) { harnessNow = f }(harnessNow)
	clock := time.Unix(1_800_000_000, 0)
	harnessNow = func() time.Time { return clock }
	a := &Agent{}
	login, _ := os.ReadFile(filepath.Join("testdata", "harness-screens", "codex.txt"))
	ready, _ := os.ReadFile(filepath.Join("testdata", "harness-screens", "codex-expired-start.txt"))
	a.noteHarnessHealth(string(login), "codex", false)
	if at := a.harnessReadAt(); !at.Equal(clock.Add(harnessDownFor)) {
		t.Fatalf("seen once: a read asked for at %v, want %v", at, clock.Add(harnessDownFor))
	}
	clock = clock.Add(harnessDownFor)
	a.noteHarnessHealth(string(login), "codex", false)
	if !a.harnessDown() {
		t.Fatal("its sign-in screen, held across its window: not logged out")
	}
	// Logged in: its prompt, read once — and then nothing changes.
	clock = clock.Add(time.Second)
	a.noteHarnessHealth(string(ready), "codex", false)
	at := a.harnessReadAt()
	if !a.harnessDown() || !at.Equal(clock.Add(harnessUpFor)) {
		t.Fatalf("after one read of its prompt: down %v, next read %v; want still down until %v", a.harnessDown(), at, clock.Add(harnessUpFor))
	}
	clock = at
	a.noteHarnessHealth(string(ready), "codex", false)
	if a.harnessDown() {
		t.Error("its prompt still at the read asked for: still logged out")
	}
	if at := a.harnessReadAt(); !at.IsZero() {
		t.Errorf("nothing waits on a read now, but one is asked for at %v", at)
	}
}

// Copilot CLI's own row over its input box says it has no login; the same
// words in a sentence that goes on, or quoted, are not it.
func TestCopilotsSignInRowIsItsOwnOnly(t *testing.T) {
	box := "\n" + strings.Repeat("─", 40) + "\n❯\n" + strings.Repeat("─", 40) + "\n ← open sidebar · Interactive · Manual Approval · / commands · ? help"
	if !harnessProblemIn(attentionProbeTail("Please use /login to sign in to use Copilot"+box, harnessRows), "copilot") {
		t.Fatal("its own row was missed")
	}
	for why, said := range map[string]string{
		"a sentence that goes on": "Please use /login to sign in to use Copilot, then we can carry on with the deploy.",
		"quoted":                  "● It printed \"Please use /login to sign in to use Copilot\" and stopped.",
		"in an answer":            "● Please use /login to sign in to use Copilot is what a fresh install shows.",
	} {
		if harnessProblemIn(attentionProbeTail(said+box, harnessRows), "copilot") {
			t.Errorf("%s: read as logged out", why)
		}
	}
	if harnessProblemIn(attentionProbeTail("Please use /login to sign in to use Copilot"+box, harnessRows), "claude") {
		t.Error("read as another agent's")
	}
}

// Claude Code 2.1.335's sign-in that takes a pasted address (takesPastedAddress):
// reminal reads the label it waits at, the help under it, the "don't paste"
// note and the mismatch error as logged out — a session parked here needs the
// person to sign in. Read at every width (a wrap landing at a sentence end must
// not split the paragraph), and not from an agent's own words about signing in.
func TestClaudePasteAddressSignInIsLoggedOut(t *testing.T) {
	bare := func(text string, width int) string {
		var rows []string
		row := ""
		for _, w := range strings.Fields(text) {
			if len(row)+len(w) > width && row != "" {
				rows = append(rows, strings.TrimRight(row, " "))
				row = ""
			}
			row += w + " "
		}
		return strings.Join(append(rows, strings.TrimRight(row, " ")), "\n")
	}
	box := "\n" + strings.Repeat("─", 40) + "\n❯ \n" + strings.Repeat("─", 40) + "\n  ⏵⏵ bypass permissions on (shift+tab to cycle)"
	labels := []string{
		"If you end on a page that won't load, come back and paste its address. First, sign in at the URL below",
		"If a page won't load after sign-in, paste its address here and nowhere else. Copy it only from your own browser.",
		"That address doesn't match this sign-in. Sign in at the URL on this screen, then paste the whole address of the page that won't load.",
		"Don't paste anything here. If your browser can't reach this computer, press Ctrl+C, start Claude Code, and run /login. Sign in again there, then paste the address of the page that won't load.",
	}
	for _, label := range labels {
		for width := 40; width <= 200; width += 11 {
			screen := bare(label, width) + box
			if !harnessProblemIn(attentionProbeTail(screen, harnessRows), "claude") {
				t.Errorf("%.24s… at %d cols: not read as logged out\n%s", label, width, screen)
			}
		}
	}
	// Not an agent's own words about signing in. The bare "First, sign in at
	// the URL below" is an ordinary instruction (guiding someone to a Grafana
	// login), so the lead must be required.
	for why, said := range map[string]string{
		"a bare sign-in-at-URL instruction": "First, sign in at the URL below, then open the Grafana dashboard.",
		"a sentence that goes on":           "That address doesn't match this sign-in, which is odd, so I'll retry the deploy.",
		"quoted":                            "● It printed \"That address doesn't match this sign-in. Sign in at the URL on this screen\" and stopped.",
		"in an answer":                      "● If a page won't load after sign-in, paste its address here and nowhere else is the hint it shows.",
	} {
		if harnessProblemIn(attentionProbeTail(said+box, harnessRows), "claude") {
			t.Errorf("%s: read as logged out", why)
		}
	}
}

// Copilot CLI asking to run a command (its approval, recorded) reads as
// needing you from its screen alone, as at rest it reads as done and never
// as logged out.
func TestCopilotsApprovalNeedsYou(t *testing.T) {
	for file, want := range map[string]string{"copilot-approve": "input", "copilot-byok": "done"} {
		raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", file+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		tail := attentionProbeTail(string(raw), attnTailRows)
		if got := classifyAttnFor("copilot", true, tail, 5000, time.Minute, false); got != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
		if harnessProblemIn(harnessTail(string(raw), harnessRowsFor("copilot")), "copilot") {
			t.Errorf("%s: read as logged out", file)
		}
	}
}
