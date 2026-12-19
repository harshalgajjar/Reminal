// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// loginRowCase is a row a CLI draws when it cannot run for want of a login,
// as it draws it: prog's own, a sign-in screen's or a notice's (or, refused,
// a key it was given and turned away).
type loginRowCase struct {
	prog, row string
	refused   bool // a key it was given and refused (harnessKeyRefusals)
	bottom    bool // read only on the last few rows: its status line
	notice    bool // Claude Code's notice shape (harnessNoticeRow), read on its own row only
}

var loginRowCases = []loginRowCase{
	{prog: "agy", row: " Welcome to the Antigravity CLI. You are currently not signed in."},
	{prog: "agy", row: " Sign in required", bottom: true},
	// Antigravity 1.5.0: a sign-in that lapsed mid-session, and its sign-in
	// steps.
	{prog: "agy", row: " Authentication expired. Please log back in."},
	{prog: "agy", row: " Open this URL in your local browser to sign in:"},
	{prog: "agy", row: " Open this link in a browser to log in with Google:"},
	{prog: "agy", row: " Then paste the authorization code, or the full URL of the page you land on, and press Enter:", bottom: true},

	// Kiro CLI 3.6 changed its wordings.
	{prog: "kiro", row: " Please run \"kiro-cli login\" to authenticate."},
	{prog: "kiro", row: " Your session has expired. Please run \"kiro-cli login\" to re-authenticate."},
	{prog: "kiro", row: " Authentication required. Please run \"kiro-cli login\" to authenticate."},
	{prog: "kiro", row: " Failed to verify authentication. Please run \"kiro-cli login\" to authenticate."},
	{prog: "kiro", row: " Your session credentials were rejected. Run `kiro-cli login` in a new terminal, then retry."},
	{prog: "kiro", row: " Authentication timed out. Please try \"kiro-cli login\" again."},
	{prog: "kiro", row: " Authentication failed due to security validation. Please try \"kiro-cli login\" again."},
	{prog: "kiro", row: " Social login failed. Please try \"kiro-cli login\" with a different method."},
	// Kiro CLI 3.12.1 asked for one answer with no login.
	{prog: "kiro", row: "Not logged in. Set the KIRO_API_KEY environment variable or run `kiro-cli login` first."},
	// Kiro 3.7.0's newer agent: a turn ended for want of a sign-in, or by
	// the account itself; each perhaps with the request's id after it.
	{prog: "kiro", row: " Sign in to Kiro to send a prompt."},
	{prog: "kiro", row: " Sign in to Kiro to send a prompt. (Request ID: 3f9c2a1e-0b7d-4c55-9e21-7a1d2b3c4d5e)"},
	{prog: "kiro", row: " Kiro could not load the available models because you are not signed in. Please sign in and retry."},
	{prog: "kiro", row: " Kiro could not load the available models because you are not signed in. Please sign in and retry. (Request ID: 3f9c2a1e-0b7d-4c55-9e21-7a1d2b3c4d5e)"},
	{prog: "kiro", row: " Authentication failed. Please sign in again."},
	{prog: "kiro", row: " Authentication failed. Please sign in again. (Request ID: 3f9c2a1e-0b7d-4c55-9e21-7a1d2b3c4d5e)"},
	{prog: "kiro", row: " Your account has been temporarily suspended."},
	{prog: "kiro", row: " Your account has been temporarily suspended. (Request ID: 3f9c2a1e-0b7d-4c55-9e21-7a1d2b3c4d5e)"},
	{prog: "kiro", row: " Kiro access not available for this account."},
	{prog: "kiro", row: " Kiro access not available for this account. (Request ID: 3f9c2a1e-0b7d-4c55-9e21-7a1d2b3c4d5e)"},
	{prog: "kiro", row: " You don't have a Kiro seat yet. Ask your administrator to assign you a seat."},
	{prog: "kiro", row: " You don't have a Kiro seat yet. Ask your administrator to assign you a seat. (Request ID: 3f9c2a1e-0b7d-4c55-9e21-7a1d2b3c4d5e)"},

	{prog: "codex", row: "  Sign in with ChatGPT to use Codex as part of your paid plan"},
	{prog: "codex", row: "■ Your access token could not be refreshed because your refresh token has expired. Please log out and sign in again."},
	{prog: "codex", row: "■ Your access token could not be refreshed because your refresh token was revoked. Please log out and sign in again."},
	{prog: "codex", row: "■ Your access token could not be refreshed because you have since logged out or signed in to another account. Please sign in again."},
	{prog: "codex", row: "■ Your session has expired. Please reauthenticate."},
	// Codex 0.166.0: a token it could not
	// refresh, said without why, its sign-in that could not be recovered,
	// and a ChatGPT login with no account in it.
	{prog: "codex", row: "■ Your access token could not be refreshed. Please log out and sign in again."},
	{prog: "codex", row: "■ Your authentication session could not be refreshed automatically. Please log out and sign in again."},
	{prog: "codex", row: "■ ChatGPT account ID not available, please re-run `codex login`"},
	{prog: "codex", row: "■ ChatGPT account ID not available, please re-run codex login"},
	// Codex 0.167.0: the device-code sign-in's three rows, and an enterprise
	// identity provider's session it cannot keep.
	{prog: "codex", row: "  Preparing device code login"},
	{prog: "codex", row: "■ enterprise IdP session has no refresh token; sign in again"},
	{prog: "codex", row: "■ enterprise IdP credentials were removed; sign in again"},
	{prog: "codex", row: "■ enterprise IdP identity changed; sign in again and reconnect"},
	// Codex 0.169.0: a Codex account it cannot refresh.
	{prog: "codex", row: "■ Codex account has no refresh token; sign in again"},
	// Codex 0.174.0: a turn stopped for the provider's gateway sign-in, or
	// for a sign-in of its credential still in progress.
	{prog: "codex", row: "■ Gateway sign-in required. Choose Sign in or Reconnect, then retry your request"},
	{prog: "codex", row: "■ Another sign-in for this credential is in progress. Finish or cancel it, then retry."},
	// Codex 0.175.0.
	{prog: "codex", row: "■ This thread was created with a different ChatGPT account or workspace. Sign in with the original account to resume it."},
	{prog: "codex", row: "■ Managed Cloud login requirements changed. Reopen Codex to reload them."},
	// Qwen Code 0.26.9: a message turned away for want of a login, its /auth
	// flow, its signed-out state, no provider, signing in through the
	// browser, and a plan without Qwen Code (the plan's name is a hole:
	// empty, or a name).
	{prog: "qwen", row: "  Not signed in. Run /auth to sign in."},
	{prog: "qwen", row: "  Your Qwen session has expired. Run /auth to sign in again."},
	{prog: "qwen", row: "  Your login credentials are no longer valid. Run /auth to sign in again."},
	{prog: "qwen", row: "  Signed out of Qwen. Use /auth to sign in again."},
	{prog: "qwen", row: "  Signed out of Qwen. Use /auth to sign in with another account."},
	{prog: "qwen", row: "  Use /auth to sign in or configure a model first."},
	{prog: "qwen", row: "  Opening chat.qwen.ai in your browser… Sign in there to connect Qwen Code."},
	{prog: "qwen", row: "  You're signed in with a Free account, which doesn't include Qwen Code. Choose Plus or Pro in your browser; this terminal continues automatically after you subscribe."},
	{prog: "qwen", row: "  You're signed in with a  account, which doesn't include Qwen Code. Choose Plus or Pro in your browser; this terminal continues automatically after you subscribe."},

	{prog: "amp", row: "Would you like to log in to Amp? [(y)es, (n)o]: "},
	{prog: "amp", row: "No API key found. Starting login flow..."},
	{prog: "amp", row: "No API key found. Run `amp login` first."},
	{prog: "amp", row: "Authentication failed. Run `amp login` and try again."},
	{prog: "amp", row: "API key required. Please run `amp login` first."},
	{prog: "amp", row: "API key required for headless mode. Please run `amp login` first."},
	// amp --no-tui signed out prints this with an "Error: " lead; read
	// wherever it lands (above the box, the bottom rows, or a shell screen).
	{prog: "amp", row: "Error: API key required for --no-tui. Please run `amp login` first."},
	{prog: "amp", row: "Session expired and could not be refreshed. Run 'amp login' to authenticate."},
	{prog: "amp", row: "Your session has expired. You need to log in again.", bottom: true},
	{prog: "amp", row: "Access token expired. Run 'amp login' to refresh."},
	{prog: "amp", row: "Invalid or missing API key. Run 'amp login' to authenticate."},
	// Signed in as another account than the one asked for.
	{prog: "amp", row: "The Amp CLI is signed in as dana@example.com, not sam@example.net. Run amp login with that account and try again."},
	{prog: "amp", row: "The Amp CLI is signed in as dana, not acme-ops. Run `amp login` with that account and try again."},
	// Amp 0.0.1796865003.
	{prog: "amp", row: "Not logged in to Amp. Run `amp login` first."},
	{prog: "amp", row: "Sign in to Amp first: amp login"},
	{prog: "amp", row: "No Amp API key found. Run `amp login` first."},
	{prog: "amp", row: "The login code expired. Run `amp login --oauth` again."},

	{prog: "claude", row: " ✢ Opening browser to sign in…"},
	{prog: "claude", row: " Browser didn't open? Use the url below to sign in (c to copy)"},
	{prog: "claude", row: "● OAuth token revoked · Please run /login", notice: true},
	{prog: "claude", row: "● Login expired · Run /login to sign in again, or re-authenticate your Anthropic profile"},
	{prog: "claude", row: "● Not signed in to Claude. Run /login first."},
	{prog: "claude", row: "  ⎿  Failed to authenticate: OAuth token revoked. Please log in again or contact your administrator."},
	{prog: "claude", row: "  ⎿  Failed to authenticate: OAuth session expired and could not be refreshed"},
	{prog: "claude", row: "● Invalid API key · Fix external API key", refused: true},
	// Claude Code 2.1.332 changed its sign-in wording.
	{prog: "claude", row: "  ⎿  Failed to authenticate: OAuth session expired and could not be refreshed. Run `claude auth login` to sign in again"},
	{prog: "claude", row: "  ⎿  Nothing was sent: this session's sign-in is gone, possibly after a /login or /logout in another terminal. To continue here, sign in again to the organization this session began on. Run /login in an interactive session, choose Anthropic Console account, then Sign in with your Console account. If another tool made this sign-in, use that tool. To use another sign-in, start a new session."},
	{prog: "claude", row: "  ⎿  Nothing was sent: this session's sign-in was replaced by one for a different or unknown organization. To continue here, sign in again to the organization this session began on. Run /login in an interactive session, choose Anthropic Console account, then Sign in with your Console account. If another tool made this sign-in, use that tool. To use the new sign-in, start a new session."},
	{prog: "claude", row: "  ⎿  Nothing was sent: the organization of this session's sign-in wasn't known when it began, so there's no way to confirm that the sign-in is unchanged. If this session is interactive, run /login here, choose Anthropic Console account, then Sign in with your Console account, and sign in to the organization it began on. Otherwise sign in again with the tool that made this sign-in, then start a new session."},
	{prog: "claude", row: "  ⎿  You are not signed in to your organization's gateway. Run /login in Claude Code, or run claude auth login --organization-gateway in a terminal."},
	{prog: "claude", row: "  ⎿  Your sign-in to your organization's gateway has ended. Run /login in Claude Code, or run claude auth login --organization-gateway in a terminal."},
	{prog: "claude", row: "  ⎿  The request to renew your sign-in to your organization's gateway was refused. Run /login in Claude Code, or run claude auth login --organization-gateway in a terminal. If the sign-in fails too, ask your administrator."},
	{prog: "claude", row: "  ⎿  Your organization's gateway did not accept your sign-in. Claude Code cannot renew it. Run /login in Claude Code, or run claude auth login --organization-gateway in a terminal."},
	{prog: "claude", row: "  ⎿  Claude Code did not send this request. Your organization sends Claude Code's requests through its gateway, which you aren't signed in to, and /login can't offer that sign-in here."},
	{prog: "claude", row: "  ⎿  Claude Code did not send this request. Your sign-in to your organization's gateway has expired · Run /login to sign in to it again"},
	{prog: "claude", row: "  ⎿  Claude Code did not send this request. Your sign-in to your organization's gateway has expired. Signing in again needs an interactive session: start `claude` in a terminal, run /login and sign in to the gateway. Then run this again."},
	{prog: "claude", row: "  ⎿  Claude Code did not send this request. This session sends its requests to the API provider that came with an organization sign-in, but the session no longer runs under that sign-in. Usually, this is because you signed out or signed in to another account, in this window or in another window. To continue, run /login and choose the organization that your administrators manage in Anthropic's Enterprise Admin Console. If Claude Code still does not send requests, exit and run `claude`. A new session uses the account that you are signed in to now."},
	{prog: "claude", row: "  ⎿  You have an organization sign-in (not a claude.ai login). This computer's managed settings did not name the organization of that sign-in when Claude Code started. So Claude Code uses none of these: that organization's cloud provider, your Anthropic API key, or your claude.ai login. To use a claude.ai login, run /login in an interactive session, or `claude auth login` at your shell prompt. Choose the account or organization that has your Claude subscription. That login replaces the organization sign-in. Or run `claude auth logout`, which signs you out of every account. Then start Claude Code again with your API key, or sign in. Or ask your IT administrator to add the organization to forceLoginOrgUUID in this computer's managed settings, if it isn't there yet. Then start Claude Code again with no API key set, because that setting refuses one."},
	{prog: "claude", row: "  ⎿  The organization sign-in changed while you were signing in to the gateway. Run /login in Claude Code and choose the organization that your administrators manage in Anthropic's Enterprise Admin Console. Then sign in to its gateway."},
	{prog: "claude", row: "  ⎿  By this computer's clock, the token from your organization's identity provider has expired or is about to expire. Check the date and time on this computer. Then sign in again."},
	// Claude Code 2.1.333: a session that cannot go on with the sign-in
	// there is now, and a conversation its organization keeps to itself.
	{prog: "claude", row: "  ⎿  Nothing was sent: this session can't continue on your current sign-in. To continue it here, sign in again with the account or API key it began with. To keep your current sign-in, start a new session"},
	{prog: "claude", row: "  ⎿  Nothing was sent: this session can't continue on your current sign-in. ANTHROPIC_PROFILE or a workload identity sets that sign-in, so a claude.ai login won't take its place. To continue this session, change ANTHROPIC_PROFILE or the workload identity. To keep your current sign-in, start a new session"},
	{prog: "claude", row: "  ⎿  Nothing was sent: this session has held a conversation from an organization whose policy disables using it outside that organization. To go on, you can sign in to that organization with no API key or token set in its place, or restart Claude Code."},
	// Claude Code 2.1.317–318: a login that
	// reached the end of its time, the Cloud gateway's own, and the sign-in
	// step's new words.
	{prog: "claude", row: "● Login reached its time limit · Please run /login", notice: true},
	{prog: "claude", row: "  ⎿  Failed to authenticate: this login reached its time limit"},
	{prog: "claude", row: "  ⎿  Failed to authenticate: this login reached its time limit · Sign in again to continue"},
	{prog: "claude", row: "  ⎿  Failed to authenticate: this login reached its time limit and cannot be renewed. Run `claude auth login` to sign in again, or use `claude setup-token` and set CLAUDE_CODE_OAUTH_TOKEN for unattended jobs"},
	{prog: "claude", row: "  ⎿  Not signed in to the Cloud gateway — run /login."},
	{prog: "claude", row: "  ⎿  Cloud gateway token expired — refresh ANTHROPIC_AUTH_TOKEN and restart."},
	{prog: "claude", row: " ✢ Opening browser to sign in with your Claude account…"},
	// Claude Code 2.1.323 (source): a claude.ai login that expired, and the
	// credential it fell back to without the credit to run on.
	{prog: "claude", row: "● Login expired · Please run /login · Claude Code tried your saved Claude Console API key instead, but it doesn't have enough credit · Or add funds: https://platform.claude.com/settings/billing"},
	{prog: "claude", row: "  ⎿  Login expired · Please run /login · Claude Code tried Acme Corp instead, but it doesn't have enough credit · Or add funds: https://platform.claude.com/settings/billing"},
	// Claude Code 2.1.328 (source): notices led by other words than
	// harnessLoginNotice's, some asking to sign in again.
	{prog: "claude", row: "  ⎿  Your organization has disabled API key authentication · Run /login to sign in with your claude.ai account"},
	{prog: "claude", row: "● Your organization has disabled API key authentication · Sign in again with your claude.ai account"},
	{prog: "claude", row: "● Your organization has disabled API key authentication · Unset ANTHROPIC_API_KEY and run /login to sign in with your claude.ai account"},
	{prog: "claude", row: "● Your organization has disabled API key authentication · Unset ANTHROPIC_API_KEY to use your claude.ai account instead"},
	{prog: "claude", row: "● Your organization has disabled API key authentication · Unset the apiKeyHelper setting and run /login to sign in with your claude.ai account"},
	{prog: "claude", row: "  ⎿  Anthropic profile login expired · Re-authenticate your Anthropic profile"},
	{prog: "claude", row: "  ⎿  This computer's settings require a Console sign-in (forceLoginMethod). Sign in again with a Console account."},
	{prog: "claude", row: "● Claude Code can't use the Anthropic Console sign-in saved on this computer, usually because it isn't for a Console account · Run /login and sign in with a Console account"},
	// Claude Code 2.1.330 (source): the Console rows go on to say where to
	// get an account, or give another way out; a sign-in method not allowed
	// for the organization; a login that could not be saved to the Keychain.
	{prog: "claude", row: "  ⎿  This computer's settings require a Console sign-in (forceLoginMethod). Sign in again with a Console account. To get one, go to https://platform.claude.com or ask your administrator."},
	{prog: "claude", row: "● Claude Code can't use the Anthropic Console sign-in saved on this computer, usually because it isn't for a Console account · Run /login and sign in with a Console account · To get one, go to https://platform.claude.com or ask your administrator"},
	{prog: "claude", row: "● Claude Code can't use the Anthropic Console sign-in saved on this computer, usually because it isn't for a Console account · Run /login and select \"Claude account with subscription\", or set up a Console account at https://platform.claude.com and run /login again, or use an Anthropic API key instead"},
	{prog: "claude", row: "  ⎿  This computer's settings require a different sign-in method (forceLoginMethod), so it can't sign in to your organization."},
	{prog: "claude", row: "  ⎿  Could not refresh your login: can't save to the Keychain · If locked, run security unlock-keychain · In a sandbox, run claude outside it · Otherwise, retry, then /login"},
	{prog: "claude", row: "● Failed to refresh OAuth token: can't save to the Keychain. If locked, run `security unlock-keychain`. If sandboxed, use `claude setup-token`. Otherwise, retry, then `claude auth login`"},
	{prog: "claude", row: "  ⎿  OAuth access token could not be refreshed: can't save to the macOS Keychain. Unlock it, run claude outside any sandbox, retry, or sign in again"},
	{prog: "claude", row: "  ⎿  Teleport requires a Claude account. Run /login and select \"Claude account with subscription\"."},
	{prog: "claude", row: "  ⎿  Could not refresh your login because another Claude Code process is refreshing it · sign in again with /login"},
	{prog: "claude", row: "● Could not refresh your login because another Claude Code process is refreshing it (or exited mid-refresh) · Try again in a minute; if it keeps happening, close other Claude Code windows or sign in again with /login"},
	{prog: "claude", row: "  ⎿  session_stale_relogin: the sign-in on this machine has expired. Sign in again on this machine, then open the session again."},
	{prog: "claude", row: "● my laptop (session_stale_relogin): the sign-in on this machine has expired. Sign in again on this machine, then open the session again."},
	{prog: "claude", row: "● my laptop (untrusted_device): the server no longer accepts this machine's device proof. Sign in again on this machine, then open the session again."},

	// Claude Code 2.1.346 (from its strings, not a recorded screen): a sign-in
	// this machine's managed settings refused, in each of its wordings, and a
	// sign-in that ended.
	{prog: "claude", row: "  ⎿  Login blocked: this machine's managed settings policy could not be satisfied or verified. Run claude auth login from a terminal for details."},
	{prog: "claude", row: "  ⎿  Login blocked: this machine's managed settings policy could not be satisfied or verified; the previous sign-in state could not be confirmed restored and the refused sign-in was revoked. Sign in again: run claude auth login from a terminal for details."},
	{prog: "claude", row: "  ⎿  Login blocked: this machine's managed settings do not permit signing in to the Anthropic API here (allowedProviders), or the policy could not be read. Run claude auth login from a terminal for details."},
	{prog: "claude", row: "  ⎿  Your sign-in ended. Run /login."},
	// Codex 0.177.3 (from its strings): a cloud-backend session's reconnect,
	// which only reopening Codex brings back.
	{prog: "codex", row: "■ Reopen Codex to reconnect the cloud backend."},
	{prog: "gemini", row: "✕ Gemini API key is missing or not configured."},

	{prog: "qwen", row: "  │   Connect with an existing ModelStudio API key                           │"},
	{prog: "qwen", row: "✕ No API key found: set OPENAI_API_KEY or security.auth.apiKey."},
	{prog: "qwen", row: "✕ Qwen OAuth credentials expired. Please use /auth to re-authenticate with qwen-oauth."},
	{prog: "qwen", row: "✕ Refresh token expired or invalid. Please use '/auth' to re-authenticate."},
	{prog: "qwen", row: `✕ [API Error: Invalid API key. Coding Plan API keys start with "sk-sp-". Please check. (Status: 401)]`, refused: true},
	{prog: "qwen", row: `✕ Invalid API key. Pay-as-you-go keys start with "sk-" or "sk-ws-". Token Plan keys ("sk-sp-") need the Token Plan entry instead.`, refused: true},
	{prog: "qwen", row: "✕ Model API authentication failed (HTTP 401). Check the configured provider credentials.", refused: true},

	{prog: "opencode", row: "  ┃  Anthropic API key is missing. Pass it using the 'apiKey' parameter or the ANTHROPIC_API_KEY environment variable."},
	// opencode 1.19.6: its GitLab login lapsed and not renewed, as its service
	// refused it and as it has no token to renew with.
	{prog: "opencode", row: "  ┃  OAuth token refresh failed and no fallback GITLAB_TOKEN environment variable is set. Refresh error: OAuth token exchange failed: 400 Bad Request. Re-authenticate with 'opencode auth login gitlab' or set GITLAB_TOKEN."},
	{prog: "opencode", row: "  ┃  OAuth token refresh failed and no fallback GITLAB_TOKEN environment variable is set. Refresh error: OAuth token has expired and no refresh token is available. Re-authenticate with 'opencode auth login gitlab' or set GITLAB_TOKEN."},
	// opencode 1.19.6 (recorded): its GitLab provider's own words.
	{prog: "opencode", row: "  ┃  GitLab API key is missing. Pass it as the 'apiKey' parameter, set the GITLAB_TOKEN environment variable, or authenticate with 'opencode auth login gitlab'."},
	{prog: "opencode", row: "  ┃  Unauthorized: request was blocked by a gateway or proxy. Your authentication token may be missing or expired — try running `opencode auth login <your provider URL>` to re-authenticate."},

	{prog: "goose", row: "Authentication failed — check your API key. Run `goose configure` to update it."},
	{prog: "goose", row: "Muse Code API key is missing. Sign in again."},
	{prog: "goose", row: "Meta session expired. Sign in to Muse Code again."},
	// goose 1.60.1: its cursor-agent provider not signed in, and a provider
	// with nothing set up, each after the message it was given.
	{prog: "goose", row: "error: Ran into this error: Authentication error: You are not logged in to cursor-agent. Please run 'cursor-agent login' to authenticate first.."},
	{prog: "goose", row: "error: Ran into this error: Provider is not configured."},

	{prog: "crush", row: `Please sign in to Hyper again. You can also run "crush login hyper --force".`},
	{prog: "crush", row: "You are not logged in to any platform.", bottom: true},

	{prog: "cursor-agent", row: "                                               Press any key to log in..."},
	{prog: "cursor-agent", row: " If your browser didn't open, click this link to log in:"},
	{prog: "cursor-agent", row: " Press q to show a QR code to log in from another device"},
	{prog: "cursor-agent", row: "Authentication required. Please run 'cursor-agent login' to authenticate."},
	{prog: "cursor-agent", row: "Error: Authentication required. Please run 'agent login' first, or set CURSOR_API_KEY environment variable."},
	{prog: "cursor-agent", row: "Authentication failed: your Cursor credentials or API key are invalid or expired. If you set CURSOR_API_KEY, check that it is correct, or run `cursor-agent login` to re-authenticate."},
	{prog: "cursor-agent", row: "Your stored authentication is invalid. Please log in again.", bottom: true},
	// Cursor CLI 2026.11.22: a login it can no longer renew.
	{prog: "cursor-agent", row: "Your session could not be refreshed. Please log in again.", bottom: true},
	// Cursor CLI: the same for a session that has ended.
	{prog: "cursor-agent", row: "Your session has ended. Please log in again.", bottom: true},
	{prog: "cursor-agent", row: "⚠ Warning: The provided API key is invalid.", refused: true},
	// Cline 3.0.75 (recorded): a run ended by its service turning the login away.
	{prog: "cline", row: "error: Unauthorized: Please make sure you're using the latest version of Cline and re-authenticate your Cline account. (Request ID: qhnMsMwCWjFDRMhCjggRhNUlKeMgdJCq)", refused: true},

	{prog: "pi", row: " Error: No API key found for the selected model."},
	{prog: "pi", row: " Error: No API key found for anthropic."},
	// pi 1.6.0 (recorded, no account): a provider newer than the list had.
	{prog: "pi", row: " Error: No API key found for qwen-token-plan-individual-cn."},
	{prog: "pi", row: ` Error: Authentication failed for "anthropic". Credentials may have expired or network is unavailable. Run '/login anthropic' to re-authenticate.`},
	{prog: "pi", row: " Error: Your session has expired. Please reauthenticate."},
	// pi 1.9's Google AI Ultra 403 for a token without the scopes it needs
	// (recorded, pi-ultra-scope): the same hint as its 401.
	{prog: "pi", row: " Error: 403 Request had insufficient authentication scopes. Run /login to sign in again.", refused: true},
	{prog: "pi", row: " 403 Request had insufficient authentication scopes. Run /login to sign in again.", refused: true},

	// Sign-in screens' rows (as captured in testdata/harness-screens, or as
	// each CLI's release writes them).
	{prog: "gemini", row: "│   How would you like to authenticate for this project?                       │"},
	{prog: "gemini", row: "│   No authentication method selected.                                         │"},
	{prog: "gemini", row: "Please visit the following URL to authorize the application:"},
	{prog: "gemini", row: "Enter the authorization code:", bottom: true},
	{prog: "gemini", row: "│ Enter Gemini API Key                                                         │"},
	{prog: "qwen", row: "  │ Alibaba ModelStudio · Access Method                                      │"},
	{prog: "qwen", row: "  │ Connect a Provider                                                       │"},
	{prog: "qwen", row: "  │   Manually connect a local server, proxy, or unsupported provider        │"},
	{prog: "qwen", row: "  Finish provider setup"},
	{prog: "qwen", row: "No auth type is selected. Please configure an auth type (e.g. via settings or `--auth-type`) before running in non-interactive mode."},
	{prog: "claude", row: " Select login method:"},
	{prog: "claude", row: " ❯ 1. Claude account with subscription · Pro, Max, Team, or Enterprise"},
	{prog: "claude", row: "   2. Anthropic Console account · API usage billing"},
	{prog: "claude", row: " Paste code here if prompted >"},
	// A sign-in from an organization the machine does not take: the last
	// row of its block, which stays above its input box (2.1.331 dropped
	// the "Please").
	{prog: "claude", row: " Please log in with a permitted organization: claude auth login"},
	{prog: "claude", row: " Log in with a permitted organization: claude auth login"},
	{prog: "goose", row: "error: No provider configured. Run 'goose configure' first."},
	{prog: "goose", row: "Provider is not configured. Run `goose configure` to set it up."},
	{prog: "crush", row: "  To start, let's choose a provider and model."},
	{prog: "crush", row: "  Let's authenticate with Hyper"},
	{prog: "crush", row: "Error: no providers configured - please run 'crush' to set up a provider interactively"},
	{prog: "codex", row: "  Finish signing in via your browser"},
	{prog: "pi", row: "0.0%/0 (auto)                           unknown"},

	// What any CLI may say of its login on its own status rows.
	{prog: "gemini", row: " Authentication required.", bottom: true},
	{prog: "claude", row: "  Authentication required · Sign in again to continue", bottom: true},
	{prog: "claude", row: "  login required — run /login", bottom: true},
	{prog: "claude", row: " Login expired", bottom: true},
	{prog: "claude", row: " Not logged in", bottom: true},
	{prog: "claude", row: " Waiting for authorization… (^C to cancel)", bottom: true},
	{prog: "qwen", row: " Waiting for auth... (Press ESC or CTRL+C to cancel)", bottom: true},
	{prog: "gemini", row: " Waiting for authentication...", bottom: true},
	{prog: "goose", row: "Waiting for authentication callback...", bottom: true},
	{prog: "gemini", row: "Please set an Auth method in your ~/.gemini/settings.json or specify one of the following environment variables before running: GEMINI_API_KEY, GOOGLE_GENAI_USE_VERTEXAI, GOOGLE_GENAI_USE_GCA", bottom: true},
	// Droid run non-interactively ("droid exec") with no login prints one red
	// line and exits: the auth error, wrapped at run time in "Error during
	// droid execution: " (the notice also stands without that wrapper).
	// Recorded signed out in Docker.
	{prog: "droid", row: "Error during droid execution: Authentication failed. Please log in using /login or set a valid FACTORY_API_KEY environment variable."},
}

// loginRowFrame is what sits under a row in these screens: an input box,
// three rows, so a row above it is not among the last few (the CLI's own
// status), and the plain words read there (harnessLoginLines) stay out of it.
const loginRowFrame = "\n────────────────────────\n❯\n────────────────────────"

// loggedOutBy reports whether tail reads, with prog here, as prog unable to
// run for want of a login, or turning away its key.
func loggedOutBy(tail, prog string) bool {
	return harnessProblemIn(tail, prog) || harnessKeyRefusedBy(tail, prog)
}

// screenWith is a screen with rows where the case reads them: above the
// input box, or (bottom) on the last rows, below it.
func (c loginRowCase) screenWith(rows string) string {
	if c.bottom {
		return "● Done with the build." + loginRowFrame + "\n" + rows
	}
	return "● Done with the build.\n" + rows + loginRowFrame
}

// words is the row's text without the marks the CLI draws before it.
func (c loginRowCase) words() string {
	return strings.TrimLeftFunc(c.row, func(r rune) bool { return strings.ContainsRune(" ■●⎿✕✢›⚠│┃", r) })
}

// halves splits the row's words where a terminal would wrap them: at the
// space nearest their middle that does not end a sentence (a row that ends
// one is never read as wrapping onto the next).
func (c loginRowCase) halves() (string, string) {
	w := strings.TrimRight(c.words(), " │")
	best := -1
	for i := 1; i < len(w)-1; i++ {
		if w[i] != ' ' || strings.ContainsAny(w[i-1:i], ".!?") {
			continue
		}
		if best < 0 || abs(i-len(w)/2) < abs(best-len(w)/2) {
			best = i
		}
	}
	return w[:best], w[best+1:]
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// Each CLI's own row is read as it is drawn, and wrapped at the terminal's
// width; with that CLI here, and with no program known.
func TestEachCLIsLoginRowIsRead(t *testing.T) {
	for _, c := range loginRowCases {
		tail := harnessTail(c.screenWith(c.row), harnessRows)
		if c.refused {
			if !harnessKeyRefusedBy(tail, c.prog) {
				t.Errorf("%s: its refused key was not read: %q", c.prog, c.row)
			}
			continue
		}
		for _, prog := range []string{c.prog, ""} {
			if !harnessProblemIn(tail, prog) {
				t.Errorf("%s (as %q): not read as logged out: %q", c.prog, prog, c.row)
			}
		}
		if c.notice {
			continue
		}
		first, second := c.halves()
		lead := c.row[:len(c.row)-len(c.words())]
		wrapped := harnessTail(c.screenWith(lead+first+"\n  "+second), harnessRows)
		if !harnessProblemIn(wrapped, c.prog) {
			t.Errorf("%s: wrapped onto two rows, not read as logged out:\n%s\n  %s", c.prog, lead+first, second)
		}
	}
}

// The same words in an agent's own text are not the CLI: a sentence that
// starts with them and carries on, a quote of them in an answer or on a row
// of its own, and a wrapped row of prose that starts in the middle of them
// or carries on after them.
func TestLoginWordsInAnAgentsOwnTextAreNotALogin(t *testing.T) {
	for _, c := range loginRowCases {
		w := c.words()
		first, second := c.halves()
		lead := c.row[:len(c.row)-len(w)]
		for _, s := range []struct{ what, rows string }{
			{"carries on", strings.TrimRight(c.row, " │") + " — so I changed the setting and it works now."},
			{"quoted in an answer", "● The CLI printed \"" + strings.TrimRight(w, " │") + "\" before the fix."},
			{"quoted on its own row", "  \"" + strings.TrimRight(w, " │") + "\""},
			{"wrapped, from its middle", "● Earlier the tool printed " + first + "\n  " + second + " and then went on."},
			{"wrapped, carrying on", lead + first + "\n  " + second + " and then went on."},
		} {
			// A row whose first half is itself a whole row a CLI draws
			// ("Waiting for authentication" of "… callback...") reads as
			// that row, wrapped or not: nothing on a screen tells them apart.
			if s.what == "wrapped, carrying on" && loggedOutBy(harnessTail(c.screenWith(lead+first), harnessRows), c.prog) {
				t.Logf("%s: %q alone is a whole row: its wrap is not told apart", c.prog, lead+first)
				continue
			}
			tail := harnessTail(c.screenWith(s.rows), harnessRows)
			for _, prog := range []string{c.prog, ""} {
				if loggedOutBy(tail, prog) {
					t.Errorf("%s (as %q), %s: read as logged out:\n%s", c.prog, prog, s.what, s.rows)
				}
			}
		}
	}
	// What the wording a CLI uses elsewhere reads like (Codex's own
	// messages that start with its menu's words, and go on).
	for _, s := range []struct{ prog, row string }{
		{"codex", "■ Sign in with ChatGPT auth; API key auth cannot load remote plugin catalogs"},
		{"codex", "■ Couldn't load local sign-in. Sign in with ChatGPT and retry."},
		{"codex", "  Sign in with ChatGPT"},
		{"pi", " No API key found for the deploy step, so I set it in .env."},
		// The service's words for a key Gemini CLI cannot use, in an
		// answer: not in the JSON of its own error.
		{"gemini", "● The service said: API key not valid. Please pass a valid API key."},
		{"gemini", "  API key not valid. Please pass a valid API key."},
	} {
		if loggedOutBy(harnessTail("● Done.\n"+s.row+loginRowFrame, harnessRows), s.prog) {
			t.Errorf("%s: read as logged out: %q", s.prog, s.row)
		}
	}
}

// On the CLI's own status rows, a server's login (an MCP server's, a
// policy's) is not the agent's: a status line only with what it ends on.
func TestAnotherLoginOnTheStatusRowsIsNotTheAgents(t *testing.T) {
	for _, row := range []string{
		" Authentication required for MCP Server: github",
		" Authentication required for A2A agent: planner",
		" Authentication required for policy limits",
		" Please sign in to the dashboard first",
		" Login required for the staging site",
		" Waiting for authorization from the reviewer",
	} {
		for _, prog := range []string{"claude", "gemini", ""} {
			if loggedOutBy(harnessTail("● Done.\n"+row+"\n❯", harnessRows), prog) {
				t.Errorf("as %q: read as logged out: %q", prog, row)
			}
		}
	}
}

// A row read only on the CLI's own status rows is not one higher up, in the
// conversation.
func TestABottomRowHigherUpIsNotALogin(t *testing.T) {
	for _, c := range loginRowCases {
		if !c.bottom {
			continue
		}
		if loggedOutBy(harnessTail("● Done.\n"+c.row+loginRowFrame, harnessRows), c.prog) {
			t.Errorf("%s: above its input box, read as logged out: %q", c.prog, c.row)
		}
	}
}

// Codex's sign-in menu is its items together: its first, then the next
// below it (its own description between). One numbered item alone is an
// agent's list ("1. Sign in with ChatGPT" in its answer), not the menu.
func TestCodexsLoginMenuIsItsItemsTogether(t *testing.T) {
	menu := "> 1. Sign in with ChatGPT\n     Usage included with Plus, Pro, Business, and Enterprise plans\n" +
		"  2. Sign in with Device Code\n     Sign in from another device with a one-time code\n  3. Provide your own API key"
	if !harnessProblemIn(menu+loginRowFrame, "codex") {
		t.Error("its menu, items together, was not read as logged out")
	}
	for _, answer := range []string{
		"● To get going:\n\n  1. Sign in with ChatGPT\n\n  Then run the tests again.",
		"● Two ways to set it up:\n  1. Provide your own API key\n  2. Ask an admin for one",
		"  3. Provide your own API key",
	} {
		if harnessProblemIn(answer+loginRowFrame, "codex") {
			t.Errorf("an answer's numbered item read as Codex's menu:\n%s", answer)
		}
	}
}

// Codex 0.167.2's other ways to sign in ("3. Sign in another way") are a page
// of their own: its heading, then its first item below it (its own
// description between). The heading alone, a sentence that carries on past
// its words, or an agent's own list under them is not it.
func TestCodexsOtherWaysToSignInAreItsHeadingAndFirstItem(t *testing.T) {
	for _, page := range []string{
		"  Sign in another way\n\n> 1. Use an OpenAI API key\n     Pay for what you use\n\n  2. Use Amazon Bedrock\n     Connect using your AWS credentials\n\n  Press enter to continue\n  Press esc to go back",
		"  Sign in another way\n\n  1. Use an OpenAI API key\n     Pay for what you use\n\n> 2. Use Google Cloud Vertex AI\n     Connect using your Google Cloud credentials",
		"  Sign in another way\n\n> 1. Use Amazon Bedrock\n     Connect using your AWS credentials",
	} {
		if !harnessProblemIn(page+loginRowFrame, "codex") {
			t.Errorf("its page of other ways to sign in was not read as logged out:\n%s", page)
		}
	}
	for _, answer := range []string{
		"  Sign in another way",
		"● Sign in another way if the browser does not open, then run the tests again.\n  1. Use an OpenAI API key",
		"● Sign in another way:\n  1. Use an SSH key\n  2. Ask an admin for a token",
		"  3. Sign in another way\n     Use an API key or another provider",
	} {
		if harnessProblemIn(answer+loginRowFrame, "codex") {
			t.Errorf("read as Codex's page of other ways to sign in:\n%s", answer)
		}
	}
	if harnessProblemIn("  Sign in another way\n\n> 1. Use an OpenAI API key"+loginRowFrame, "claude") {
		t.Error("read as another agent's")
	}
}

// Codex's page asking for an API key is its heading with its ask below it
// ("Paste or type your API key below."; its box under them). The heading
// alone, or a sentence that carries on past its words, is not it.
func TestCodexsAPIKeyPageIsItsHeadingAndItsAsk(t *testing.T) {
	for _, page := range []string{
		"> Use your own OpenAI API key for usage-based billing\n\n  Paste or type your API key below.\n\n╭API key────╮\n│Paste or type your API key│\n╰───────────╯\n  Press enter to save\n  Press esc to go back",
		"> Use your own OpenAI API key for usage-based billing\n\n  Paste or type your API key below.\n\n  Detected OPENAI_API_KEY environment variable.\n  Paste a different key if you prefer to use another account.",
	} {
		if !harnessProblemIn(page+loginRowFrame, "codex") {
			t.Errorf("its page asking for an API key was not read as logged out:\n%s", page)
		}
	}
	for _, answer := range []string{
		"> Use your own OpenAI API key for usage-based billing",
		"● Use your own OpenAI API key for usage-based billing, then the tests run against the real model.\n  Paste or type your API key below.",
		"● Paste or type your API key below.",
	} {
		if harnessProblemIn(answer+loginRowFrame, "codex") {
			t.Errorf("read as Codex's page asking for an API key:\n%s", answer)
		}
	}
	if harnessProblemIn("> Use your own OpenAI API key for usage-based billing\n\n  Paste or type your API key below."+loginRowFrame, "claude") {
		t.Error("read as another agent's")
	}
}

// Factory Droid waiting for its device code is its two rows together: where
// to enter the code (wrapped at the terminal's width), then "Waiting for
// authentication to complete...". Either alone, or the wait's words in a
// sentence that carries on, is not it.
func TestDroidsDeviceCodeWaitIsItsRowsTogether(t *testing.T) {
	for _, wait := range []string{
		"If the link does not open automatically, please visit https://auth.factory.ai/device and enter code JNNV-NCGG to\ncomplete authentication.\nWaiting for authentication to complete...",
		"If the link does not open automatically, please visit https://auth.factory.ai/device and enter code JNNV-NCGG to complete authentication.\n\nWaiting for authentication to complete...",
		"If the link does not open automatically, please visit https://factory.example.com/device and enter\ncode AB12-CD34 to complete authentication.\nWaiting for authentication to complete...",
	} {
		if !harnessProblemIn(wait+loginRowFrame, "droid") {
			t.Errorf("its device-code wait was not read as logged out:\n%s", wait)
		}
	}
	for _, answer := range []string{
		"Waiting for authentication to complete...",
		"If the link does not open automatically, please visit https://auth.factory.ai/device and enter code JNNV-NCGG to complete authentication.",
		"● It said: if the link does not open automatically, please visit https://auth.factory.ai/device and enter code JNNV-NCGG to complete authentication.\n  Waiting for authentication to complete... is all it printed, so I restarted it.",
		"● Waiting for authentication to complete, then the deploy runs.",
	} {
		if harnessProblemIn(answer+loginRowFrame, "droid") {
			t.Errorf("read as Droid's device-code wait:\n%s", answer)
		}
	}
	if harnessProblemIn("If the link does not open automatically, please visit https://auth.factory.ai/device and enter code JNNV-NCGG to complete authentication.\nWaiting for authentication to complete..."+loginRowFrame, "claude") {
		t.Error("read as another agent's")
	}
}

// crush's sign-in screen is its title ("Authenticate with <provider>") with
// the step under it: a device code to copy, or the browser to open; on its
// own screen, or as a dialog with its title in the dialog's top row; or a
// tall dialog's address row with its wait below. The title alone, or the
// same words in an agent's reply, are not it.
func TestCrushsSignInIsItsTitleAndStepTogether(t *testing.T) {
	const device = "\n\n Press enter to copy the code below and open the browser.\n\n\n                        V4EQ-QSZB\n\n Browser not opening? Pay a visit to:\n"
	const browser = "\n\n Press enter to open the browser and authenticate.\n\n Browser not opening? Pay a visit to:\n http://localhost:1455/auth/start\n\n ⡿ Waiting for browser authentication...\n"
	for _, screen := range []string{
		" Authenticate with Hyper" + device + " https://hyper.charm.land/device\n\n ⣾ Verifying...",
		" Authenticate with GitHub Copilot" + device + " https://github.com/login/device\n\n ⡿ Verifying...",
		" Authenticate with ChatGPT" + browser,
		" Authenticate with Grok" + browser,
		" Authenticate with Acme Cloud (EU)" + device + " https://acme.example.com/device\n\n ⡿ Verifying...",
		" Authenticate with the provider" + browser,
		"  │ Authenticate with GitHub Copilot ╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱ │\n  │                                                          │\n  │ Press enter to copy the code below and open the browser. │\n  │                                                          │",
		// A tall dialog's rows under its title: the address, then the wait.
		"  │                                                          │\n  │ Browser not opening? Pay a visit to:                     │\n  │ https://github.com/login/device                          │\n  │                                                          │\n  │ ⣷ Verifying...                                           │",
		" Browser not opening? Pay a visit to:\n http://127.0.0.1:42515/auth/start\n\n ⡿ Waiting for browser authentication...",
		// Its older title, still read alone.
		"  Let's authenticate with Hyper",
	} {
		for _, prog := range []string{"crush", ""} {
			if !harnessProblemIn(screen+"\n\n enter copy & open • esc cancel • c copy code …", prog) {
				t.Errorf("(as %q) its sign-in screen was not read as logged out:\n%s", prog, screen)
			}
		}
	}
	for _, answer := range []string{
		" Authenticate with Hyper",
		" Authenticate with GitHub Copilot",
		"● Authenticate with GitHub first, then push the branch.",
		"● Authenticate with GitHub\n  Then press enter to copy the code below and open the browser.",
		"  Authenticate with GitHub, it said.\n\n  Press enter to copy the code below and open the browser.",
		"● It showed:\n  \"Authenticate with Hyper\"\n  \"Press enter to copy the code below and open the browser.\"",
		"  1. Authenticate with GitHub\n  2. Press enter to copy the code below and open the browser.",
		" Press enter to copy the code below and open the browser.\n\n                        V4EQ-QSZB",
		" Browser not opening? Pay a visit to:\n https://github.com/login/device",
		"● Browser not opening? Pay a visit to: the docs. Verifying the fix now.",
		"  Browser not opening? Pay a visit to: the settings page.\n  Verifying...",
	} {
		for _, prog := range []string{"crush", ""} {
			if harnessProblemIn("● Done.\n"+answer+loginRowFrame, prog) {
				t.Errorf("(as %q) read as crush's sign-in screen:\n%s", prog, answer)
			}
		}
	}
}

// Codex 0.167.0's device-code steps are its only together: the first, then
// the second within the next few rows (the link between them). An agent's
// own numbered list that starts with the first step's words is not it.
func TestCodexsDeviceCodeStepsAreItsTogether(t *testing.T) {
	steps := "  Preparing device code login\n\n  1. Open this link in your browser and sign in\n     https://auth.openai.com/device?user_code=ABCD-EFGH\n\n  2. Enter this one-time code after you are signed in\n     ABCD-EFGH"
	if !harnessProblemIn(steps+loginRowFrame, "codex") {
		t.Error("its device-code steps, together, were not read as logged out")
	}
	for _, answer := range []string{
		"● To get the token:\n  1. Open this link in your browser and sign in\n  2. Copy the key into .env\n  3. Run the tests again.",
		"  2. Enter this one-time code after you are signed in",
	} {
		if harnessProblemIn(answer+loginRowFrame, "codex") {
			t.Errorf("an answer's numbered step read as Codex's device-code login:\n%s", answer)
		}
	}
}

// Antigravity's "You are currently not signed in." is its screen's only after
// its heading's words: alone, it is a sentence anyone may write.
func TestAntigravitysLoginHeadingIsItsOnlyWhole(t *testing.T) {
	if harnessProblemIn("● Done.\n You are currently not signed in."+loginRowFrame, "agy") {
		t.Error("the words alone read as its sign-in screen")
	}
}

// Antigravity's code step and its failed code, and Kiro's login steps, are
// theirs only with the row each draws below: the first row alone, or carried
// on in an agent's words, is a sentence anyone may write.
func TestAgyAndKiroSignInStepsAreTheirsOnlyTogether(t *testing.T) {
	for _, c := range []struct{ prog, rows string }{
		{"agy", " If you aren't automatically redirected, paste the authorization code below:"},
		{"agy", " If you aren't automatically redirected, paste the authorization code below:\n I did that and it worked."},
		{"agy", ` Got an error: token exchange failed: oauth2: "invalid_grant" "Bad Request"`},
		{"agy", " Got an error: token exchange failed: so I signed in again.\n Press any key to go back to the menu, it said."},
		{"kiro", "  You are not logged in. Login now?"},
		{"kiro", "  You are not logged in. Login now? I answered no.\n  Yes, that was the prompt."},
		{"kiro", " Select login method in the settings, it said."},
		{"kiro", " Select login method in the settings file, then restart."},
		{"kiro", "Confirm the following code in the browser"},
		{"kiro", "Confirm the following code in the browser, then come back.\nCode: ABCD-EFGH is what it showed."},
	} {
		for _, prog := range []string{c.prog, ""} {
			if harnessProblemIn("● Done.\n"+c.rows+loginRowFrame, prog) {
				t.Errorf("%s (as %q): read as signed out:\n%s", c.prog, prog, c.rows)
			}
		}
	}
	// And another CLI's session showing these screens (a tool's output) is
	// not that CLI signed out.
	// (Kiro's "Select login method" is also Claude Code's own menu heading,
	// read as Claude's already: that screen is left out here.)
	for _, f := range []string{"agy-code", "agy-badcode", "kiro-login", "kiro-device"} {
		raw, err := os.ReadFile(filepath.Join("testdata", "harness-screens", f+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		if harnessProblemIn(harnessTail(string(raw), harnessRows), "claude") {
			t.Errorf("%s: read as Claude Code signed out", f)
		}
	}
}

// What an agent writes that reads like a CLI's login lines and is not: a
// code block or a table quoting Claude Code's, two sentences on two rows,
// rows of two paragraphs, a CLI's plain words with neither its mark nor a
// place on its status rows, and a word in pi's that is no provider of pi's.
func TestAnAgentsOwnTextIsNotALoginAfterAll(t *testing.T) {
	for _, c := range []struct{ name, prog, screen string }{
		{"a code block quoting Claude Code", "claude", "● Here is what it prints:\n\n      Not signed in to Claude. Run /login first.\n\n  That is the old build."},
		{"two sentences on two rows", "claude", "● It said:\n  Not signed in to Claude.\n  Run /login first.\n  So I signed in."},
		{"a table's cell", "claude", "  │ Not signed in to Claude. Run /login first. │ old build │"},
		{"a box's one cell", "claude", "  │ Not signed in to Claude. Run /login first. │"},
		{"Claude's words on a row of their own, no mark", "claude", "  Failed to authenticate: OAuth session expired and could not be refreshed"},
		{"a row and the next paragraph's", "codex", "■ Your access token could not be refreshed because your refresh token\n\nhas expired. Please log out and sign in again."},
		{"Amp's two sentences on two rows", "amp", "● Authentication failed.\n  Run amp login and try again."},
		{"Amp's plain words in an answer", "amp", "  Your session has expired. You need to log in again."},
		{"Cursor's plain words in an answer", "cursor-agent", "  Your stored authentication is invalid. Please log in again."},
		{"Cursor's newer plain words in an answer", "cursor-agent", "  Your session could not be refreshed. Please log in again."},
		{"Cursor's ended session in an answer", "cursor-agent", "  Your session has ended. Please log in again."},
		{"Crush's plain words in an answer", "crush", "  You are not logged in to any platform"},
		{"Qwen's words with no mark of its own", "qwen", "  Refresh token expired or invalid. Please use /auth to re-authenticate."},
		{"Codex's words with no mark of its own", "codex", "  Your session has expired. Please reauthenticate."},
		{"Codex's gateway words with no mark of its own", "codex", "  Gateway sign-in required. Choose Sign in or Reconnect, then retry your request"},
		{"Codex's gateway words quoted in an answer", "codex", "• It said: Gateway sign-in required. Choose Sign in or Reconnect, then retry your request"},
		{"pi's words with no Error: of its own", "pi", "  Your session has expired. Please reauthenticate."},
		{"pi naming no provider of its own", "pi", " Error: No API key found for staging-server"},
		// opencode 1.19.6's GitLab words carried on, and Cline's menu and
		// sign-in rows each without the row that makes them the screen.
		{"OpenCode's GitLab key notice carried on", "opencode", "  ┃  GitLab API key is missing. Pass it as the 'apiKey' parameter, set the GITLAB_TOKEN environment variable, or authenticate with 'opencode auth login gitlab' and then rerun the job."},
		{"OpenCode's lapsed GitLab login with a refresh error of another's making", "opencode", "  ┃  OAuth token refresh failed and no fallback GITLAB_TOKEN environment variable is set. Refresh error: see the notes in the wiki for what I tried next. Re-authenticate with 'opencode auth login gitlab' or set GITLAB_TOKEN."},
		{"Cline's welcome alone, in an answer", "cline", "  Welcome to Cline\n  is the heading the docs open with."},
		{"a device address with nothing waiting under it", "cline", "  https://authkit.cline.bot/device?user_code=ABCD-EFGH\n  was the address in the log."},
		{"pi naming something that only starts as a provider of its own", "pi", " Error: No API key found for qwen-token-plan-individual-cn-staging"},
	} {
		for _, prog := range []string{c.prog, ""} {
			if loggedOutBy(c.screen+loginRowFrame, prog) {
				t.Errorf("%s (as %q): read as logged out:\n%s", c.name, prog, c.screen)
			}
		}
	}
	// On the status rows: words that open what follows (a list, a form).
	for _, c := range []struct{ prog, screen string }{
		{"agy", "● Done." + loginRowFrame + "\n Sign in required:"},
		{"claude", "● Done." + loginRowFrame + "\n Login expired:"},
		// Cursor's ended session, carried on; and higher up, rows of output
		// under it.
		{"cursor-agent", "● Done." + loginRowFrame + "\nYour session has ended. Please log in again to see the rest of your history."},
		{"cursor-agent", "● Done." + loginRowFrame + "\nYour session has ended. Please log in again.\nRetrying the request\nFetched 12 files\nWrote the summary\nAll done"},
	} {
		if loggedOutBy(c.screen, c.prog) {
			t.Errorf("%s: read as logged out:\n%s", c.prog, c.screen)
		}
	}
	// Through what the probe reads: a paragraph's end kept, so a row is not
	// read with the next paragraph's.
	a := &Agent{}
	screen := "■ Your access token could not be refreshed because your refresh token\n\nhas expired. Please log out and sign in again." + loginRowFrame
	a.noteHarnessHealth(screen, "codex", false)
	a.noteHarnessHealth(screen, "codex", false)
	if a.harnessDown() {
		t.Error("two paragraphs, read through the probe's tail, were read as one notice")
	}
}

// A server's login on the status rows does not hide the agent's own: each
// row is read for itself.
func TestAServersLoginDoesNotHideTheAgentsOwn(t *testing.T) {
	screen := "● Done." + loginRowFrame + "\n Authentication required for MCP Server: github\n Authentication required."
	for _, prog := range []string{"gemini", ""} {
		if !harnessProblemIn(screen, prog) {
			t.Errorf("as %q: the agent's own \"Authentication required.\" was missed", prog)
		}
	}
}

// A screen's worth of rows, many times over: reading it costs no more than
// the rows it has, and a row too long to be a notice is not read as one.
func BenchmarkHarnessLoginRowsOnAHugeTail(b *testing.B) {
	tail := strings.Repeat("● The build passed; the deploy step signs in to the registry and pushes the image, then waits.\n\n", 400) +
		strings.Repeat("x", 20000) + loginRowFrame
	for _, prog := range []string{"opencode", ""} {
		b.Run("as "+prog, func(b *testing.B) {
			for b.Loop() {
				harnessProblemIn(tail, prog)
			}
		})
	}
}

// A Claude Code session at work, a message typed into its input box that
// quotes a CLI's login wording, wrapped, its last row the quote alone — the
// screen of a working session once read as logged out, and what was sent to it held
// (its words changed; its rows, its spacing and how they run together as
// Claude Code draws them, as they were).
const quotingLoginWordsScreen = `BothPRsalsocatchrealnoticesthatmainmissed.Theauthorshipandwordingarefine.

✻Brewedfor4m54s·done5:03PM

──────────────────────────────────────────────────────────────────────────────────────────────────────────
❯ Onemoreforthereview:thefollow-upturnstheremainingloginpatternsintowholerows.Notethechange:
  "AuthenticationrequiredforMCPServer/A2A/policy"nolongerreadsasloggedout.Checkthatitcan'thidetheagent'sown
  "Authenticationrequired".
──────────────────────────────────────────────────────────────────────────────────────────────────────────
⏵⏵bypasspermissionson (shift+tabtocycle)✔Updateinstalled·Restarttoupdate`

func TestAMessageQuotingLoginWordsIsNotALogin(t *testing.T) {
	for _, s := range []string{quotingLoginWordsScreen, strings.ReplaceAll(quotingLoginWordsScreen, `"Authenticationrequired".`, `Authenticationrequired.`)} {
		for _, prog := range []string{"claude", ""} {
			if harnessProblemIn(harnessTail(s, harnessRows), prog) || harnessProblemIn(harnessHealthTail(s, harnessRows), prog) {
				t.Errorf("as %q: a message at the prompt quoting login words read as logged out:\n%s", prog, s)
			}
		}
		a := &Agent{}
		a.noteHarnessHealth(s, "claude", false)
		a.noteHarnessHealth(s, "claude", false)
		if a.harnessDown() {
			t.Error("the session was marked logged out")
		}
	}
}

// What a CLI's status rows say of its login in words that drift from one
// version to the next, and what an agent's answer says in the same words.
func TestLoginStatusWordingAndAnAnswersRows(t *testing.T) {
	box := "\n────\n❯ \n────\n"
	for _, c := range []struct {
		name, prog, tail string
		want             bool
	}{
		{"its own \"Authentication required.\"", "gemini", "answer" + box + " Authentication required.", true},
		{"\"Authentication required · Sign in again to continue\"", "claude", "answer" + box + "  Authentication required · Sign in again to continue", true},
		{"\"Authentication required. Run /login\"", "claude", "answer" + box + "  Authentication required. Run /login", true},
		{"\"Authentication required (press Enter to sign in)\"", "gemini", "answer" + box + " Authentication required (press Enter to sign in)", true},
		{"\"Authentication required: run /auth\"", "qwen", "answer" + box + " Authentication required: run /auth", true},
		{"\"Authentication required - please sign in\"", "gemini", "answer" + box + " Authentication required - please sign in", true},
		{"its status with a hint after it on the row", "claude", "answer" + box + "  Authentication required · Sign in again to continue      ? for shortcuts", true},
		{"its status wrapped onto two rows", "claude", "answer" + box + "  Authentication required · Sign in again\n  to continue", true},
		{"\"Not logged in · Run /login\" alone", "gemini", "answer" + box + " Not logged in · Run /login", true},
		{"\"Login expired. Please run /login\", no program known", "", "answer" + box + " Login expired. Please run /login", true},
		{"Claude Code's menu with another plan", "claude", " Select login method:\n\n ❯ 1. Claude account with subscription · Pro, Max, Team, Enterprise, or Free\n   2. Anthropic Console account · API usage billing\n", true},
		{"the menu's item alone, another plan", "claude", "answer\n ❯ 1. Claude account with subscription · Pro, Max, Team, Enterprise, or Free" + box, true},
		{"its own notice, led by ●", "claude", "answer" + box + "● Authentication required · Sign in again to continue", true},
		{"an MCP server's login", "gemini", "answer" + box + " Authentication required for MCP Server: github", false},
		{"an A2A agent's login", "gemini", "answer" + box + " Authentication required for A2A agent: planner", false},
		{"an answer's last row \"Authentication required.\"", "claude", "● The staging API returned 401:\n  Authentication required.", false},
		{"an answer's last row \"Not logged in\"", "claude", "● Checked the dashboard session. Result:\n  Not logged in", false},
		// Codex's and Gemini CLI's answers start with their own marks (review).
		{"Codex's answer (•), its last row \"Login required: …\"", "codex", "• I checked the CI logs. The registry step failed:\n  Login required: run docker login with the bot token.", false},
		{"the same, no program known", "", "• I checked the CI logs. The registry step failed:\n  Login required: run docker login with the bot token.", false},
		{"Gemini CLI's answer (✦), its last row \"Authentication required.\"", "gemini", "✦ The staging API answered 401:\n  Authentication required.", false},
		{"a tool's output's last row", "claude", "  ⎿  Fetched https://staging.example.com/api\n     Authentication required.", false},
		{"a person's text at the prompt", "claude", "────\n❯ why does it say\n  Authentication required.\n────", false},
		{"what an agent goes on to write", "gemini", "answer" + box + " Authentication required: run the tests again and it works", false},
		{"Droid's state carried on in an answer", "droid", "● It printed that this Droid is not signed in, and I went on with the next file.\n", false},
		{"a bundle label of Droid's, never recorded on a screen, ending an answer", "droid", "● It said:\n  This Droid is not signed in\n", false},
		{"Droid's login sentence in an answer, no menu under it", "droid", "● Please login with your Factory account to continue.\n  Then run droid again and the tests pass.\n", false},
		{"Droid's Italian login sentence in an answer, no menu under it", "droid", "● Accedi con il tuo account Factory per continuare.\n  Poi riavvia droid e i test passano.\n", false},
		{"Droid's Japanese login sentence alone", "droid", "Factory アカウントでログインしてください。\n\n次にテストを実行します。\n", false},
		{"Droid's Chinese device sentence, no waiting row under it", "droid", "如果链接未自动打开，请访问 https://auth.factory.ai/device?user_code=ABCD-EFGH 并输入代码 ABCD-EFGH 以完成认证。\n然后我继续下一个文件。\n", false},
		{"Droid's Korean waiting row alone", "droid", "인증 완료 대기 중...\n", false},
		{"Antigravity's ask for the code in an answer, nothing of its page under it", "agy", "If you aren't automatically redirected, paste the authorization code below:\nThat is what the page said, so I pasted it.\n", false},
		{"Antigravity's SSH ask in an answer, nothing of its page under it", "agy", "After authenticating, copy the code displayed in the browser and paste it below:\nI did that and it went on.\n", false},
		{"Antigravity's footer alone", "agy", "answer\n\n  shift+up/down Navigate\n", false},
		{"Antigravity's ask for the code with a message typed under it and its footer", "agy", " If you aren't automatically redirected, paste the authorization code below:\n\n run the tests\n\n  shift+up/down Navigate\n", true},
		{"Codex's IdP row carried on in an answer", "codex", "● The server said enterprise IdP session has no refresh token; sign in again, so I stopped.\n› ", false},
		{"Codex's refresh-token row carried on", "codex", "■ Codex account has no refresh token; sign in again once the build finishes\n› ", false},
		{"Codex's refresh-token row quoted", "codex", "• I saw \"Codex account has no refresh token; sign in again\" in the log\n› ", false},
		// Claude Code 2.1.319: a claude.ai login that ended while another
		// login profile pays for the usage: the session goes on, and the
		// footer and its warning only say so; not a login wanted.
		{"Claude Code's footer after a claude.ai login ended, usage billed elsewhere", "claude", "answer" + box + "  claude.ai login ended · usage now billed to Acme Corp · /login to sign in", false},
		{"Claude Code's warning of the same", "claude", "  Warning: the claude.ai login on this machine has ended. This run uses the sign-in from ant auth login instead, and its usage is billed to Acme Corp. Run claude auth login to sign in again, or claude auth logout to remove the ended login and keep that sign-in without this warning." + box, false},
		// Claude Code 2.1.323: its login expired and the credential it fell
		// back to without credit, wrapped; quoted, and carried on.
		{"Claude Code's expired login, its fallback without credit, wrapped", "claude", "● Login expired · Please run /login · Claude Code tried your saved Claude Console API key instead, but it\n  doesn't have enough credit · Or add funds: https://platform.claude.com/settings/billing" + box, true},
		{"the same quoted mid-sentence", "claude", "● Its screen said \"Login expired · Please run /login · Claude Code tried your saved Claude Console API key instead, but it doesn't have enough credit\", so I waited" + box, false},
		{"the same carried on", "claude", "● Login expired · Please run /login · Claude Code tried the key instead, but it doesn't have enough credit · Or add funds: https://platform.claude.com/settings/billing, which I did, and the build is green" + box, false},
		// Claude Code 2.1.328: its new sign-in notices on their own row, and
		// each carried on or quoted in an agent's answer.
		{"Claude Code's disabled API key notice", "claude", "answer\n  ⎿  Your organization has disabled API key authentication · Run /login to sign in with your claude.ai account" + box, true},
		{"the same carried on", "claude", "● Your organization has disabled API key authentication · Run /login to sign in with your claude.ai account, so I switched to your subscription and continued." + box, false},
		{"Claude Code's expired profile login", "claude", "answer\n  ⎿  Anthropic profile login expired · Re-authenticate your Anthropic profile" + box, true},
		{"the same carried on", "claude", "● The banner said Anthropic profile login expired · Re-authenticate your Anthropic profile, so I re-authenticated and the run continued." + box, false},
		{"Claude Code's Console sign-in wanted", "claude", "answer\n  ⎿  This computer's settings require a Console sign-in (forceLoginMethod). Sign in again with a Console account." + box, true},
		{"the same quoted", "claude", "● It reported \"require a Console sign-in (forceLoginMethod)\" so I asked you to sign in, then kept going." + box, false},
		// Claude Code 2.1.330: the same rows as it words them now, and each
		// carried on in an agent's answer.
		{"Claude Code 2.1.330's Console sign-in wanted", "claude", "answer\n  ⎿  This computer's settings require a Console sign-in (forceLoginMethod). Sign in again with a Console account. To get one, go to https://platform.claude.com or ask your administrator." + box, true},
		{"the same carried on", "claude", "● This computer's settings require a Console sign-in (forceLoginMethod). Sign in again with a Console account. To get one, go to https://platform.claude.com or ask your administrator, which I have noted for you." + box, false},
		{"Claude Code 2.1.330's saved Console sign-in", "claude", "answer\n  ⎿  Claude Code can't use the Anthropic Console sign-in saved on this computer, usually because it isn't for a Console account · Run /login and sign in with a Console account · To get one, go to https://platform.claude.com or ask your administrator" + box, true},
		{"the same carried on", "claude", "● Claude Code can't use the Anthropic Console sign-in saved on this computer, usually because it isn't for a Console account · Run /login and sign in with a Console account · To get one, go to https://platform.claude.com or ask your administrator about the team plan first." + box, false},
		{"Claude Code 2.1.330's sign-in method not allowed", "claude", "answer\n  ⎿  This computer's settings require a different sign-in method (forceLoginMethod), so it can't sign in to your organization." + box, true},
		{"the same carried on", "claude", "● This computer's settings require a different sign-in method (forceLoginMethod), so it can't sign in to your organization until IT changes the policy, they said." + box, false},
		{"Claude Code 2.1.330's Keychain refusal", "claude", "answer\n  ⎿  Could not refresh your login: can't save to the Keychain · If locked, run security unlock-keychain · In a sandbox, run claude outside it · Otherwise, retry, then /login" + box, true},
		{"the same carried on", "claude", "● Could not refresh your login: can't save to the Keychain · If locked, run security unlock-keychain · In a sandbox, run claude outside it · Otherwise, retry, then /login is what the docs say to do." + box, false},
		{"Claude Code's Teleport sign-in", "claude", "answer\n  ⎿  Teleport requires a Claude account. Run /login and select \"Claude account with subscription\"." + box, true},
		{"the same carried on", "claude", "● Teleport requires a Claude account. Run /login and select \"Claude account with subscription\", done, resuming." + box, false},
		// Not a sign-in: a file sent to a connector, refused (the tool call.s
		// result); Claude Code.s own login is fine and it goes on.
		{"a connector upload refused", "claude", "● Sending the report.\n  ⎿  Your sign-in wasn't accepted. Run /login, then try again." + box, false},
		{"the same as the last row", "claude", "answer\n  ⎿  Your sign-in wasn't accepted. Run /login, then try again." + box, false},
		{"Claude Code's login refresh held by another process", "claude", "answer\n  ⎿  Could not refresh your login because another Claude Code process is refreshing it · sign in again with /login" + box, true},
		{"the same carried on", "claude", "● Could not refresh your login because another Claude Code process is refreshing it, so I waited a minute and it recovered." + box, false},
		{"Remote Control's expired sign-in", "claude", "answer\n  ⎿  session_stale_relogin: the sign-in on this machine has expired. Sign in again on this machine, then open the session again." + box, true},
		{"the same carried on", "claude", "● It hit session_stale_relogin: the sign-in on this machine has expired, and after you signed in again it reopened fine." + box, false},
		// Qwen Code 0.26.9: rows that say the session is fine, and its
		// notices quoted or carried on in an agent's own words.
		{"Qwen's models that would not load, signed in", "qwen", "answer" + box + "  Could not load models. Your account is still signed in. Please try again.", false},
		{"Qwen signed in", "qwen", "answer" + box + "  Signed in successfully", false},
		{"Qwen signed in as", "qwen", "answer" + box + "  Signed in as someone@example.com", false},
		{"a Qwen command for subscribers only", "qwen", "answer" + box + "  This command is only available with Qwen Subscription login. Use /auth to sign in to Qwen Subscription.", false},
		{"Qwen's notice in an answer's words", "qwen", "● The docs say: not signed in. Run /auth to sign in, then try again." + box, false},
		{"Qwen's notice quoted", "qwen", "  \"Your Qwen session has expired. Run /auth to sign in again.\" is what it printed." + box, false},
	} {
		if got := harnessProblemIn(c.tail, c.prog); got != c.want {
			t.Errorf("%s (as %q): logged out %v, want %v:\n%s", c.name, c.prog, got, c.want, c.tail)
		}
	}
}

// A status line's "what to do" is only its command or its sign-in words, to
// the row's end: an agent's sentence that starts as one and goes on, as the
// bottom row or right above a bare prompt, is not a login (review).
func TestLoginStatusHowToEndsTheRow(t *testing.T) {
	const notice = "Login expired · Please run /login"
	for _, tail := range []string{
		" so I paused the deploy.",
		", then retry.",
		" so I paused the deploy and will pick the work up again after lunch.",
	} {
		for _, glyph := range []string{"", "● ", "  ⎿  ", "• "} {
			for _, screen := range []string{glyph + notice + tail, glyph + notice + tail + "\n\n❯ "} {
				for _, prog := range []string{"claude", "codex", ""} {
					if harnessProblemIn(screen, prog) {
						t.Errorf("as %q: read as logged out: %q", prog, screen)
					}
				}
			}
		}
	}
	for _, row := range []string{
		" Login expired · Please run /login",
		" Login expired. Please run /login.",
		" Login required · run `codex login`",
		" Not logged in. Run `agent login` first.",
		" Not logged in. Run `cursor-agent login` first.",
		" Not logged in · Run /login to sign in again",
		" Authentication required: use /auth",
		" Authentication required · Please re-authenticate",
		" Authentication required · Sign in again to continue      ? for shortcuts",
		" Authentication required (press Enter to sign in)",
	} {
		for _, prog := range []string{"claude", "cursor-agent", ""} {
			for _, screen := range []string{row, "● Done.\n────\n❯ \n────\n" + row} {
				if !harnessProblemIn(screen, prog) {
					t.Errorf("as %q: its status row not read as logged out: %q", prog, screen)
				}
			}
		}
	}
	// A command's "first" ends the row too; what goes on after it does not.
	for _, prog := range []string{"codex", "cursor-agent", ""} {
		if screen := " Login required · run `codex login` first, then retry"; harnessProblemIn(screen, prog) {
			t.Errorf("as %q: read as logged out: %q", prog, screen)
		}
	}
}

// Codex 0.170.0 signing in to a provider's gateway: its two steps together,
// the first then the second a few rows below (the link between them), or its
// heading with the first step under it. Recorded in Docker, 2026-11-18. One
// step alone, or an agent's own list that starts with its words, is not it.
func TestCodexsGatewaySignInIsItsStepsTogether(t *testing.T) {
	screen := "  Sign in to your gateway\n\n  1. Open this link in a browser\n\n  http://127.0.0.1:8765/activate\n\n  2. Enter this one-time code when prompted\n\n  ABCD-EFGH\n\n  Continue only if you started this login in Codex. If a website or another person gave you this code, cancel.\n\n  Press esc to cancel"
	for _, page := range []string{
		screen,
		"  1. Open this link in a browser\n\n  http://127.0.0.1:8765/activate\n\n  2. Enter this one-time code when prompted\n\n  ABCD-EFGH",
		"  Sign in to your gateway\n\n  1. Open this link in a browser\n\n  http://127.0.0.1:8765/activate",
	} {
		if !harnessProblemIn(page+loginRowFrame, "codex") {
			t.Errorf("its gateway sign-in was not read as logged out:\n%s", page)
		}
	}
	for _, answer := range []string{
		"  Sign in to your gateway",
		"  1. Open this link in a browser",
		"  2. Enter this one-time code when prompted",
		"● To check the page:\n  1. Open this link in a browser\n  2. Click the second tab\n  3. Run the tests again.",
		"● Sign in to your gateway first, then retry.\n  1. Open this link in a browser",
		"  1. Open this link in a browser and check the header.\n  2. Enter this one-time code when prompted, it said.",
	} {
		if harnessProblemIn(answer+loginRowFrame, "codex") {
			t.Errorf("read as Codex's gateway sign-in:\n%s", answer)
		}
	}
	if harnessProblemIn(screen+loginRowFrame, "claude") {
		t.Error("read as another agent's")
	}
}

// Codex 0.170.0's Amazon Bedrock setup pages ("3. Sign in another way",
// then "2. Use Amazon Bedrock"): its welcome with the page's heading below
// it, on each of them. Recorded in Docker, 2026-11-18. The heading alone,
// or the welcome alone, is not it.
func TestCodexsBedrockSetupIsItsWelcomeAndHeading(t *testing.T) {
	const welcome = "  Welcome to Codex, OpenAI's command-line coding agent\n\n"
	for _, page := range []string{
		welcome + "> Set up Amazon Bedrock\n\n  Enter the name of your AWS profile.\n\n  AWS profile:\n\n  Press enter to continue\n  Press esc to go back",
		welcome + "> Set up Amazon Bedrock\n\n  No AWS credentials found.\n  Choose how you authenticate with AWS.\n\n> 1. AWS profile\n     Use AWS SSO or a named profile\n  2. AWS access keys\n     Enter an access key ID and secret access key\n  3. Environment variables\n     Use AWS credentials exported in your shell\n  4. Bedrock API key\n     Enter a Bedrock API key\n\n  Press enter to continue\n  Press esc to go back",
		welcome + "> Set up Amazon Bedrock\n\n  Export AWS credentials, then run `codex --no-daemon` in that shell.\n  Setup guide: https://learn.chatgpt.com/docs/amazon-bedrock\n\n> 1. Choose another sign-in method",
		welcome + "> Set up Amazon Bedrock\n\n  Enter your Amazon Bedrock API key.\n\n  Bedrock API key:",
	} {
		if !harnessProblemIn(page+loginRowFrame, "codex") {
			t.Errorf("its Bedrock setup was not read as logged out:\n%s", page)
		}
	}
	for _, answer := range []string{
		"> Set up Amazon Bedrock\n\n  Enter your Amazon Bedrock API key.",
		"  Welcome to Codex, OpenAI's command-line coding agent",
		"● Set up Amazon Bedrock before the deploy, then rerun it.",
		"● Welcome to Codex, OpenAI's command-line coding agent, is what it prints first.\n  Set up Amazon Bedrock",
	} {
		if harnessProblemIn(answer+loginRowFrame, "codex") {
			t.Errorf("read as Codex's Bedrock setup:\n%s", answer)
		}
	}
	if harnessProblemIn(welcome+"> Set up Amazon Bedrock"+loginRowFrame, "claude") {
		t.Error("read as another agent's")
	}
}

// Claude Code 2.1.331 changed its organization sign-in wording: the last row
// of the block lost its "Please". Both wordings are its status row: on its
// own, above the input box, and as the last row of the whole block. A
// sentence that starts with the words and carries on, or quotes them, is an
// agent's own text.
func TestClaudesOrganizationSignInRowInBothWordings(t *testing.T) {
	for _, row := range []string{
		" Log in with a permitted organization: claude auth login",
		" Please log in with a permitted organization: claude auth login",
	} {
		for name, screen := range map[string]string{
			"on its own":              row,
			"above the box":           row + "\n────────\n❯ \n────────",
			"the whole block":         " Your authentication token belongs to organization 11111111-aaaa,\n but this machine requires 22222222-bbbb.\n" + row,
			"the block above the box": "● Done.\n\n Your authentication token belongs to organization 11111111-aaaa,\n but this machine requires 22222222-bbbb.\n" + row + "\n────────\n❯ \n────────",
		} {
			for _, prog := range []string{"claude", ""} {
				if !harnessProblemIn(screen, prog) {
					t.Errorf("%s, as %q: not read as a sign-in problem:\n%s", name, prog, screen)
				}
			}
		}
	}
	for _, row := range []string{
		"● Log in with a permitted organization: claude auth login, then rerun the deploy.",
		"  Log in with a permitted organization: claude auth login so the build can go on",
		"● It printed \"Log in with a permitted organization: claude auth login\" and stopped.",
		"● Please log in with a permitted organization: claude auth login, then rerun the deploy.",
	} {
		for _, screen := range []string{row, row + "\n\n❯ ", "● Done.\n" + row + "\n────────\n❯ \n────────"} {
			for _, prog := range []string{"claude", ""} {
				if harnessProblemIn(screen, prog) {
					t.Errorf("as %q: an agent's sentence read as a sign-in problem:\n%s", prog, screen)
				}
			}
		}
	}
}

// Claude Code 2.1.332's long sign-in notices as a terminal draws them, over
// several rows; and what is not one: an agent quoting their words in a
// sentence or going on after them, and its notices that are no sign-in
// problem.
func TestClaudesLongSignInNoticesWrappedAndQuoted(t *testing.T) {
	for name, screen := range map[string]string{
		"gone, on five rows":               "❯ continue\n  ⎿  Nothing was sent: this session's sign-in is gone, possibly after a /login or /logout in\n     another terminal. To continue here, sign in again to the organization this session began\n     on. Run /login in an interactive session, choose Anthropic Console account, then Sign in\n     with your Console account. If another tool made this sign-in, use that tool. To use\n     another sign-in, start a new session.\n\n❯ ",
		"replaced, on four rows":           "  ⎿  Nothing was sent: this session's sign-in was replaced by one for a different or unknown organization. To\n     continue here, sign in again to the organization this session began on. Run /login in an interactive session,\n     choose Anthropic Console account, then Sign in with your Console account. If another tool made this sign-in,\n     use that tool. To use the new sign-in, start a new session.\n❯ ",
		"not known, on four rows":          "  ⎿  Nothing was sent: the organization of this session's sign-in wasn't known when it began, so there's no\n     way to confirm that the sign-in is unchanged. If this session is interactive, run /login here, choose\n     Anthropic Console account, then Sign in with your Console account, and sign in to the organization it\n     began on. Otherwise sign in again with the tool that made this sign-in, then start a new session.\n❯ ",
		"the session expired, on two rows": "  ⎿  Failed to authenticate: OAuth session expired and could not be refreshed. Run\n     `claude auth login` to sign in again\n❯ ",
		"the clock, on two rows":           "  ⎿  By this computer's clock, the token from your organization's identity provider has expired or is\n     about to expire. Check the date and time on this computer. Then sign in again.\n❯ ",
	} {
		for _, prog := range []string{"claude", ""} {
			if !harnessProblemIn(screen, prog) {
				t.Errorf("%s, as %q: not read as a sign-in problem:\n%s", name, prog, screen)
			}
		}
	}
	for name, screen := range map[string]string{
		"quoted mid-sentence":                              "● The docs say to Run /login in an interactive session, choose Anthropic Console account, then Sign in with your Console account before the deploy.",
		"the notice, going on":                             "● Nothing was sent: this session's sign-in is gone, possibly after a /login or /logout in another terminal, so I stopped and wrote the notes instead.",
		"its first sentence alone":                         "● Nothing was sent: this session's sign-in is gone, possibly after a /login or /logout in another terminal.",
		"the whole of it, then more":                       "● Nothing was sent: this session's sign-in was replaced by one for a different or unknown organization. To continue here, sign in again to the organization this session began on. Run /login in an interactive session, choose Anthropic Console account, then Sign in with your Console account. If another tool made this sign-in, use that tool. To use the new sign-in, start a new session. That is what the log shows, and the fix is in the next commit.",
		"in a list of what it prints":                      "● It can print any of these:\n  - \"Nothing was sent: this session's sign-in is gone\"\n  - \"Failed to authenticate: OAuth session expired and could not be refreshed. Run `claude auth login` to sign in again\"\n  and I handle each.",
		"the expired line, going on":                       "● Failed to authenticate: OAuth session expired and could not be refreshed. Run `claude auth login` to sign in again, then rerun the job.",
		"the notice's rows, an answer going on under them": "● Nothing was sent: this session's sign-in is gone, possibly after a /login or /logout in another terminal.\n  To continue here, sign in again to the organization this session began on. Run /login in an interactive session,\n  choose Anthropic Console account, then Sign in with your Console account. If another tool made this sign-in,\n  use that tool. To use another sign-in, start a new session.\n  That is the text I added to the docs page, under Troubleshooting.",
		"not a sign-in: try again":                         "  ⎿  Nothing was sent: this session's sign-in couldn't be confirmed. Try again.\n❯ ",
		"the clock line, going on":                         "● By this computer's clock, the token from your organization's identity provider has expired or is about to expire, which explains the 401s in the log.",
	} {
		for _, prog := range []string{"claude", ""} {
			if harnessProblemIn(screen, prog) {
				t.Errorf("%s, as %q: read as a sign-in problem:\n%s", name, prog, screen)
			}
		}
	}
	// Claude Code 2.1.333's, the same way: carried on, a first sentence
	// alone, quoted, typed at the prompt; and its notices beside them that
	// are no sign-in to make again.
	for _, screen := range []string{
		"● Nothing was sent: this session can't continue on your current sign-in.",
		"● Nothing was sent: this session can't continue on your current sign-in. To continue it here, sign in again with the account or API key it began with. To keep your current sign-in, start a new session, which is what I did.",
		"  ⎿  Nothing was sent: this session has held a conversation from an organization whose policy disables using it outside that organization. To go on, you can sign in to that organization with no API key or token set in its place, or restart Claude Code. I restarted it.",
		"● Claude Code couldn't load your organization's settings because your sign-in was refused, so this session didn't start. Sign in again, or ask an admin of your organization, is what the log shows.",
		"  ⎿  Claude Code couldn't load your organization's settings, so this session didn't start. Try again; if this persists, contact your admin.\n❯ ",
		"Cloud gateway https://gw.example.com did not accept the new sign-in. Start `claude` to try /login again, or contact your administrator before Friday's release.",
		"● It exits with \"Cloud gateway https://gw.example.com did not accept the new sign-in. Start `claude` to try /login again, or contact your administrator.\"",
		"❯ Cloud gateway https://gw.example.com did not accept the new sign-in. Start `claude` to try /login again, or contact your administrator.",
		"  This conversation is from an organization whose policy disables using it outside that organization. To resume it, you can sign in to that organization with no API key or token set in its place, or start a new conversation, so I started one.",
		"  ⎿  Remote Control is off: this session has held a conversation from an organization whose policy disables using it outside that organization. To go on, you can sign in to that organization with no API key or token set in its place, or restart Claude Code.\n❯ ",
	} {
		for _, prog := range []string{"claude", ""} {
			if harnessProblemIn(screen, prog) {
				t.Errorf("as %q: read as a sign-in problem:\n%s", prog, screen)
			}
		}
	}
}

// wrapAt is text as a terminal of width columns draws it under Claude
// Code's notice mark: broken at spaces, the rows after the first set in.
func wrapAt(text string, width int) string {
	var rows []string
	row := "  ⎿  "
	for _, w := range strings.Fields(text) {
		if len(row)+len(w) > width && strings.TrimSpace(row) != "⎿" {
			rows = append(rows, strings.TrimRight(row, " "))
			row = "     "
		}
		row += w + " "
	}
	return strings.Join(append(rows, strings.TrimRight(row, " ")), "\n")
}

// Claude Code's gateway and organization sign-in notices (2.1.330 on), and
// its "Nothing was sent" ones, at every width a terminal may have: each is
// read wherever its rows break, also where a row ends on a full stop. The
// notices of the same families that are no sign-in to make again (another
// try, a restart, a setting to remove, an administrator to ask) are read at
// none.
func TestClaudesSignInParagraphsAtEveryWidth(t *testing.T) {
	var signIn []string
	for _, c := range loginRowCases {
		text, marked := strings.CutPrefix(c.row, "  ⎿  ")
		if c.prog != "claude" || !marked {
			continue
		}
		for _, start := range []string{"Nothing was sent:", "You are not signed in to your organization", "Your sign-in to your organization", "The request to renew", "Your organization's gateway did not accept", "Claude Code did not send this request.", "You have an organization sign-in", "By this computer's clock", "The organization sign-in changed"} {
			if strings.HasPrefix(text, start) {
				signIn = append(signIn, text)
			}
		}
	}
	if len(signIn) != 17 {
		t.Fatalf("only %d long sign-in notices found in the table", len(signIn))
	}
	for _, text := range signIn {
		for width := 60; width <= 220; width += 7 {
			for _, under := range []string{"", "\n\n❯ ", "\n────────\n❯ \n────────"} {
				screen := "❯ continue\n" + wrapAt(text, width) + under
				if !harnessProblemIn(screen, "claude") {
					t.Errorf("%.40s… at %d columns, not read as a sign-in problem:\n%s", text, width, screen)
					break
				}
			}
		}
	}
	for _, text := range []string{
		"Nothing was sent: this session's sign-in couldn't be confirmed. Try again. If this continues, start a new session.",
		"Claude Code couldn't load your organization's settings, so this session didn't start. Try again; if this persists, contact your admin.",
		"Remote Control is off: this session has held a conversation from an organization whose policy disables using it outside that organization. To go on, you can sign in to that organization with no API key or token set in its place, or restart Claude Code.",
		"Nothing was sent: a key, token, or provider set since this session began would replace its sign-in. It may come from the \"env\" block of a settings file (/status shows what is in use, but not a key set in ANTHROPIC_CUSTOM_HEADERS). Remove it, then send again. If this session still sends nothing, exit and run claude --resume. A new session would use it too, so remove it before you reopen this session.",
		"Nothing was sent: ANTHROPIC_BASE_URL was changed from what Claude Code was started with, so this session and its sign-in would go to another address. It usually comes from the \"env\" block of a settings file (/status shows the address in use). Remove it there, then exit and run claude --resume. If you reopen this session before removing it, the session may go to that address.",
		"Nothing was sent: this background session can't use its API key, token or workload identity here. To go on, stop it, then run claude --resume in a terminal that has it.",
		"This session belongs to another account, so nothing was sent. Send a message to choose which account to use.",
		"Restart Claude Code to finish signing in.",
		"Claude Code could not read your saved sign-in to your organization's gateway. Try again in a moment.",
		"Your organization changed its gateway sign-in settings. Start Claude Code again.",
		"Claude Code could not renew your sign-in to your organization's gateway. Check your network. If this continues, sign in again. Run /login in Claude Code, or run claude auth login --organization-gateway in a terminal.",
		"Your organization's gateway doesn't accept your own Anthropic sign-in. Claude Code didn't send it.",
		"Your organization's gateway doesn't accept your own Anthropic sign-in. Claude Code didn't send it. Start Claude Code again.",
		"Your sign-in is too large for Claude Code to save in secure storage. Ask your administrator to check your organization's identity provider and sign-in settings.",
		"Claude Code could not save your sign-in to secure storage. Try again.",
		"Your organization's identity provider did not send an ID token. Ask your administrator to check that its app registration issues ID tokens.",
		"Your organization's identity provider stopped the sign-in in your browser. You can try again or ask your administrator.",
		"Claude Code could not connect to your organization's identity provider. Check your network. Then try again.",
	} {
		for width := 60; width <= 220; width += 16 {
			screen := "❯ continue\n" + wrapAt(text, width) + "\n\n❯ "
			for _, prog := range []string{"claude", ""} {
				if harnessProblemIn(screen, prog) {
					t.Errorf("as %q at %d columns, read as a sign-in problem:\n%s", prog, width, screen)
				}
			}
		}
	}
}

// Droid 1.23.0 turns a message away in a session begun under another
// organization or account than the one signed in now, and says so in two
// sentences: read as needing the person wherever its rows break, also where
// a row ends on the first sentence's full stop. Carried on by an agent's own
// words, or a sentence about switching accounts, it is not that.
func TestDroidsOtherAccountSessionNotice(t *testing.T) {
	const notice = "This session belongs to another organization or account than the one you're signed in to, so your message was not sent. Switch back to that organization or account to continue this session."
	wrap := func(text string, width int) string {
		var rows []string
		row := "  "
		for _, w := range strings.Fields(text) {
			if len(row)+len(w) > width && strings.TrimSpace(row) != "" {
				rows = append(rows, strings.TrimRight(row, " "))
				row = "  "
			}
			row += w + " "
		}
		return strings.Join(append(rows, strings.TrimRight(row, " ")), "\n")
	}
	ends := false
	for width := 40; width <= 240; width++ {
		drawn := wrap(notice, width)
		ends = ends || strings.Contains(drawn, "not sent.\n")
		for _, under := range []string{"", "\n\n> ", loginRowFrame} {
			for _, prog := range []string{"droid", ""} {
				if screen := "> continue\n\n" + drawn + under; !harnessProblemIn(screen, prog) {
					t.Errorf("at %d columns (program %q), not read as needing the person:\n%s", width, prog, screen)
				}
			}
		}
	}
	if !ends {
		t.Error("no width broke a row on the first sentence's full stop")
	}
	for _, c := range []struct{ what, screen string }{
		{"the notice with an agent's words after it", "  " + notice + " That is what it printed, so I stopped."},
		{"the same, wrapped", wrap(notice+" That is what it printed, so I stopped.", 80)},
		{"its first sentence carried on", "  This session belongs to another organization or account than the one you're signed in to, so your message was not sent, the log says."},
		{"its first sentence alone", "  This session belongs to another organization or account than the one you're signed in to, so your message was not sent."},
		{"its second sentence alone", "  Switch back to that organization or account to continue this session."},
		{"the notice quoted", "  \"" + notice + "\""},
		{"the notice in a list", "  - " + notice},
		{"the notice typed at a prompt", "> " + notice},
		{"a sentence about switching accounts", "  Switch back to your work account to continue, then run the deploy again."},
		{"a sentence about the session", "  This session belongs to another organization, so I used the staging one."},
	} {
		for _, prog := range []string{"droid", ""} {
			if harnessProblemIn("> continue\n\n"+c.screen+"\n\n> ", prog) {
				t.Errorf("%s (program %q): read as Droid's notice:\n%s", c.what, prog, c.screen)
			}
		}
	}
	if harnessProblemIn("> continue\n\n  "+notice+"\n\n> ", "claude") {
		t.Error("Droid's notice read as Claude Code's")
	}
}

// Kiro's newer agent's sign-in and account rows, wrapped at narrow widths,
// are read; typed at a prompt, in a list, or under another agent, they are
// not Kiro's.
func TestKirosNewerAgentSignInRows(t *testing.T) {
	for _, c := range loginRowCases {
		if c.prog != "kiro" || !strings.Contains(c.row, "(Request ID: ") {
			continue
		}
		for _, text := range []string{c.row, strings.Split(c.row, " (Request ID: ")[0]} {
			text = strings.TrimSpace(text)
			for _, width := range []int{400, 100, 80, 60, 48} {
				screen := "> continue\n\n" + kiroWrap(text, width) + "\n\n> "
				for _, prog := range []string{"kiro", ""} {
					if !harnessProblemIn(screen, prog) {
						t.Errorf("at %d columns (program %q), not read as needing the person:\n%s", width, prog, screen)
					}
				}
			}
			for why, screen := range map[string]string{
				"typed at a prompt":         "> " + text + "\n\n working",
				"in a list":                 " - " + text,
				"an agent's words after it": " " + text + " That is what it printed, so I stopped.",
			} {
				for _, prog := range []string{"kiro", ""} {
					if harnessProblemIn(screen, prog) {
						t.Errorf("%s (program %q): read as Kiro's row:\n%s", why, prog, screen)
					}
				}
			}
			if harnessProblemIn(" "+text+"\n\n> ", "claude") {
				t.Errorf("read as Claude Code's: %q", text)
			}
		}
	}
}

// Amp signed in as another account than the one it was asked to use says
// both, and to sign in with that one: read as needing the person wherever
// its rows break, also where a row ends on the first sentence's full stop.
// Quoted in a sentence, typed at a prompt, carried on, or its line about a
// thread that could not be brought in (which stops nothing), it is not that.
func TestAmpsOtherAccountNotice(t *testing.T) {
	for _, notice := range []string{
		"The Amp CLI is signed in as dana@example.com, not sam@example.net. Run amp login with that account and try again.",
		"The Amp CLI is signed in as dana, not acme-ops. Run `amp login` with that account and try again.",
		"The Amp CLI is signed in as Dana Scully, not Acme Ops Team. Run 'amp login' with that account and try again.",
	} {
		ends := false
		for width := 30; width <= 200; width++ {
			drawn := kiroWrap(notice, width)
			ends = ends || strings.Contains(drawn, ".\n Run")
			for _, under := range []string{"", "\n\n$ ", loginRowFrame} {
				for _, prog := range []string{"amp", ""} {
					if screen := "$ amp --no-tui\n" + drawn + under; !harnessProblemIn(screen, prog) {
						t.Errorf("at %d columns (program %q), not read as needing the person:\n%s", width, prog, screen)
					}
				}
			}
		}
		if !ends {
			t.Errorf("no width broke a row on the first sentence's full stop: %q", notice)
		}
		for _, c := range []struct{ what, screen string }{
			{"quoted mid-sentence", " It printed " + notice + " and then stopped."},
			{"quoted mid-sentence, wrapped", kiroWrap("Earlier the tool printed "+notice+" and then went on.", 70)},
			{"with an agent's words after it", " " + notice + " That is what it printed, so I stopped."},
			{"the same, wrapped", kiroWrap(notice+" That is what it printed, so I stopped.", 70)},
			{"typed at a prompt", "> " + notice},
			{"typed at a prompt, wrapped", "> " + strings.TrimSpace(kiroWrap(notice, 70))},
			{"in quotes", " \"" + notice + "\""},
			{"in a list", " - " + notice},
			{"its first sentence alone", " " + strings.SplitAfter(notice, ". Run")[0][:len(strings.SplitAfter(notice, ". Run")[0])-4]},
		} {
			for _, prog := range []string{"amp", ""} {
				if harnessProblemIn("● Done.\n\n"+c.screen+"\n\n> ", prog) {
					t.Errorf("%s (program %q): read as Amp's notice:\n%s", c.what, prog, c.screen)
				}
			}
		}
		if harnessProblemIn(" "+notice+"\n\n> ", "claude") {
			t.Errorf("read as Claude Code's: %q", notice)
		}
	}
	for _, row := range []string{
		" The Amp CLI is signed in as a different account than the expected account. Run `amp login` with that account and try again.",
		" The Amp CLI is signed in as dana, not as an admin, so run amp login with that account and try again.",
		" The Amp CLI is signed in as dana, not ops. Run amp login with that account and try again, or ask an admin.",
	} {
		for _, prog := range []string{"amp", ""} {
			if harnessProblemIn(row+"\n\n> ", prog) {
				t.Errorf("(program %q) read as Amp's notice: %q", prog, row)
			}
		}
	}
}

// Claude Code 2.1.333's last words when it exits for a sign-in to make
// again, printed with no mark, the shell in front after them: read at every
// width, whatever the shell's prompt under them. Not read inside a turn (an
// answer's or a notice's paragraph that is those very words), with Claude
// Code still in front, carried on, quoted, or typed at a prompt; nor is the
// notice of the same family with no sign-in in it.
func TestClaudesExitNoticesAreReadOnlyAboveAShell(t *testing.T) {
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
	notices := []string{
		"Claude Code couldn't load your organization's settings because your sign-in was refused, so this session didn't start. Sign in again, or ask an admin of your organization.",
		"Cloud gateway https://gw.example.com did not accept the new sign-in. Start `claude` to try /login again, or contact your administrator.",
		"Cloud gateway http://10.0.0.7:8443/v1 did not accept the new sign-in. Start claude to try /login again, or contact your administrator.",
		"This conversation is from an organization whose policy disables using it outside that organization. To resume it, you can sign in to that organization with no API key or token set in its place, or start a new conversation.",
	}
	for _, text := range notices {
		for width := 40; width <= 240; width += 7 {
			for _, shell := range []struct{ above, under string }{
				{"$ claude --continue\n", "\n$ "},
				{"me@box:~/work$ claude\n", "\nme@box:~/work$ "},
				{"❯ claude --resume\n", "\n❯ "},
				{"work % claude\n", "\nwork % ls\nmain.go  go.mod\nwork % "},
				{"", ""},
				{"● Done with the build.\n\n✻ Worked for 2m\n\n", "\nme@box:~/work$ "},
			} {
				screen := shell.above + bare(text, width) + shell.under
				for _, prog := range []string{"", "zsh", "bash"} {
					if !harnessProblemIn(screen, prog) {
						t.Errorf("%.30s… at %d columns, as %q, not read as a sign-in problem:\n%s", text, width, prog, screen)
					}
				}
				if harnessProblemIn(screen, "claude") {
					t.Errorf("%.30s… at %d columns, with Claude Code in front, read as a sign-in problem:\n%s", text, width, screen)
				}
			}
		}
		for _, not := range []struct{ why, screen string }{
			{"an answer", "● " + text + "\n\n❯ "},
			{"a notice", "  ⎿  " + text + "\n\n❯ "},
			{"an answer, at 80 columns", "❯ what does it print?\n\n● " + strings.ReplaceAll(bare(text, 78), "\n", "\n  ") + "\n\n❯ "},
			{"a notice, at 80 columns", wrapAt(text, 80) + "\n\n❯ "},
			{"an answer's second row", "● It printed this and stopped:\n  " + text + "\n\n❯ "},
			{"carried on", strings.TrimSuffix(text, ".") + ", which is what the log shows.\n$ "},
			{"quoted", "\"" + text + "\"\n$ "},
			{"quoted in a sentence", "The tool exits with \"" + text + "\" on a refusal.\n$ "},
			{"typed at a prompt", "❯ " + text},
			{"typed at a prompt, another", "> " + text + "\n"},
			{"a list item", "- " + text + "\n$ "},
			{"its first sentence alone", strings.SplitAfter(text, ". ")[0] + "\n$ "},
			{"an answer, more rows under it", "● Here is what I found in the log.\n  " + text + "\n  I signed in again and it started.\n\n❯ "},
			{"another CLI's answer", "• " + text + "\n\n› "},
		} {
			for _, prog := range []string{"", "bash", "claude"} {
				if harnessProblemIn(not.screen, prog) {
					t.Errorf("%s, as %q: read as a sign-in problem:\n%s", not.why, prog, not.screen)
				}
			}
		}
	}
	for _, text := range []string{
		"Claude Code couldn't load your organization's settings, so this session didn't start. Try again; if this persists, contact your admin.",
		"Remote Control is off: this session has held a conversation from an organization whose policy disables using it outside that organization. To go on, you can sign in to that organization with no API key or token set in its place, or restart Claude Code.",
		"No conversation found to continue",
	} {
		for width := 40; width <= 240; width += 25 {
			screen := "$ claude --continue\n" + bare(text, width) + "\n$ "
			for _, prog := range []string{"", "bash", "claude"} {
				if harnessProblemIn(screen, prog) {
					t.Errorf("as %q at %d columns, read as a sign-in problem:\n%s", prog, width, screen)
				}
			}
		}
	}
}
