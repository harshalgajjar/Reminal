// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Whether the agent in this session has run out of what its service lets it
// use: a usage limit, a rate limit, a quota. A harness at its limit takes a
// message, answers it with "Usage limit reached · resets 1:30pm" and sits at
// its prompt: to everything that watches turns it is done, waiting for the
// next message. Every message sent it goes the same way until the limit
// resets, and nothing comes back by itself once it has: someone has to send
// it on.
//
// So, as for a login (harnesshealth.go), the bottom of the screen is read on
// every attention tick, and while it carries the harness's own limit notice
// the session reports harnessLimited, and when the notice says, the time the
// limit resets. Detection only: nothing is typed.

// harnessLimited is the state a session reports while its agent is held back
// by its service's limit. Like harnessLoggedOut it says the agent can do
// nothing now, and outranks what it looked like it was doing.
const harnessLimited = "limited"

// limitNotice is one harness's limit notice: what its row reads as from its
// first letter or digit, lowercase, all whitespace removed (as the login
// notices are read: Claude Code draws its spaces as cursor movements).
type limitNotice struct {
	re *lazyRegexp
	// whole: the notice is its row's to its end — what follows its words is
	// only when it resets, nothing more — read with the rows it wraps onto.
	// A sentence that starts with its words and goes on is an agent's own
	// (review): "You've hit your session limit · resets 3pm — the agent
	// now waits."
	whole bool
	// glyph, if set, are the marks one of which the row must lead with. Words
	// plain enough to end anyone's sentence ("out of usage credits") are the
	// notice only on the row Claude Code draws a notice on (⎿): a wrapped
	// answer's last row has no glyph, nor does a narrow screen's second row
	// of "Fast mode disabled · Out of usage credits" (review).
	glyph string
	// cased, if set, is how the notice's words are written, capitals and
	// all, which the row must show: Antigravity's "AI: Out of credits", not
	// a sentence's "AI: out of credits" (review).
	cased string
	// modelLead: the notice may start with a model's id, in lower case as
	// the CLI writes it ("gpt-5 usage limit reached."): a whole notice's
	// capital-first rule then allows a row that starts with one (review).
	modelLead bool
	// last: the notice is its answer's last row. Under the rows it took, up
	// to the prompt, only blank rows, a box rule, a turn's time line, its
	// hint and status rows or a dialog under it (limitAnswerEnds): an answer
	// or a tool's output that quotes a notice drawn as one
	// (●, ⎿) and goes on is not it (review).
	last bool
	// spans: the notice is an error that runs on in the service's words,
	// wrapped over the rows below, and is read from its start through the
	// rows it wraps onto, not as a whole row. Only on a row its glyph alone
	// leads: an answer that quotes it (● before it) is not it.
	spans bool
	// retrying: the notice says the CLI is trying its turn again until the
	// limit lets it through, its spinner turning beside the words: the turn
	// it is drawn in waits for the limit, though it looks at work.
	retrying bool
	// rate, if set, says the notice is a rate limit's, and which
	// (limitRateMinute, limitRateAccount): its turn turned away and over,
	// with no reset to wait for — the work it was sent is not done until it
	// is sent again.
	rate string
}

// The rate limits a notice may say (limitNotice.rate): a per-minute one,
// gone in a moment, and the account's, which may hold longer.
const (
	limitRateMinute  = "minute"
	limitRateAccount = "account"
)

// retryingAt is ns, each a notice drawn while its turn retries (retrying).
func retryingAt(ns []limitNotice) []limitNotice {
	for i := range ns {
		ns[i].retrying = true
	}
	return ns
}

// asRate is ns, each the notice of a rate limit of kind (rate).
func asRate(kind string, ns []limitNotice) []limitNotice {
	for i := range ns {
		ns[i].rate = kind
	}
	return ns
}

// modelLed is ns, each allowed to start with a model's id in lower case.
func modelLed(ns []limitNotice) []limitNotice {
	for i := range ns {
		ns[i].modelLead = true
	}
	return ns
}

// modelLeadRe is a row, as drawn, that starts with a hyphenated word and a
// space: a model's id, if modelLeads says so.
var modelLeadRe = regexp.MustCompile(`^[a-z][a-z0-9.]{0,11}(?:-[a-z0-9.]{1,12}){1,5}\s`)

// modelVendorRe opens a model's id that may have no digit in it: a known
// maker's, or one OpenCode serves under a name of its own ("big-pickle").
var modelVendorRe = regexp.MustCompile(`^(?:gpt|claude|gemini|qwen|o\d|llama|mistral|deepseek|grok|kimi|glm|codestral|devstral|big-pickle)`)

// modelLeads reports whether row, as drawn, starts with a model's id: a
// hyphenated word with a digit in it, or one modelVendorRe knows ("gpt-5",
// "claude-opus-4", "big-pickle"); never a word like "re-run" (review).
func modelLeads(row string) bool {
	m := modelLeadRe.FindString(row)
	return m != "" && (strings.ContainsAny(m, "0123456789") || modelVendorRe.MatchString(m))
}

// asLast is ns, each counted only as its answer's last row.
func asLast(ns []limitNotice) []limitNotice {
	for i := range ns {
		ns[i].last = true
	}
	return ns
}

// onCased is ns, each matched only on a row that writes lit as it is.
func onCased(lit string, ns []limitNotice) []limitNotice {
	for i := range ns {
		ns[i].cased = lit
	}
	return ns
}

// onGlyph is ns, each matched only on a row led by one of glyph's marks.
func onGlyph(glyph string, ns []limitNotice) []limitNotice {
	for i := range ns {
		ns[i].glyph = glyph
	}
	return ns
}

func notices(res ...string) []limitNotice {
	out := make([]limitNotice, len(res))
	for i, r := range res {
		out[i] = limitNotice{re: lazyRE("^(?:" + r + ")")}
	}
	return out
}

// spanning are notices that run on over the rows they wrap onto (spans),
// each on a row led by glyph alone.
func spanning(glyph string, res ...string) []limitNotice {
	out := notices(res...)
	for i := range out {
		out[i].glyph, out[i].spans = glyph, true
	}
	return out
}

// limitModel is a model's name where a notice fills one in, as its row reads
// flattened: short parts joined by hyphens ("gemini-2.5-pro", "gpt-5"), so
// an agent's own words after it, or a sentence's next row, are never part
// of it.
const limitModel = `[a-z][a-z0-9.]{0,11}(?:-[a-z0-9.]{1,12}){1,5}`

// limitWait is how long a notice says to wait, flattened: "3hours20minutes",
// "45s", "2h5m".
const limitWait = `(?:\d+(?:days?|hours?|hrs?|minutes?|mins?|seconds?|secs?|d|h|m|s),?(?:and)?)+`

// claudeModel is a Claude model a notice names, perhaps with its version.
const claudeModel = `(?:claude|opus|sonnet|haiku|fable)?[0-9.]*`

// creditModel is a model as a notice about usage credits names it, by its
// shown name ("Opus 4.5", "Fable 5.1", "Claude Opus 4.5 (1M context)"),
// flattened: never more than a name's worth, and always between the
// notice's own words.
const creditModel = `[a-z][a-z0-9.\-()\[\]]{0,31}`

// credits1M is what Claude Code's "Usage credits required for 1M context"
// notice goes on with: the command that turns credits on (and when that
// takes effect), the one that leaves 1M context, or where to turn them on
// (an admin's page) — each of them, and only them.
const credits1M = `(?:run/usage-creditstoturnthemon\(theytakeeffect(?:inanewsession|afteryourestartclaudecode)\)(?:,or(?:/|--)modeltoswitchtostandardcontext)?` +
	`|run(?:/|--)modeltoswitchtostandardcontext` +
	`|(?:turnonusagecreditsat[a-z0-9:/.\-_?=&]{1,80}|askyouradmintoturnonusagecredits)\(theytakeeffect(?:inanewsession|afteryourestartclaudecode)\)(?:,oruse(?:/|--)modeltoswitchtostandardcontext)?)`

// claudeCreditStop is how Claude Code 2.1.323–325 says a turn stopped at a
// move to usage credits, after "continuing on Opus 5.5 uses usage credits"
// or "Opus 5.5 now uses usage credits": stopped before asking, the prompt
// left unanswered, or the prompt closed from Remote Control. Each with what
// to do next, and only that (2.1.325 parts them with "·", not "—", and says
// "you'll be asked again").
const claudeCreditStop = `(?:·claudestoppedhere·sendamessagetobeaskedagain,orswitchmodels` +
	`|(?:,and|·)theprompttoconfirm(?:wentunanswered[—·]nothingwassent·answeritwherethissessionisrunning` +
	`|wasclosedfromremotecontrolwithoutachoice[—·]nothingwassent·(?:itasksagain|you.?llbeaskedagain)onyournextmessage),or/modeltochange)`

// claudeAddCredits is where Claude Code 2.1.333 says usage credits are
// added, after the words that say who adds them: ":" and the billing page's
// address, with the organization's id in it when it is known. The address
// is drawn beside the words, so it may be on the rows under them, or
// clipped away on a screen too narrow for it.
const claudeAddCredits = `:(?:https://platform\.claude\.com/settings/billing(?:/[a-z0-9-]{1,64})?\?action=add_credits)?`

// claudeCreditRequired is how Claude Code 2.1.325 says a turn stopped at a
// model that now requires usage credits, the prompt answered with neither
// yes nor a switch: with what to do next, and only that.
const claudeCreditRequired = `claudestoppedherebecause` + creditModel + `nowrequiresusagecredits\.` +
	`(?:tokeepthisagentgoing,switchmodelsorcontinuewithusagecredits|switchmodels(?:with/model)?,orsendamessagetochooseagain)\.`

// limitCommand is the command a notice may end on, as its row reads with
// spaces gone and in lower case: "· /usage-credits to keep using Claude",
// "· run /usage-credits to ask your admin for more" (or "for a higher
// limit"), "· /usage-credits to request more usage from your admin",
// ". Run /usage-credits to raise it and keep using Claude or switch models
// to continue this chat". Each of its words is one the notice uses.
const limitCommand = `(?:[·.](?:run)?/usage-credits(?:tokeepusing` + claudeModel +
	`|toaskyouradminfor(?:more|ahigherlimit)|torequestmoreusagefromyouradmin|torequestthisfromyouradmin` +
	`|toadjust|toraisethecap|tomanageyourlimitandkeepusing` + claudeModel + `|toturnonextrausageforyourorg` +
	// Claude Code 2.1.335: the command stands on its own more ("· /usage-credits
	// to buy more", "to raise it", "to turn them on", "to adjust your monthly
	// spend limit"), without "and keep using Claude" after it.
	`|tobuymore|toturnthemon|toraiseit|toadjustyourmonthlyspendlimit` +
	// Claude Code 2.1.336: the out-of-credits notice is composed at run time
	// ("You're out of usage credits" + one of these), so its action may be
	// "· /usage-credits to finish what you're working on", "to continue now"
	// or "to try again".
	`|tofinishwhatyou.?reworkingon|tocontinuenow|totryagain` +
	`|tocontinueorswitchmodelswith/model|toraiseitandkeepusing` + claudeModel + `(?:orswitchmodelstocontinuethischat)?)?)?`

// claudeEnd is what may follow a Claude Code notice's words on its row:
// perhaps when it resets ("· resets 3pm (America/Los_Angeles)", "resets at
// 1:30pm"), "· progress saved", and the command it points to.
const claudeEnd = `(?:·?(?:limit)?resets?(?:at)?` + limitWhen + `)?` + claudeLimitWhy + `(?:·progresssaved)?` + limitCommand + `\.?`

// claudeLimitWhy is what Claude Code 2.1.341 may say after a notice's words
// (and its reset time): why more usage is not used — "· out of usage
// credits", "· ask your admin for a higher limit" — or where a spend limit
// is raised, and when the 5-hour limit under it resets: "· raise it at
// https://claude.ai/settings/usage?… · your 5-hour limit resets 7:43pm".
const claudeLimitWhy = `(?:·outofusagecredits|·askyouradminforahigherlimit` +
	`|·raiseitat[a-z0-9:/.\-_?=&%]{1,120}(?:·your(?:5-hour|session|weekly)?limitresets(?:at)?` + limitWhen + `)?)?`

// claudeEndTold is claudeEnd with a reset time or a command in it, not
// optional: what a notice Claude Code draws as an answer (●) always carries,
// and an answer's own sentence ("● You've hit your session limit.") does not.
var claudeEndTold = `(?:(?:·?(?:limit)?resets?(?:at)?` + limitWhen + `)` + claudeLimitWhy + `(?:·progresssaved)?` + limitCommand +
	`|(?:·progresssaved)?` + strings.TrimSuffix(limitCommand, "?") + `)\.?`

// claudeHitLimit are Claude Code's "You've hit your … limit" notices (a
// daily or an individual spend limit too, a team's, a channel's), and its
// organization out of usage: counted on its notice row (⎿), or drawn as an
// answer (●) only with the reset time or the command a notice carries.
var claudeHitLimit = []string{
	`you.?vehityour(?:session|5-hour|weekly|daily|monthly|opus|sonnet|fable|usagecredit|usage|monthlyspend|individualspend|spend|fast)?limit`,
	`you.?vehityour(?:team|org).?s(?:shared|monthly)[a-z]{0,16}(?:limit|budget)`,
	`you.?vehityourchannel.?smonthly[a-z]{0,16}(?:limit|budget)`,
	`yourorgisoutofusage(?:credits)?(?:·(?:addfundstocontinue|contactyouradmin))?`,
}

// claudeRateLimit is Claude Code 2.1.341's turn ended on a 429, its retries
// spent: "∷ API Error: Request rejected (429) · Number of request tokens has
// exceeded your per-minute rate limit", or "· This request would exceed your
// account's rate limit. Please try again later." — the service's words
// after it, each only as far as its own; on the row its system glyph leads,
// and the last of its answer. Or "· This request would exceed your
// organization's rate limit of 200,000 input tokens per minute (organization: …,
// model: …). For details, refer to: …", which runs on in the service's words
// over many rows (claudeRateLimitOf): read from its start (spanning), on a
// row the system glyph alone leads. A rate limit (asRate): nothing says when
// to go on. Which, as the service's words say: a per-minute one, or the
// account's — and the account's too for any other it names (per-day,
// daily, per hour) or none: one that may hold a while.
var claudeRateLimit = append(append(asRate(limitRateMinute, append(onGlyph("∷", asLast(wholeRows(`\.?`,
	`apierror:requestrejected\(429\)·numberof[a-z]{1,40}hasexceededyourper-minuteratelimit(?:\.pleasetryagainlater)?`,
))), spanning("∷", claudeRateLimitOf+`perminute`)...)), asRate(limitRateAccount, spanning("∷", claudeRateLimitOf+`(?:perday|perhour)`))...),
	asRate(limitRateAccount, onGlyph("∷", asLast(wholeRows(`\.?`,
		`apierror:requestrejected\(429\)(?:·(?:numberof[a-z]{1,40}hasexceededyour(?:per-day|daily)?ratelimit`+
			`|thisrequestwouldexceedyour(?:account|organization).?sratelimit(?:of[0-9,.]{1,15}[a-z]{0,24})?)(?:\.pleasetryagainlater)?)?`,
	))))...)

// claudeRateLimitOf is the start of a 429 that names its limit and what it
// counts ("… your organization's rate limit of 200,000 input tokens"), as its
// row reads flattened; the unit of time follows.
const claudeRateLimitOf = `apierror:requestrejected\(429\)·thisrequestwouldexceedyour(?:organization|account).?sratelimitof[0-9,.]{1,15}[a-z]{0,24}`

// claudeNoticeGlyphs lead the rows Claude Code draws a notice on: "⎿", and
// "∷", with which 2.1.341 draws its system rows ("∷ Usage limit reached ·
// set to continue automatically at 7:43pm").
const claudeNoticeGlyphs = "⎿∷"

// wholeRows are notices read as whole rows: each's words, then only what
// end allows, then the row's end; read with the rows it wraps onto. A row
// that goes on in words of its own is a sentence, not the notice (an
// agent's answer that quotes the notice and goes on is not the notice), so
// end is only ever words the notice itself uses, never "anything after".
func wholeRows(end string, res ...string) []limitNotice {
	out := make([]limitNotice, len(res))
	for i, r := range res {
		out[i] = limitNotice{re: lazyRE("^(?:" + r + ")" + end + "$"), whole: true}
	}
	return out
}

// wholeNotices are Claude Code's notices, read as whole rows (claudeEnd).
func wholeNotices(res ...string) []limitNotice { return wholeRows(claudeEnd, res...) }

// limitWhen is a reset time as a notice writes it, flattened: perhaps a date
// ("oct21,"), a clock time, perhaps a zone.
const limitWhen = `(?:on)?(?:(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\d{1,2}(?:st|nd|rd|th)?,?(?:\d{4})?(?:at)?)?\d{1,2}(?::\d{2})?(?:am|pm)?(?:\([a-z0-9_+\-/]+\)|utc|gmt|[pmce][sd]t|bst|cet|cest)?`

// qwenErrorEnd is what may follow a notice inside Qwen Code's API error: the
// request's id, the error's closing bracket, and its retry hint.
const qwenErrorEnd = `\.?(?:\(request_id:[a-z0-9._-]{1,128}\))?\](?:\(pressctrl\+ytoretry\))?`

// kiroRequestEnd is what Kiro's newer agent may put after a row that ends
// a turn: the request's id.
const kiroRequestEnd = `(?:\(requestid:[a-z0-9-]{1,64}\))?`

// codexEnd is what may follow a Codex notice: when to try again.
const codexEnd = `(?:,?ortryagain(?:later|at` + limitWhen + `))?\.?`

// openAIQuota is an OpenAI-compatible service's words for a used-up quota
// (its 429 "insufficient_quota"), as far as its link to its docs.
const openAIQuota = `you[■⬝]?exceededyourcurrentquota,pleasecheckyourplanandbillingdetails` +
	`(?:\.formoreinformationonthiserror,readthedocs:https://platform\.openai\.com/docs/guides/error-codes/api-errors)?`

// limitBars are the bars a CLI draws a notice's rows inside, on their left.
const limitBars = "┃│"

// opencodeQuotaRetrying is OpenCode 1.19.6 (and Kilo 7.10, which draws its
// screens) retrying a turn the service turned away for its used-up quota,
// said on its status row led by its spinner ("⬝⬝You⬝exceeded your current
// quota, please check your plan and billing details", then "… click to
// expand) [retrying in 28s attempt #5]"), a cell of the spinner perhaps
// left between its first two words, what comes before the retry cut to the
// row's width. It retries until the quota is raised.
var opencodeQuotaRetrying = retryingAt(onGlyph("■⬝", wholeRows(``,
	openAIQuota+`.{0,200}?\[retrying(?:in`+limitWait+`)?attempt#\d+\]`,
)))

// opencodeQuota is the same CLIs with their retries spent: the service's
// words in the conversation, inside its bar ("┃  You exceeded your current
// quota, …"), wrapped there; the turn over.
var opencodeQuota = onGlyph("┃", wholeRows(`\.?`, openAIQuota))

// harnessLimitNotices are, by CLI, the rows that say it is at its limit —
// its own words, matched from the row's start (after the glyphs it draws
// before them: "⎿", "●", "■", "✕") to the row's end. A sentence that quotes
// them is not them, nor is a row at the input prompt: a person's own text,
// or the conversation repeating what a person typed, starts with the
// prompt's ">" or "›". Words plain enough to end anyone's sentence ("rate
// limit exceeded") count only on the row the CLI draws its notice on, led
// by its glyph; where that glyph is not known, they are not read at all.
//
// What each entry was checked against — a screen captured from the CLI
// itself, or only its source — is in harnesslimit_test.go.
var harnessLimitNotices = map[string][]limitNotice{
	// Claude Code 2.1.303: "You've hit your session limit · resets 3pm
	// (America/Los_Angeles)" — session, weekly, Opus, Sonnet, usage credit,
	// monthly spend, fast; "· progress saved" after it. Its team's or org's
	// budget, credits run out, and the plain headings. Whole rows: what is
	// read here may be acted on, so a sentence that only starts with them is
	// never one.
	"claude": append(append(append(append(onGlyph(claudeNoticeGlyphs, asLast(wholeNotices(claudeHitLimit...))), onGlyph("●", asLast(wholeRows(claudeEndTold, claudeHitLimit...)))...), wholeNotices(
		// Claude Code 2.1.312: what to do next after it ("You're out of
		// usage credits. /model to switch models."). 2.1.326 joins the model
		// switch on with a "/" ("Switch to another model/"), and its action
		// may follow on the same row: only that action's own words. 2.1.336
		// adds "Switch to another model <model> to continue." and a "·
		// /upgrade or /usage-credits to finish what you're working on." form.
		`you.?reoutofusagecredits(?:[.·](?:/modeltoswitchmodels|switchtoanothermodel(?:`+claudeModel+`tocontinue|/(?:(?:run)?/usage-creditstoraiseitandkeepusing`+claudeModel+`(?:orswitchmodelstocontinuethischat)?)?)?|/upgrade(?:or(?:run)?/usage-creditstofinishwhatyou.?reworkingon)?))?`,
		// Claude Code 2.1.330: the same with the command that keeps the
		// model going. (An organization's credits run out is read already,
		// on the notice's own row: claudeHitLimit. "You're out of usage
		// credits. See Usage in Settings" is not a notice: it is the small
		// print under "Not now" in the question "... Switch models?", which
		// is waiting for an answer, not for a limit to reset.)
		`you.?reoutofusagecredits\.run/usage-creditstokeepusing`+claudeModel+`or/modeltoswitchmodels`,
		// Claude Code 2.1.330: work stopped at the spending limit.
		`stopped:thespendinglimitwasreached`,
		// Claude Code 2.1.312: a limit that could not be lifted, and the
		// automatic continue that gave up. Each with its own row ending only.
		// ("Fast mode disabled · Out of usage credits" is not one: fast mode
		// goes off and the session carries on; nor is "Continue now at lower
		// priority …", an option that keeps it going.)
		// Claude Code 2.1.267 calls the limit reset a session limit's
		// ("A session-limit reset isn't available right now.", "Couldn't
		// reset your session limit right now · try again in a moment").
		`couldn.?tresetyour(?:5-hour|session)limitwiththislogin(?:·run/login,thentryagain)?`,
		`a(?:5-hour|session-)limitresetisn.?tavailablerightnow`,
		`couldn.?tresetyoursessionlimitrightnow(?:·tryagaininamoment)?`,
		`automaticcontinuestoppedafterrepeatedusagelimithits(?:·thistaskwillnotresumeonitsown\(/rate-limit-optionstotryagain\))?`,
		// Claude Code 2.1.267: an automatic continue that will not run, the
		// reset too far out or the setting turned off.
		`automaticcontinuestopped·theusagelimitnowresetsmorethan24hoursout,sothistaskwillnotresumeonitsown\(/rate-limit-optionstowaitanyway\)`,
		`automaticcontinuewasturnedoff·thistaskwillnotresumeonitsown(?:\(/rate-limit-optionstowaitanyway\))?`,
		`paused·usagelimit`,
		// Claude Code 2.1.326 words it "Fast limit reached, fast mode
		// paused · resets in 2h". ("Fast mode is busy right now" is not
		// one: fast mode is out for a moment and the session carries on.)
		`fastlimitreached(?:andtemporarilydisabled|,fastmodepaused(?:·resetsin`+limitWait+`)?)`,
		// Claude Code 2.1.317: a goal paused at its limit, waiting for a
		// message after the reset or going on by itself then.
		`goalpaused·usagelimitreached(?:·sendamessageafteritresetstocontinue|·continuesautomaticallywhenitresets)?`,
		// Claude Code 2.1.267: lower-priority mode ended, at the weekly
		// limit, its allowance used, no longer available, or no room for a
		// while: new messages wait for the usage limit. (Its "/low-priority
		// again after <time>" is when to try the mode again, not the reset.
		// "Extra usage is now covering your requests · lower-priority mode
		// ended" is not one: the session goes on.)
		`lower-prioritymodeended·youhavereachedyourweeklyusagelimit`,
		`you.?veusedthisweek.?slower-priorityallowance·lower-prioritymodeended;itisofferedagainafteryourweeklylimitresets`,
		`lower-prioritymodeisnolongeravailable·ithasended;newmessageswaitforyourusagelimittoreset`,
		`noroomforlower-priorityworkforawhile·lower-prioritymodestopped;newmessageswaitforyourusagelimittoreset(?:·/low-priorityagainafter`+limitWhen+`)?`,
		// Claude Code 2.1.317: a group's pooled budget on the Claude apps
		// gateway, with the day and time it resets (UTC).
		`thisrequestexceedsyourgroup.?sbudget\.askyourorganization.?sadminstoraiseit,ortryagainafteritresetson`+limitWhen,
		// Claude Code 2.1.318–322: a model that needs usage credits the
		// session has none of — the one its model policy allows, or the one
		// auto mode would have moved to — and 1M context asked for without
		// them. Each ends the turn, with what to do next and only that.
		`yourmodelpolicyonlyallows`+creditModel+`,whichrequiresusagecredits·/modeltosetitup`,
		`automodedoesn.?trunon`+creditModel+`,and`+creditModel+`requiresusagecredits·/modeltopickanothermodel`,
		`apierror:usagecreditsrequiredfor1mcontext·`+credits1M,
		// Claude Code 2.1.328: usage credits that ran out mid-answer, which
		// ends the turn ("API Error: Usage credits ran out before the
		// response was finished.").
		`(?:apierror:)?usagecreditsranoutbeforetheresponsewasfinished`,
	)...),
		// Bare words that could end any sentence: only on the notice's own row.
		// "Usage limit reached · continuing automatically at 3pm · esc to
		// cancel" is at its limit too: held until then, as any notice with a
		// time is, and going on by itself (not "Fable limit reached ·
		// continuing on Opus …", which goes on now, on another model).
		onGlyph(claudeNoticeGlyphs, asLast(wholeNotices(
			// Claude Code 2.1.333 may go on to say who can add them, then
			// where (claudeAddCredits). 2.1.335 names Claude Code in it and
			// may point at the billing team instead.
			`outofusagecredits(?:forclaudecode)?(?:·(?:whoevermanagesbillingcanaddcredits|askyourbillingteamtoaddcredits)`+claudeAddCredits+`)?`,
			// Claude Code 2.1.335: usage credits turned off for an account,
			// and its credit cap reached for the period. The command that may
			// follow the first is limitCommand's ("· /usage-credits to turn
			// them on").
			`usagecreditsareoff`,
			`yourorganization.?susagecreditcapisreachedforthisperiod(?:\.contactyouradmintoraiseit)?`,
			// (2.1.330 words the going on "set to continue automatically",
			// with no "esc to cancel" after it. 2.1.267 may say "when it
			// resets" or "shortly" for the time, "esc or type to cancel", and
			// "again after you continued", which the setting no longer ends.)
			`usagelimitreached(?:again(?:afteryoucontinued)?)?(?:·continuing(?:automatically(?:at`+limitWhen+`|in`+limitWait+`|whenitresets|shortly)?|shortly)`+
				`·(?:esc(?:ortype)?tocancel|theautomatic-continuesettingnolongerendsthiswait\(escor/rate-limit-optionsstillcan\))`+
				`|·settocontinueautomatically(?:at`+limitWhen+`|in`+limitWait+`)?)?`,
			`(?:fable|opus|sonnet)limitreached`,
			// Claude Code 2.1.312: extra usage, a model's own limit, and its
			// organization's — words an answer may say too (review).
			`you.?reoutofextrausage`,
			`you.?vereachedyour(?:session|weekly|daily|monthly|opus|sonnet|fable|usage)?limit`,
			// (2.1.333 may end it on what to do instead, add credits or ask
			// the billing team to, then where: claudeAddCredits.)
			`yourorganizationisoutofusagecredits(?:\.contactyouradmintoaddmore|·(?:addcredits|askyourbillingteamtoaddcredits)`+claudeAddCredits+`)?`,
			// Claude Code 2.1.319: an organization whose usage is paused,
			// and a goal paused by it.
			`usageispausedforyourorganization(?:\.forhelp,pleasecontactsupport\.?)?`,
			`goalpaused·usageispausedforyourorganization`,
			// Claude Code 2.1.323: a model's limit, or a model that now
			// uses usage credits, and the turn stopped there, nothing sent:
			// the prompt to go on with credits not asked, left unanswered,
			// or closed from Remote Control (claudeCreditStop). Without its
			// tail it is the session going on, on another model.
			`(?:`+creditModel+`limitreached·continuingon`+creditModel+`usesusagecredits|`+creditModel+`nowusesusagecredits)`+claudeCreditStop,
			// Claude Code 2.1.325: the same stop at a model that now
			// requires usage credits (claudeCreditRequired).
			claudeCreditRequired,
			// Claude Code 2.1.323: the API's credit balance too low, drawn
			// on one row that clips what does not fit: the link is gone on
			// a screen too narrow for it.
			// (2.1.341 points at /spending/billing.)
			`creditbalancetoolow·addfunds:(?:https://platform\.claude\.com/(?:settings|spending)/billing)?`,
			// Claude Code 2.1.341: a group's usage limit set to nothing, and
			// the service turned off for the organization, each perhaps with
			// why more is not used (claudeLimitWhy).
			`yourgroup.?susagelimitissetto\$[0-9.,]{1,12}`,
			`thisserviceisdisabledforyourorg(?:anization)?`,
		)))...), claudeRateLimit...),
	// Codex 0.163–0.165: "You’ve hit your usage limit. … try again at 3:05
	// PM." (the time on the next row when it wraps), its workspace's limit
	// and credits, its included usage, and the service's quota. Each with
	// the words it goes on with, and only them.
	"codex": wholeRows(codexEnd,
		`you.?vehityourusagelimit(?:for`+limitModel+`)?(?:\.(?:upgradetoplustocontinueusingcodex\(https://chatgpt\.com/explore/plus\)`+
			`|upgradetopro\(https://chatgpt\.com/explore/pro\),visithttps://chatgpt\.com/settings/usagetopurchasemorecredits`+
			`|visithttps://chatgpt\.com/settings/usagetopurchasemorecredits|togetmoreaccessnow,sendarequesttoyouradmin))?`,
		// Codex 0.169 goes on with what to do about it.
		`usagelimitreached\.you.?vereachedyourusagelimit(?:\.increaseyourlimitstocontinueusingcodex)?`,
		`(?:you.?reoutofcredits\.)?yourworkspaceisoutofcredits\.(?:addcreditstocontinue(?:usingcodex)?`+
			`|askyourworkspaceownertoaddmore(?:\.notifyowner\?)?|askyourworkspaceownertorefillinordertocontinue)`,
		`you.?vereachedyourworkspacecreditlimit`,
		`yourincludedusageisexhausted(?:\.chooseanoptionbelowtocontinue)?`,
		// Codex 0.166: a workspace member at its limit, asked to request
		// more from its owner.
		`requestalimitincreasefromyourownertocontinueusingcodex(?:\.requestincrease\?)?`,
		`quotaexceeded\.checkyourplanandbillingdetails`,
		// Codex 0.172: an API key's, project's or organization's spend
		// limit.
		`yourapi(?:key|project|organization)hasreacheditsspendlimit`,
	),
	// Gemini CLI 0.64–0.66: "Usage limit reached for gemini-2.5-pro.", then
	// "Access resets at 3:05 PM PDT." on a row of its own; its daily quota;
	// a rate limit, and what it says to do about one. Its errors are led by
	// "✕".
	"gemini": append(wholeRows(`\.?`,
		`usagelimitreachedfor`+limitModel,
		`youhaveexhaustedyourdailyquotaonthismodel`,
		`ratelimitexceeded\.tryagainlater`,
		`pleasewaitandtryagainlater\.toincreaseyourlimits,requestaquotaincreasethrough(?:aistudio|vertex),orswitchtoanother/authmethod`,
	), onGlyph("✕", wholeRows(`\.?`,
		`ratelimitexceeded`,
	))...),
	// Qwen Code 0.25–0.26: the service's 429 in its error line, and what it
	// adds; its own quota's and rate limit's words. Its errors are led by
	// "✕" (and "[API Error: …]").
	"qwen": append(append(wholeRows(`\.?`,
		`apierror:.{0,200}\(status:429\)\]`,
		`possiblequotalimitationsinplaceorslowresponsetimesdetected\.pleasewaitandtryagainlater`,
		`ratelimitexceeded\.(?:pleasewaitandtryagain|tryagainlater)`,
		`modelapiratelimitexceeded\(http429\)(?:\.waitandtryagainlater)?`,
		`qwenoauthquotaexceeded`,
	), onGlyph("✕", wholeRows(`\.?\]?`,
		`(?:apierror:)?quotaexhausted`,
		`(?:apierror:)?ratelimitexceeded`,
		// Qwen Code 0.26.9: its credits used up (the weekly ones too), with
		// what to do next, and when they come back; led by ✕ as its other
		// notices are.
		`you.?veusedupyour(?:weekly)?credits\.(?:pleasetryagainafterthereset|youcanwaitorrun/upgradetogetmorecredits)`,
		`yourcreditsareexpectedtoresetin`+limitWait,
	))...), onGlyph("✕", wholeRows(qwenErrorEnd,
		// Qwen Code 0.27.2, as its screen shows it: inside its API error,
		// when they come back said in the same sentence, then the request's
		// id and its retry hint ("✕ [API Error: You've used up your credits.
		// Your credits are expected to reset in 3 hours. Please try again
		// after the reset. (request_id: …)] (Press Ctrl+Y to retry)").
		`apierror:you.?veusedupyour(?:weekly)?credits\.(?:yourcreditsareexpectedtoresetin`+limitWait+`\.)?`+
			`(?:pleasetryagainafterthereset|youcanwaitorrun/upgradetogetmorecredits)`,
	))...),
	// OpenCode 1.19: "Usage limit reached. It will reset in 3 hours 20
	// minutes." (a model's name may lead it), what to do now, its Go and
	// free plans', a rate limit.
	"opencode": append(append(append(modelLed(wholeRows(`\.?`,
		`(?:`+limitModel+`)?usagelimitreached\.(?:itwillresetin`+limitWait+`\.)?tocontinueusingthismodelnow,enableusagefromyouravailablebalance`,
		`(?:`+limitModel+`)?usagelimitreached\.itwillresetin`+limitWait,
	)), retryingAt(onGlyph("■⬝", wholeRows(``,
		// 1.19.6 retries a turn at its limit until the limit resets, and says
		// so on its status row, led by its spinner ("■■Usage limit reached. It
		// will reset in 3 hours 20 minutes. To continue using … [retrying in
		// 3h 19m attempt #1]"); a cell of the spinner may be left between its
		// first two words. What comes between the reset and the retry is
		// cut to the row's width.
		`(?:`+limitModel+`)?usage[■⬝]?limitreached\.itwillresetin`+limitWait+`\..{0,200}?\[retrying(?:in`+limitWait+`)?attempt#\d+\]`,
	)))...), append(opencodeQuotaRetrying, opencodeQuota...)...), wholeRows(`\.?`,
		`golimitreached`,
		`freelimitreached`,
		`freeusageexceeded(?:,subscribetogo)?`,
		`ratelimitexceeded,retryin`+limitWait,
		`quotaexceeded\.checkyourplanandbillingdetails`,
	)...),
	// Kilo 7.10 draws OpenCode's screens: its used-up quota, retried and
	// given up on.
	"kilo": append(opencodeQuotaRetrying, opencodeQuota...),
	// goose 1.55–1.56: its own words, inside "Ran into this error: …" (the
	// service's 429 after it) or bare where they are its own.
	"goose": wholeRows(`\.?`,
		`ranintothiserror:(?:ratelimitexceeded|creditsexhausted)(?::429toomanyrequests)?`,
		`(?:ranintothiserror:)?ratelimited—waitamomentandtryagain`,
		`creditsexhausted`,
		`pleaseaddcreditstoyouraccount,thenresendyourmessagetocontinue`,
	),
	// Crush 0.98 has no notice of its own: under "Provider Error" it shows
	// the service's message. OpenAI's and Anthropic's words for a limit.
	"crush": notices(
		`youexceededyourcurrentquota`,
		`ratelimitexceeded`,
		`(error:)?rate_limit_error`,
	),
	// Droid 1.31.0: its free usage used up, a system message that ends the
	// turn ("You're out of free usage."), read with what it says next: its
	// "To keep going:" over the ways to go on, or its service's own words.
	// The headline alone is words an answer may say: not read. And its
	// banner over the input box with no plan and no key of its own.
	"droid": wholeRows(`\.?`,
		`you.?reoutoffreeusage\.(?:tokeepgoing:|connectchatgptoraddyourownapikeytokeepgoing)`,
		`noplanyet\.togetreplies,addyourownapikeywith/model→managecustommodels,orsubscribewith/billing`,
	),
	// Cursor CLI: the limit's words come from its service; the client's own,
	// for a usage or rate limit, are what to do about it.
	"cursor-agent": wholeRows(`\.?`,
		`upgradeyourplantocontinue`,
	),
	// Amp 0.0.1793131239: out of credits, what to do about it, its rate
	// limit and quota. ("You've reached your free usage limit" and "You've
	// exceeded your usage limit of $20" are words an answer may say too, and
	// the mark Amp draws before its notices is not known: not read.) Amp
	// 0.0.1794945632 names the plan it offers next, whichever that is
	// ("Upgrade to Megawatt for more included usage, ..."), and has a
	// monthly twin that ends "or add paid credits to continue now". Where a
	// workspace caps its members at their tier's usage, the monthly limit
	// ends "or wait for your tier to reset", and the row under it says to
	// wait or ask a workspace admin. (Its headline names the plan: not read.)
	"amp": wholeRows(`\.?`,
		`youareoutofcredits\.addpaidcreditsorchooseapaidtier`,
		`addcreditstokeepusingamp(?:rightnow,orwaituntilthenexthourstartsformorefreeusage)?`,
		`upgradetoapaidtier,oraddcreditstokeepusingamp`,
		`upgradeto[a-z0-9]{1,24}formoreincludedusage,or(?:addcreditstokeepusingamp|addpaidcreditstocontinuenow|waitforyourtiertoreset)`,
		`waitforyourtiertoresetoraskaworkspaceadmintoadjustthislimit`,
		`ratelimitexceeded\.tryagainshortly`,
		`usagequotaexceeded`,
		// Amp's "Workspace Requires a Subscription" dialog: no subscription
		// or connection of the person's serves the model, and what to do
		// about it. The dialog's heading is words anyone may write: not
		// read.
		`yourworkspaceallowsmodelsonlythroughsubscriptionsandmodelproviderconnections,andnoneofyoursservesthismodel\.`+
			`connectone,switchmodels,orwaitforyoursubscription.?susagelimittoreset`,
	),
	// pi 1.4: its monthly limit, a ChatGPT plan's or workspace's, and a
	// Hugging Face rate limit with when to retry. pi 1.9 reads a Google AI
	// Ultra plan's own monthly allowance, told apart from a Gemini API key:
	// at the limit it passes on the service's 429 and adds its own hint on
	// the same row — "429 <Google's words> Monthly Google AI Ultra allowance
	// reached (resets in <dur>). Use a Gemini API key until then. Learn more:
	// https://ai.dev/connect", or, where Google's words already say the
	// allowance is reached, "429 <Google's words> Resets in <dur>. Learn
	// more: https://ai.dev/connect". Read from the 429, through the service's
	// words (a bounded gap, never an open tail) to the hint's own address;
	// the reset time read from "resets in <dur>" as the other rows are.
	"pi": wholeRows(`\.?`,
		`monthlyusagelimitreached`,
		`you(?:have|.?ve)hityourchatgptusagelimit`,
		`you.?vereachedyourchatgptworkspace.?susagelimit\.askyourworkspaceadmintoincreaseitatadmin\.openai\.com→workspace→usagelimits`,
		`huggingfaceratelimitreached(?:;retryin`+limitWait+`)?`,
		`429.{0,160}?(?:monthlygoogleaiultraallowancereached\(resetsin`+limitWait+`\)\.useageminiapikeyuntilthen|resetsin`+limitWait+`)\.learnmore:https://ai\.dev/connect`,
		// pi 1.10: an OpenAI-compatible service's used-up quota, its answer
		// shown as it came ("Error: 429: {"message":"You exceeded your current
		// quota, …","type":"insufficient_quota",…}"), wrapped over the rows
		// below.
		`error:429:\{"message":"`+openAIQuota+`\.","type":"insufficient_quota","param":null,"code":"insufficient_quota"\}`,
	),
	// Copilot CLI 1.0.106: its own rate limits, a session's, a week's or a
	// model's, then what to do about one, and where to read more. And Copilot
	// Free's month of chat requests used up.
	// 1.0.129 on a provider of its own (COPILOT_PROVIDER_BASE_URL) gives up
	// on a used-up quota after its retries: "✗ Failed to get response from
	// the AI model; retried 5 times (total retry wait time: 55.23 seconds)
	// Last error: 429 You exceeded your current quota, …".
	"copilot": wholeRows(`\.?`,
		`you.?ve(?:hityour(?:session)?ratelimit|hittheratelimitforthismodel|reachedyourweeklyratelimit)`+
			`(?:\.(?:please(?:switchmodelsor)?waitforyourlimittoreset)(?:orswitchtoautomodeltocontinue)?)?`+
			`(?:\.?learnmore\(https://docs\.github\.com/copilot/concepts/rate-limits\))?`,
		`you.?vebeenratelimitedonthecurrentmodel\.wouldyouliketoswitchto[a-z0-9.\-]{1,40}tocontinue\?`,
		`you.?veusedallyourcopilotfreechatrequestsforthemonth`,
		`failedtogetresponsefromtheaimodel;retried\d{1,3}times\(totalretrywaittime:[0-9.]{1,12}seconds\)lasterror:429`+openAIQuota,
	),
	// Antigravity 1.4: out of credits, as its status row says it. 1.5.11
	// stops the turn at once on a used-up daily quota, a spend cap or
	// prepaid credits gone: its error row, led by "⚠", with the service's
	// 429 and RESOURCE_EXHAUSTED in it ("⚠ agent executor error: generating
	// and executing: Error 429, Message: …, Status: RESOURCE_EXHAUSTED,
	// Details: …"). A per-minute limit it waits out, the turn going on
	// ("Model unavailable (attempt 1/9), retrying in 33s..."): not one.
	// 1.5.18 says two of them in sentences of its own: an organization's
	// prepaid balance used up, and a model's quota used up. Each is the
	// whole row, written as the CLI writes it. 1.5.29 adds a third, a quota
	// used up until a time it names ("You've reached your quota limit.
	// Resets <when>.", or with the quota's name: "You've reached your <name>
	// quota limit. Resets <when>."), its reset time read as any other.
	"agy": append(append(append(append(onCased("AI: Out of credits", wholeRows(`\.?`,
		`ai:outofcredits`,
	)), onCased("Your organization", wholeRows(`\.?`,
		`yourorganization.?sprepaidbalanceisinsufficient\.contactyouradministratortoaddfunds`,
		// 1.5.30 says it this way too (prepaid AI credits gone).
		`yourorganizationisoutofprepaidaicredits\.contactyouradministratortoaddmorecredits`,
	))...), onCased("You have exhausted your quota", wholeRows(`\.?`,
		`youhaveexhaustedyourquotaonthismodel`,
	))...), onCased("You've reached your", wholeRows(`\.?`,
		`you.?vereachedyour(?:[a-z0-9.\-]{1,40})?quotalimit\.resets(?:in`+limitWait+`|`+limitWhen+`)`,
	))...), spanning("⚠",
		`agentexecutorerror:generatingandexecuting:error429,message:.{1,300}?,status:resource_exhausted(?:,|$)`,
	)...),
	// Kiro CLI 3.2: its rate limit (the warning sign before it is not
	// needed), and its monthly requests, perhaps with when they reset.
	"kiro": append(wholeRows(`\.?`,
		`kiroratelimitreached:?`,
		// Kiro CLI 3.6 says it this way.
		`thecloudserviceisrate-limitingrequests\.waitamomentandretry`,
		`monthlyrequestlimitreached(?:-thelimitsreseton\d{1,2}/01)?`,
		// Its throttle row (3.6.2 and 3.7.0). ("Too many requests — please try
		// again later." is its feedback form's: not read.)
		`toomanyrequestshavebeensentrecently,pleasewaitandtryagainlater`,
		// Kiro 3.9.0, routing through an organization's gateway, when that
		// gateway's budget runs out: "Your organization’s gateway budget is
		// used up (HTTP 407). Ask your administrator to raise it." (the
		// "(HTTP …)" is dropped when there is no status code).
		`yourorganization.?sgatewaybudgetisusedup(?:\(http\d{3}\))?\.askyouradministratortoraiseit`,
	), wholeRows(`\.?`+kiroRequestEnd,
		// Kiro 3.7.0's newer agent ends a turn on a row of its own: a usage
		// limit by the hour, day, week or month, or none named; its overage
		// limit; credits or requests used faster than its rate limit allows.
		// None says when it resets ("up to 5 minutes" is how long to wait,
		// not a time). Its "Retrying in N seconds" and high-load rows go on
		// by themselves: not read.
		`you.?vereachedyour(?:hourlyusagelimit\.pleasereturnsoon|dailyusagelimit\.pleasereturntomorrow|weeklyusagelimit\.pleasereturnnextweek|monthlyusagelimit\.pleasereturnnextmonth)tocontinuebuilding`,
		`you.?vereachedyourusagelimit\.thanksforusingkiro-pleasereturnsoontocontinuebuilding`,
		`you.?vereachedyouroveragelimit`,
		`you.?reusingcreditsfasterthanyourratelimitallows\.pleasewait(?:upto(?:aminute|anhour|\d{1,3}(?:minutes|hours))|afewminutes)beforetryingagain`,
		`you.?resendingrequestsfasterthanyourratelimitallows\.waitamomentbeforetryingagain,orrunfewersessionsatthesametime`,
		`toomanyrequests,pleasewaitbeforetryingagain`,
	)...),
}

// The limit reader reads every CLI's marks together (screenMarks,
// harnessscreen.go): a person's text (prompt) and a CLI's status row
// (status).

// limitQuoteGlyphs open a quote: a row that starts with one quotes a notice
// (an agent's answer, a test's string), never is one.
const limitQuoteGlyphs = "\"'`“”‘’«"

// limitProseGlyphs open a list item (Codex's "•" too), a heading or a table
// cell: an agent's own text, never a notice (review).
const limitProseGlyphs = "-*#|•"

// limitEchoAnswerMarks open what answers a message: Claude Code's reply and
// its tool's or notice's output. Only they end an echo.
var limitEchoAnswerMarks = harnessCLIMarks["claude"].reply + harnessCLIMarks["claude"].sub

// limitWrapRows is how many rows under a notice's first it may wrap onto:
// Codex's longest, its links and its time, on a phone's narrow screen.
const limitWrapRows = 4

// harnessLimitIn reports whether the bottom of a screen has the CLI here
// saying it is at its limit, and when that resets (zero when it does not
// say, or the time cannot be read). prog is the program running here; ""
// when not known, and then every CLI's notices count.
func harnessLimitIn(tail, prog string, now time.Time) (bool, time.Time) {
	n, at, _ := harnessLimitNoticesIn(tail, prog, now)
	return n > 0, at
}

// harnessLimitNoticesIn is harnessLimitIn with how many notices the screen
// shows — a notice from before the agent worked again stays in its
// conversation, and only one more than those is news — and whether the
// lowest of them answers the last message the screen shows: it is below
// that message's echo. Counted, a screen full of notices reads the same
// after one more (the rows read are few: the oldest goes as the newest
// comes); placed, the newest answers the last message (review). False with
// no echo on the screen: a harness that echoes
// none, or one scrolled away.
func harnessLimitNoticesIn(tail, prog string, now time.Time) (int, time.Time, bool) {
	s := harnessLimitScan(tail, prog, now)
	return s.n, s.at, s.answered
}

// limitScan is what harnessLimitScan reads off a screen: how many notices
// (n), when the limit resets (at), whether the lowest answers the last
// message (answered), whether the lowest says its turn is retrying at
// the limit (retrying), and which rate limit's it is, if one's (rate).
type limitScan struct {
	n                  int
	at                 time.Time
	answered, retrying bool
	rate               string
}

// harnessLimitScan is harnessLimitNoticesIn's reading, with whether the
// lowest notice is one drawn while its turn retries.
func harnessLimitScan(tail, prog string, now time.Time) limitScan {
	if !isAgentProgram(prog) {
		prog = ""
	}
	count, at, retrying, rate := 0, time.Time{}, false, ""
	lowestNotice, lowestEcho, noticeRows := -1, -1, 0
	rows := strings.Split(tail, "\n")
	if prog == "copilot" {
		// Copilot CLI 1.0.129 edges each conversation row with its sidebar's
		// "┃", at the screen's right: not the row's words.
		for i, r := range rows {
			rows[i] = strings.TrimRight(strings.TrimRight(r, " "), "┃")
		}
	}
	for i, row := range rows {
		rest := rows[i+1:]
		if inner, under, ok := limitBoxOpening(rows, i); ok {
			row, rest = inner, under
		}
		flat := strings.ToLower(strings.Join(strings.Fields(row), ""))
		if flat == "" {
			continue
		}
		lead := strings.IndexFunc(flat, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
		if lead < 0 {
			continue
		}
		if strings.ContainsAny(flat[:lead], screenMarks.prompt) {
			// A person's text, at the prompt or echoed. An echo is a message
			// the agent was sent; its input box (the rule right under it, or
			// nothing: the cursor's row) is not one.
			if limitEchoRow(rows[i+1:]) {
				lowestEcho = i
			}
			continue
		}
		if strings.ContainsAny(flat[:lead], limitQuoteGlyphs) {
			continue // quoted
		}
		if strings.ContainsAny(flat[:lead], limitProseGlyphs) {
			continue // a list, a heading, a table
		}
		core := flat[lead:]
		// A long notice wraps (on a narrow screen, onto several rows), and
		// Gemini CLI says the time on a row of its own: the rows below it are
		// read with it.
		below := rest[:min(1+limitWrapRows, len(rest))]
		// One drawn inside a bar (OpenCode's "┃") wraps inside it: the bar
		// on the rows it wraps onto is not its words.
		bar := strings.ContainsAny(flat[:lead], limitBars)
		var more []string
		for _, next := range below[:min(limitWrapRows, len(below))] {
			m := strings.ToLower(strings.Join(strings.Fields(next), ""))
			if bar {
				m = strings.TrimLeft(m, limitBars)
			}
			more = append(more, m)
		}
		ok, used, n := limitRowIn(flat[:lead], core, row, more, rest, prog)
		if !ok {
			continue
		}
		// The lowest notice is the latest: its reset time is the one that
		// stands.
		count++
		lowestNotice, noticeRows, retrying, rate = i, used, n.retrying, n.rate
		// When it resets: from the rows it took, or the two under it (where
		// Gemini CLI says it), never further.
		said := core + strings.Join(more[:max(used, min(2, len(more)))], "")
		if t := parseLimitReset(said, now); !t.IsZero() {
			at = t
		}
	}
	if prog == "" || prog == "claude" {
		if said := claudeFooterLimit(rows); said != "" {
			// Waiting to go on by itself, it is at its limit: said under its
			// input box, the latest thing on the screen.
			count++
			if t := parseLimitReset(said, now); !t.IsZero() {
				at = t
			}
			return limitScan{n: count, at: at, answered: true}
		}
	}
	if lowestNotice < 0 {
		return limitScan{n: count, at: at}
	}
	if lowestEcho >= 0 {
		return limitScan{n: count, at: at, answered: lowestNotice > lowestEcho, retrying: retrying, rate: rate}
	}
	// No echo in view: a long message's first row (its only one at the
	// prompt's mark) scrolled above the rows read (review). Then the notice
	// answers it if it is the last thing above the
	// input box — not if the agent's work followed it.
	return limitScan{n: count, at: at, answered: limitLastAboveBox(rows[lowestNotice+1+noticeRows:]), retrying: retrying, rate: rate}
}

// limitBoxOpening reads a dialog a CLI draws in a box of its own: Gemini
// CLI 0.74 asks what to do at its usage limit in one ("Usage limit reached
// for <model>." and "Access resets at <time>." over "1. Keep trying" / "2.
// Stop"), each row framed "│ … │". When rows[i] is the first row of words in
// such a box — under its top edge ("╭"), with only empty framed rows
// between — it is that row inside its frame (inner), and under is the
// box's rows below it, each inside its frame, to the box's bottom edge.
// Only the box's first row: one that opens with another row of words (a
// tool's row over its output: "│ ✓  Shell cat notes.txt │") is not a
// notice of the CLI's own, nor is a box inside another ("│ │ … │ │").
func limitBoxOpening(rows []string, i int) (inner string, under []string, ok bool) {
	inner, ok = limitUnframe(rows[i])
	if !ok || inner == "" {
		return "", nil, false
	}
	top := false
	for j := i - 1; j >= 0 && !top; j-- {
		top = strings.HasPrefix(strings.TrimSpace(rows[j]), "╭")
		if in, framed := limitUnframe(rows[j]); !top && (!framed || in != "") {
			return "", nil, false
		}
	}
	if !top {
		return "", nil, false
	}
	for _, r := range rows[i+1:] {
		in, framed := limitUnframe(r)
		if !framed {
			break // its bottom edge, or the box cut off
		}
		under = append(under, in)
	}
	return inner, under, true
}

// limitUnframe is a row framed "│ … │", once, inside its frame.
func limitUnframe(r string) (string, bool) {
	in, cut := strings.CutPrefix(strings.TrimSpace(r), "│")
	if !cut {
		return "", false
	}
	if in, cut = strings.CutSuffix(in, "│"); !cut {
		return "", false
	}
	in = strings.TrimSpace(in)
	if strings.HasPrefix(in, "│") || strings.HasSuffix(in, "│") {
		return "", false
	}
	return in, true
}

// claudeWaitFooter is what Claude Code's footer says while it waits to go on
// by itself after a usage limit, flattened (2.1.312, its "limit-status" and
// "limit-next" rows): "Usage limit reached · limit resets 3pm", "Continuing
// automatically at 3pm · Esc to cancel".
var claudeWaitFooter = regexp.MustCompile(`^(?:usagelimitreached(?:·limitresets` + limitWhen + `)?` +
	`|continuing(?:automatically(?:at` + limitWhen + `|whenitresets)|shortly)·esctocancel)$`)

// limitFooterGap is the run of spaces between a status row's parts.
var limitFooterGap = regexp.MustCompile(`\s{2,}`)

// claudeFooterLimit is what Claude Code's footer says of a usage limit it
// waits out, flattened, or "": read only under its input box, where an
// answer never is, each row whole or as its status row's right-hand part
// ("⏵⏵ auto mode on (shift+tab to cycle)    Usage limit reached · …").
// The footer is the screen's last rows: under it, a program drawn over
// Claude Code (an editor's "~" rows, a dialog's border, a file's name in
// quotes) says the box above is not Claude's live one (review).
func claudeFooterLimit(rows []string) string {
	said := ""
	for _, r := range rows[claudeBoxEnd(rows)+1:] {
		t := strings.TrimSpace(r)
		if claudeFooterNeverRow(r, t) {
			return ""
		}
		parts := limitFooterGap.Split(t, -1)
		if end := strings.ToLower(strings.Join(strings.Fields(parts[len(parts)-1]), "")); claudeWaitFooter.MatchString(end) {
			said += end
		}
	}
	return said
}

// claudeFooterNever open rows Claude Code's footer never draws: an editor's
// empty lines, a box's border, a quote.
const claudeFooterNever = "~│╭╰┃┌└" + limitQuoteGlyphs

// claudeFooterNeverRow says whether a row (r as drawn, t trimmed) is one
// Claude Code's footer never draws: one claudeFooterNever opens, or, at the
// row's start, an editor's mode ("-- INSERT --") or a pager's prompt (":",
// "(END)"), padded or not, the mode perhaps with more after it ("--
// INSERT --recording @q"). Claude Code indents its footer, its own vim mode
// ("-- INSERT --") too (review).
func claudeFooterNeverRow(r, t string) bool {
	return strings.ContainsAny(firstRune(t), claudeFooterNever) ||
		!strings.HasPrefix(r, " ") && (t == ":" || t == "(END)" || editorModeRe.MatchString(t))
}

// editorModeRe is an editor's mode at its row's start: "-- INSERT --".
var editorModeRe = regexp.MustCompile(`^-- [A-Z]+(?: [A-Z]+)* --`)

// claudeBoxEnd is the row of the rule that closes Claude Code's lowest input
// box (a rule, its prompt "❯" at the row's start, perhaps a draft's rows, a
// rule), or the screen's last row when it shows none: nothing is under it.
// Its end is the first row under the prompt that is the same rule as the
// one above it, as Claude Code draws both: a draft's rules are indented (a
// pasted screen), and a status line's own bar comes after it. A screen
// redrawn at a new width may leave the two unlike: then the first rule
// under it. Only the lowest box counts: one above it is an older frame
// (review).
func claudeBoxEnd(rows []string) int {
	for i := len(rows) - 1; i > 0; i-- {
		top := strings.TrimRight(rows[i-1], " ")
		if !strings.HasPrefix(rows[i], "❯") || !attnIsRule(top) {
			continue
		}
		end := -1
		for j := i + 1; j < len(rows); j++ {
			if strings.TrimRight(rows[j], " ") == top {
				return j
			}
			if end < 0 && attnIsRule(rows[j]) {
				end = j
			}
		}
		if end >= 0 {
			return end
		}
		break
	}
	return len(rows) - 1
}

// limitLastAboveBox says whether rows, those under a notice, are its input
// box and what is drawn with it: a rule, then its prompt row — with only a
// turn's time ("✻ Churned for 0s") between.
func limitLastAboveBox(rows []string) bool {
	for i, r := range rows {
		t := strings.TrimSpace(r)
		switch {
		case t == "":
			continue
		case attnIsRule(r):
			for _, b := range rows[i+1:] {
				if b := strings.TrimSpace(b); b != "" {
					return strings.ContainsAny(firstRune(b), screenMarks.prompt)
				}
			}
			return false
		case limitUnderNotice(t):
			continue
		default:
			return false
		}
	}
	return false
}

func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return ""
}

// limitUnderNotice says whether t, a row trimmed, is one drawn under a
// notice before its prompt: a turn's time line ("✻ Churned for 0s"), or the
// notice's own hint ("/upgrade to increase your usage limit.", "Run
// /usage-credits to ask your admin for more"), named and whole: a sentence
// that starts with a command ("/usage shows how much is left") is not one
// (review).
func limitUnderNotice(t string) bool {
	flat := strings.ToLower(strings.Join(strings.Fields(t), ""))
	return strings.ContainsAny(firstRune(t), screenMarks.status) || limitHintRe.MatchString(flat) ||
		!strings.ContainsAny(firstRune(t), screenMarks.reply) && limitTalkRe.MatchString(flat)
}

// limitTalkRe is a row, flattened, that speaks of the limit itself or of
// waiting it out, in the words a CLI's hint and status rows under its
// notice use, whatever they say around them and whatever glyph leads them:
// Claude Code 2.1.341's "/upgrade to increase your usage limit.", "Your
// admin can enable extra usage at", "∷ Usage limit reached · set to continue
// automatically at 7:43pm", "∷ Automatic continue cancelled ·
// /rate-limit-options to wait again". Never an answer's row (its reply
// mark): the agent going on under an old notice is not at its limit.
var limitTalkRe = regexp.MustCompile(`usagelimit|extrausage|/rate-limit-options|/upgrade|continueautomatically|automaticcontinue`)

// limitDialogEdge is the top edge of a dialog Claude Code draws under its
// notice (its weekly limit asks "What do you want to do?" there): what is
// under it is the dialog's, the CLI's own.
const limitDialogEdge = "▔"

// limitHintRe is a notice's hint on a row of its own, flattened: the
// commands limitCommand names, with only their own words, or "/upgrade to
// increase your usage limit."
var limitHintRe = regexp.MustCompile(`^(?:run)?(?:/upgradetoincreaseyourusagelimit|` +
	strings.TrimSuffix(strings.TrimPrefix(limitCommand, `(?:[·.](?:run)?`), `)?`) + `)\.?$`)

// limitAnswerEnds says whether rows, those under a notice, end its answer:
// up to the prompt (its mark at the row's start, not an answer's indented
// "> " quote), or the screen's end, only rows with no words (a box's rule),
// a turn's time line, the notice's hint and status rows (limitUnderNotice)
// and the link a hint wraps onto, or a dialog the CLI draws under it. A row
// of words, the answer going on, says not.
func limitAnswerEnds(rows []string) bool {
	hint := false
	for _, r := range rows {
		t := strings.TrimSpace(r)
		switch {
		case strings.ContainsAny(firstRune(r), screenMarks.prompt), strings.HasPrefix(t, limitDialogEdge):
			return true
		case limitUnderNotice(t):
			hint = true
		case !strings.ContainsFunc(t, func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }):
			hint = false
		case hint && !strings.ContainsAny(t, " "):
			// A hint's link, wrapped onto a row of its own.
			hint = false
		default:
			return false
		}
	}
	return true
}

// limitEchoRow says whether a row at a prompt's mark, with below rows,
// echoes a message sent — not the input box. A message's rows go on as
// plain text either way; under an echo comes what answered it, a row
// opening with its glyph ("⎿", "●"), and under the box its rule, or
// nothing (the cursor's row). A person's draft of many rows in the box is
// not an echo (review).
func limitEchoRow(below []string) bool {
	for _, r := range below {
		t := strings.TrimSpace(r)
		if t == "" {
			continue
		}
		if attnIsRule(r) {
			return false
		}
		if strings.ContainsAny(firstRune(t), limitEchoAnswerMarks) {
			return true
		}
		// The message's own rows: its words, a list's "- ", a code line's
		// backtick — a draft in the box has them too (review).
	}
	return false
}

// limitRowMark says whether r, a lower-case letter to Unicode, is a mark a
// CLI leads a row of its own with: Gemini CLI 0.74's info rows open with
// "ℹ" ("ℹ This request failed. …", under its error and the notice that
// goes with it), a symbol Unicode files as a lower-case letter. A row it
// leads starts a row of its own, never a sentence going on from the one
// above.
func limitRowMark(r rune) bool { return r >= 0x2100 && r <= 0x214f } // Letterlike Symbols

// limitHintStarts open a row a CLI draws under its notice, in lower case:
// a key to press, a command to run (review).
var limitHintStarts = []string{"esc ", "ctrl", "run /", "press ", "enter to", "tab to", "shift+"}

// limitJoinMax is the longest a notice reads, flattened, with the rows it
// wraps onto (Codex's, with its links, is under 250): rows are joined only
// up to it, so a screen of long rows is read as fast as one of short ones.
const limitJoinMax = 320

// limitRowIn reports whether a row (core: from its first letter or digit;
// lead: the marks before it; row: as drawn) is a limit notice of prog; of
// any CLI when prog is "". more are the rows below it, flattened, that a
// whole notice may wrap onto; used, how many it did. rest are the rows
// under it as drawn. n: the notice matched, for what it says of the limit
// (limitNotice.retrying, rate).
//
// A whole notice is a CLI's own row: it starts with a capital or a digit (a
// row that starts in lower case goes on a sentence from the row above), and
// the row after it does not go on in lower case — that is a sentence
// wrapping on, unless it is a hint the CLI draws under its notice ("esc to
// interrupt", "run /usage-credits …").
func limitRowIn(lead, core, row string, more, rest []string, prog string) (ok bool, used int, n limitNotice) {
	below := rest[:min(limitWrapRows+1, len(rest))]
	first := strings.IndexFunc(row, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
	ownRow := first >= 0 && !unicode.IsLower([]rune(row[first:])[0])
	drawn := strings.Join(strings.Fields(row), " ")
	goesOn := func(used int) bool {
		if used >= len(below) {
			return false
		}
		t := strings.TrimSpace(below[used])
		r := []rune(t)
		if len(r) == 0 || !unicode.IsLower(r[0]) || limitRowMark(r[0]) {
			return false
		}
		for _, h := range limitHintStarts {
			if strings.HasPrefix(t, h) {
				return false
			}
		}
		return true
	}
	joins := []string{core}
	for _, m := range more {
		j := joins[len(joins)-1] + m
		if len(j) > limitJoinMax {
			break
		}
		joins = append(joins, j)
	}
	match := func(ns []limitNotice) (bool, int, limitNotice) {
		for _, n := range ns {
			if n.glyph != "" && !strings.ContainsAny(lead, n.glyph) {
				continue
			}
			if n.spans {
				if lead != n.glyph {
					continue
				}
				for used, j := range joins {
					if n.re.MatchString(j) {
						return true, used, n
					}
				}
				continue
			}
			if !n.whole {
				if n.re.MatchString(core) {
					return true, 0, n
				}
				continue
			}
			own := ownRow || n.modelLead && first >= 0 && modelLeads(row[first:])
			if !own || (n.cased != "" && !strings.Contains(drawn, n.cased)) {
				continue
			}
			for used, j := range joins {
				if n.re.MatchString(j) && !goesOn(used) && (!n.last || limitAnswerEnds(rest[min(used, len(rest)):])) {
					return true, used, n
				}
			}
		}
		return false, 0, limitNotice{}
	}
	if prog != "" {
		return match(harnessLimitNotices[prog])
	}
	for _, ns := range harnessLimitNotices {
		if ok, used, n := match(ns); ok {
			return true, used, n
		}
	}
	return false, 0, limitNotice{}
}

// ---- when it resets ---------------------------------------------------------

// A notice says when the limit resets in one of three ways, each read from
// the flattened row (no spaces: "resets1:30pm(america/los_angeles)"):
//   - a clock time, perhaps a date and a zone: "resets 1:30pm",
//     "resets at 2pm (Europe/London)", "try again at 3:05 PM",
//     "resets Oct 20, 1pm";
//   - a wait: "try again in 2h 5m", "in 4 days 2 hours 5 minutes";
//   - an instant: "2026-10-20T14:00:00Z", "2026-10-20 14:00 UTC".
var (
	limitISORe   = regexp.MustCompile(`(\d{4}-\d{2}-\d{2})[t ]?(\d{1,2}:\d{2}(?::\d{2})?)(z|utc|[+-]\d{2}:?\d{2})?`)
	limitWaitRe  = regexp.MustCompile(`(?:tryagain|retry|resets?|available|automatically)(?:in|after)((?:\d+(?:days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s),?(?:and)?)+)`)
	limitWaitPt  = regexp.MustCompile(`(\d+)(days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)`)
	limitClockRe = regexp.MustCompile(`(?:resets?|resetsat|resetat|tryagainat|availableat|at)(?:on)?(?:(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*(\d{1,2})(?:st|nd|rd|th)?,?(\d{4})?(?:at)?)?(\d{1,2})(?::(\d{2}))?(am|pm)?(?:\(([a-z0-9_+\-/]+)\)|(utc|gmt|[pmce][sd]t|bst|cet|cest))?`)
)

// limitWaitMax is the longest wait a notice is taken to give: a plan's
// longest window is a month; "in 99999 days" is no reset time.
const limitWaitMax = 31 * 24 * time.Hour

// parseLimitReset reads when a limit resets from a flattened notice row; zero
// when it does not say, or says it in a way not read here.
func parseLimitReset(flat string, now time.Time) time.Time {
	if m := limitISORe.FindStringSubmatch(flat); m != nil {
		if t, ok := limitISO(m, now); ok {
			return t
		}
	}
	if m := limitWaitRe.FindStringSubmatch(flat); m != nil {
		var d time.Duration
		for _, p := range limitWaitPt.FindAllStringSubmatch(m[1], -1) {
			n, _ := strconv.Atoi(p[1])
			switch p[2][0] {
			case 'd':
				d += time.Duration(n) * 24 * time.Hour
			case 'h':
				d += time.Duration(n) * time.Hour
			case 'm':
				d += time.Duration(n) * time.Minute
			case 's':
				d += time.Duration(n) * time.Second
			}
		}
		if d > 0 && d <= limitWaitMax {
			return now.Add(d).Truncate(time.Second)
		}
	}
	for _, m := range limitClockRe.FindAllStringSubmatch(flat, -1) {
		if t, ok := limitClock(m, now); ok {
			return t
		}
	}
	return time.Time{}
}

func limitISO(m []string, now time.Time) (time.Time, bool) {
	clock := m[2]
	if strings.Count(clock, ":") == 1 {
		clock += ":00"
	}
	loc := now.Location()
	switch z := m[3]; {
	case z == "z" || z == "utc":
		loc = time.UTC
	case z != "":
		z = strings.Replace(z, ":", "", 1)
		sign := 1
		if z[0] == '-' {
			sign = -1
		}
		h, _ := strconv.Atoi(z[1:3])
		mm, _ := strconv.Atoi(z[3:5])
		loc = time.FixedZone("", sign*(h*3600+mm*60))
	}
	t, err := time.ParseInLocation("2006-01-02 15:04:05", m[1]+" "+clock, loc)
	return t, err == nil
}

var limitMonths = map[string]time.Month{
	"jan": time.January, "feb": time.February, "mar": time.March, "apr": time.April,
	"may": time.May, "jun": time.June, "jul": time.July, "aug": time.August,
	"sep": time.September, "oct": time.October, "nov": time.November, "dec": time.December,
}

// limitClock reads "1:30pm", "13:30", "oct20,1pm(europe/london)", "oct21st,
// 20263:05pm", "3:05pmpdt": a clock time with no date is its next one from
// now (for a notice, what noteHarnessLimit reads it against), in the zone
// named, else the machine's own.
//
// m: month, day, year, hour, minute, am/pm, zone (named), zone (short).
func limitClock(m []string, now time.Time) (time.Time, bool) {
	h, err := strconv.Atoi(m[4])
	if err != nil {
		return time.Time{}, false
	}
	mins := 0
	if m[5] != "" {
		mins, _ = strconv.Atoi(m[5])
	}
	switch m[6] {
	case "am":
		if h == 12 {
			h = 0
		}
	case "pm":
		if h != 12 {
			h += 12
		}
	default:
		// No am/pm: only a 24-hour time with minutes ("13:30") says a time;
		// a bare number ("at 2") is not one.
		if m[5] == "" {
			return time.Time{}, false
		}
	}
	if h > 23 || mins > 59 {
		return time.Time{}, false
	}
	loc := now.Location()
	if m[7] != "" {
		l := limitZone(m[7])
		if l == nil {
			return time.Time{}, false // a zone not known here: no time, not the machine's
		}
		loc = l
	} else if m[8] != "" {
		loc = limitShortZone(m[8], now)
	}
	local := now.In(loc)
	y, mo, d := local.Date()
	dated := false
	if mon, ok := limitMonths[m[1]]; ok && m[2] != "" {
		day, _ := strconv.Atoi(m[2])
		mo, d, dated = mon, day, true
		if m[3] != "" {
			y, _ = strconv.Atoi(m[3])
		}
	}
	t := time.Date(y, mo, d, h, mins, 0, 0, loc)
	if t.Day() != d {
		return time.Time{}, false // "oct32", "feb30": no such day
	}
	if dated {
		if m[3] == "" && t.Before(local.Add(-24*time.Hour)) {
			t = t.AddDate(1, 0, 0) // "Jan 2" read on Dec 31
		}
		return t, true
	}
	if !t.After(local) {
		t = t.AddDate(0, 0, 1) // already past today: tomorrow's
	}
	return t, true
}

// limitShortZones are the short zone names a notice may give (Gemini CLI's
// "3:05 PM PDT"), as offsets from UTC.
var limitShortZones = map[string]int{
	"utc": 0, "gmt": 0, "bst": 1, "cet": 1, "cest": 2,
	"est": -5, "edt": -4, "cst": -6, "cdt": -5, "mst": -7, "mdt": -6, "pst": -8, "pdt": -7,
}

// limitShortZone is a short zone name as a location: the machine's own when
// its zone goes by that name now (so its rules apply), else the fixed offset.
func limitShortZone(name string, now time.Time) *time.Location {
	if n, _ := now.Zone(); strings.EqualFold(n, name) {
		return now.Location()
	}
	if off, ok := limitShortZones[name]; ok {
		if off == 0 {
			return time.UTC
		}
		return time.FixedZone(strings.ToUpper(name), off*3600)
	}
	return now.Location()
}

// limitZone is the zone a notice names, as the row's lowercase spells it:
// "america/los_angeles" is America/Los_Angeles, "utc" is UTC.
func limitZone(name string) *time.Location {
	if name == "utc" || name == "gmt" || name == "etc/utc" {
		return time.UTC
	}
	parts := strings.Split(name, "/")
	for i, p := range parts {
		words := strings.Split(p, "_")
		for j, w := range words {
			if w != "" {
				words[j] = strings.ToUpper(w[:1]) + w[1:]
			}
		}
		parts[i] = strings.Join(words, "_")
	}
	if l, err := time.LoadLocation(strings.Join(parts, "/")); err == nil {
		return l
	}
	return nil
}

// ---- the state, debounced ---------------------------------------------------

// harnessLimitState is the debounced limit state; guarded by Agent.metaMu.
// Like the login state: seen in harnessDownAfter reads to count, and cleared
// once the agent is seen at work, a turn begun since is answered with no
// notice of its own, or the notice has been gone harnessUpAfter reads or
// harnessUpFor.
type harnessLimitState struct {
	limited        bool
	resetsAt       time.Time
	rate           string    // the rate limit its notice says, if one's (limitNotice.rate)
	since          time.Time // when it was found limited
	seen, gone     int
	seenAt, goneAt time.Time
	// stale is how many notices on the screen are from before the agent
	// worked again: they stay in its conversation, and are not news.
	stale int
	// readFrom is what a notice's reset time is read against (a time with
	// no date is its next one after it): when the turn it answered ended,
	// kept for the lapse. Read against each read's now, "resets 3pm" still
	// on the screen at 15:00:20 was tomorrow's 3pm, and the clock set for
	// it moved a day (review).
	readFrom time.Time
	// last is how many notices the last read showed.
	last int
	// staleAnswered: the lowest notice answered the last message when the
	// limit was last over, and has since — no message after it: not news.
	staleAnswered bool
	// turnSeen is the last turn begun the lapse has heard of; turn, one
	// begun while limited and not yet answered, with turnN the notices the
	// screen had before it, and turnEnd when its hook said it ended.
	turnSeen, turn, turnEnd time.Time
	turnN                   int
	turnFailure             string // what its hook said ended that turn ("" for a Stop)
}

// limitRefusals are the errors a harness's hook names for a turn its limit
// (or its login) turned away: Claude Code's StopFailure "rate_limit", its
// usage credits ("billing_error") and a login gone ("authentication_failed").
// Its others ("overloaded", "server_error", "unknown") are not the limit's
// word: a session whose limit has lifted is not held by them (review).
var limitRefusals = map[string]bool{"rate_limit": true, "billing_error": true, "authentication_failed": true}

// limitReadFrom is what a notice first seen now is read against: when the
// turn it answered ended, as its hook said — kept on disk, so a reminal
// started again after the reset reads the same time it did — else now (a
// notice drawn while a turn runs, a CLI with no hook). An end over a day old
// is no notice's on the screen now: a time with no date is within a day.
func limitReadFrom(turnAt, endAt, now time.Time) time.Time {
	if endAt.IsZero() || endAt.Before(turnAt) || endAt.After(now) || now.Sub(endAt) > 24*time.Hour {
		return now
	}
	return endAt
}

// noteHarnessLimit is called with each attention tick's screen tail (the
// rows harnessTail kept), the program here, whether its hook shows it at
// work (harnessAtWork), when its hook last said a turn began (zero if it
// has not) and when it said that turn ended (zero while it runs, or not
// said). It reports whether the limit state changed.
//
// A turn begun after the limit was found is its test: if the limit still
// holds, the harness answers it with a notice of its own — one more than
// the screen had, the old ones staying in the conversation above — and the
// lapse holds: a refused "continue" is the same lapse, never a new one
// (review). Answered with none, by its end and harnessUpFor after, or seen
// at work: over.
func (a *Agent) noteHarnessLimit(tail, prog string, atWork bool, turnAt, endAt time.Time, failure string) bool {
	now := harnessNow()
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	l := &a.limit
	from := l.readFrom
	if from.IsZero() {
		from = limitReadFrom(turnAt, endAt, now)
	}
	s := harnessLimitScan(tail, prog, from)
	n, at, answered := s.n, s.at, s.answered
	if s.retrying {
		// Its turn is retrying at the limit, its spinner turning and its
		// hook at the turn's "working": OpenCode 1.19.6 does so until the
		// limit resets. That turn waits for the limit; it is not at work.
		atWork = false
	}
	before := l.last
	l.last = n
	if n < l.stale {
		l.stale = n // scrolled away
	}
	if !answered {
		l.staleAnswered = false // a message since: the next notice under it is news
	}
	over := func() bool {
		*l = harnessLimitState{stale: n, last: n, staleAnswered: answered}
		return true
	}
	if l.limited {
		// The turn that met the limit, its notice still on the screen, is
		// not at work again when its screen moves: Gemini CLI 0.74 asks at
		// its limit in a dialog, inside that turn, and answered ("Stop") it
		// redraws as the turn ends, its hook still at that turn's
		// "working". Its moving on is read as any notice gone (below).
		sameTurn := !turnAt.IsZero() && turnAt.Equal(l.turnSeen) && n > 0
		if atWork && !sameTurn {
			return over() // at work again: the limit is over, whatever its notice said
		}
		if turnAt.After(l.turnSeen) {
			l.turnSeen, l.turn, l.turnN, l.turnEnd, l.turnFailure = turnAt, turnAt, before, time.Time{}, ""
		}
		if !l.turn.IsZero() {
			if endAt.After(l.turn) {
				l.turnEnd, l.turnFailure = endAt, failure
			}
			ended := !l.turnEnd.IsZero()
			switch {
			case ended && limitRefusals[l.turnFailure]:
				// Its harness said the limit, or the login, ended it (Claude
				// Code's StopFailure: "rate_limit"): turned away, whatever
				// the screen shows — the lapse holds. Another error (the
				// service overloaded, the network) says nothing of the
				// limit: the screen decides, as for a plain end.
				l.turn, l.turnEnd, l.turnFailure = time.Time{}, time.Time{}, ""
			case n > l.turnN:
				l.turn, l.turnEnd = time.Time{}, time.Time{} // turned away: the lapse holds
			case ended && now.Sub(l.turnEnd) >= harnessUpFor:
				// Ended with no error said: turned away if a notice answers
				// the last message still — a screen full of notices has one
				// more no longer counted — else answered with none of its
				// own: over. A plain end is no proof by itself: Claude Code
				// before 2.1.78 (no StopFailure) ends a turn its limit
				// turned away with Stop, as does a harness with no error
				// hook (tried in Docker).
				if !answered {
					return over()
				}
				l.turn, l.turnEnd = time.Time{}, time.Time{}
			}
		}
	}
	hit := !atWork && (n > l.stale || answered && !l.staleAnswered)
	changed := false
	switch {
	case hit:
		if l.seen == 0 {
			l.seenAt = now
		}
		if l.readFrom.IsZero() {
			l.readFrom = from
		}
		l.gone = 0
		if l.seen++; !l.limited && l.seen >= harnessDownAfter {
			l.limited, l.since, l.turnSeen, changed = true, now, turnAt, true
		}
		if l.limited && !at.IsZero() && !at.Equal(l.resetsAt) {
			l.resetsAt, changed = at, true
		}
		if l.limited && s.rate != l.rate {
			l.rate, changed = s.rate, true
		}
	default:
		if l.gone == 0 {
			l.goneAt = now
		}
		l.seen = 0
		if !l.limited {
			l.readFrom = time.Time{} // a glimpse: the next is read afresh
		}
		if l.gone++; l.limited && (l.gone >= harnessUpAfter || now.Sub(l.goneAt) >= harnessUpFor) {
			changed = over()
		}
	}
	return changed
}

// harnessLimitedNow reports whether the agent here is at its limit, and
// when that resets (zero when not said).
func (a *Agent) harnessLimitedNow() (bool, time.Time) {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	return a.limit.limited, a.limit.resetsAt
}

// harnessRateLimit is, while the agent here is at a rate limit, which
// (limitRateMinute, limitRateAccount): its turn turned away, nothing to wait
// for but sending it again. "" when it is not at one.
func (a *Agent) harnessRateLimit() string {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	if !a.limit.limited {
		return ""
	}
	return a.limit.rate
}

// harnessLimitReadAt is when the screen should be read again for the limit
// state to settle (as harnessReadAt for the login); zero when nothing waits.
func (a *Agent) harnessLimitReadAt() time.Time {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	l := &a.limit
	switch {
	case !l.limited && l.seen > 0:
		return l.seenAt.Add(attnInterval)
	case l.limited && l.gone > 0:
		return l.goneAt.Add(harnessUpFor)
	case l.limited && !l.turnEnd.IsZero():
		return l.turnEnd.Add(harnessUpFor) // a turn answered: over unless its notice comes
	}
	return time.Time{}
}
