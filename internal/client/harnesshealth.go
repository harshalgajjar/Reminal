// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"log"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"reminal/internal/session"
)

// Whether the agent in this session can work at all. A harness whose login
// has expired still draws its prompt, reads the line typed into it, and ends
// the turn at once with "Login expired · Please run /login": to everything
// that watches turns, the message was delivered and handled. It was not —
// and every later one would go the same way, until a person logs it in.
//
// So the bottom of the screen, where harnesses put their status line and
// such errors, is read on every attention tick, and while it says the agent
// is logged out the session reports that instead of an attention state: a
// session that looks idle is one you leave alone, and this one needs you.

// harnessLoggedOut is the state a session reports while its agent cannot
// work for want of a login. It is not one of the attention states — those say
// what the agent is doing, and this says it can do nothing.
const harnessLoggedOut = "logged-out"

// What agent CLIs print when they cannot run for want of a login. Matched
// with all whitespace removed: Claude Code draws the spaces between words as
// cursor movements, so its screen reads "●Loginexpired·Pleaserun/login" and
// "Notloggedin·Run/login" — and must match whether or not spaces render.
//
// harnessLoginNotice is Claude Code's shape: what went wrong, then the
// command to run. The command in the same breath is what tells it from an
// agent's own prose about logins ("…was not logged in, so the redirect to
// /login looped" does not match).
// harnessLoginRefused is Claude Code's other shape, for a login it was
// given and the service turned away: the command first, then the error
// ("● Please run /login · API Error: 401 OAuth access token is invalid."),
// on a line of its own — read from that line's start, so a sentence that
// quotes it is not it. Missed, the agent sat at its prompt and read as
// waiting for an approval.
var harnessLoginRefused = regexp.MustCompile(`^(please)?run/login[·:.,\-]*apierror:40[13]([^0-9]|$)`)

var harnessLoginNotice = regexp.MustCompile(`(loginexpired|loginreacheditstimelimit|notloggedin|invalidapikey|oauthtoken(has)?(expired|revoked))[·:.,\-]*(please)?run/login`)

// loginRow is one way a CLI says it cannot run for want of a login, as its
// row reads with all whitespace removed, in lower case.
type loginRow struct {
	re *lazyRegexp
	// whole: the CLI's own row, from its first letter or digit to its end,
	// read with the rows it wraps onto (loginRows). A row that starts with
	// its words and goes on in words of its own is a sentence, not it ("Sign
	// in with ChatGPT auth; API key auth cannot load remote plugin
	// catalogs"); nor is one that a quote, a list or a heading opens. Not
	// whole: matched on the row as it is (loginOpen).
	whole bool
	// bottom: only on the last few rows (harnessLineRows), the CLI's own
	// status: words plain enough for an agent to end a line with.
	bottom bool
	// marks: words an agent could write as a sentence of its own ("Your
	// session has expired. Please reauthenticate."), so the CLI's only on a
	// row led by one of these marks — the one it draws its notices with —
	// or on the last few rows.
	marks string
	// then: a row that is the CLI's only with another of its own below it,
	// within the next few: a menu's first item, with the next ("1. Sign in
	// with ChatGPT", then "2. Sign in with Device Code") — one numbered item
	// alone is an agent's list.
	then *lazyRegexp
	// para: a notice of several sentences, longer than a few rows: read as
	// the whole paragraph it starts (loginParagraphs), from a row that
	// starts with these words.
	para string
}

// loginRowEnd is what a whole row may end on after its words: a full stop,
// an ellipsis, "!" — not ":", which opens what an agent goes on to write.
// A row whose CLI ends it on ":", "?" or ">" says so in its pattern.
const loginRowEnd = `(?:\.|…|!)*$`

// kiroLogin is Kiro CLI's sign-in command as its notices name it: in quotes
// or backticks.
const kiroLogin = "[\"“`]kiro-clilogin[\"”`]"

// loginRows are rows read whole: each's words, then only loginRowEnd.
func loginRows(res ...string) []loginRow {
	out := make([]loginRow, len(res))
	for i, r := range res {
		out[i] = loginRow{re: lazyRE("^(?:" + r + ")" + loginRowEnd), whole: true}
	}
	return out
}

// loginBottom are loginRows read only on the bottom rows.
func loginBottom(res ...string) []loginRow {
	out := loginRows(res...)
	for i := range out {
		out[i].bottom = true
	}
	return out
}

// loginMarked are loginRows of prog's read only on a row led by one of its
// notice marks (noticeMarksOf), or on the bottom rows.
func loginMarked(prog string, res ...string) []loginRow {
	out := loginRows(res...)
	for i := range out {
		out[i].marks = noticeMarksOf(prog)
	}
	return out
}

// loginParagraphMax is the longest a notice of several sentences is read at.
const loginParagraphMax = 1000

// loginParagraphs are notices of several sentences, each read as a whole
// paragraph: from a row led by one of marks (with no marks, the mark its
// CLI draws not known: any row but a person's text at a prompt) that starts
// with start, through
// the rows under it to the paragraph's end (a blank row, the prompt, the
// screen's end), and those rows together are the notice's words and nothing
// else. Unlike a row and the few it wraps onto, a paragraph is joined past
// a row that ends a sentence, since the notice has several; so it is the
// CLI's only whole, to its last word, with nothing of an agent's after it.
func loginParagraphs(marks, start string, res ...string) []loginRow {
	out := loginRows(res...)
	for i := range out {
		out[i].marks, out[i].para = marks, start
	}
	return out
}

// loginThen is a loginRow read only with a row matching then (whole) among
// the few below it.
func loginThen(re, then string) []loginRow {
	out := loginRows(re)
	out[0].then = lazyRE("^(?:" + then + ")" + loginRowEnd)
	return out
}

// loginOpen is a pattern matched on the row as it is, its own anchors its own.
func loginOpen(re string) []loginRow {
	return []loginRow{{re: lazyRE(re)}}
}

func loginAll(rs ...[]loginRow) []loginRow {
	var out []loginRow
	for _, r := range rs {
		out = append(out, r...)
	}
	return out
}

// harnessLoginScreens are, by CLI, the sign-in screens it starts on when it
// has no login (a menu of ways to sign in, not an error), and the notices it
// turns a message away with when its login has lapsed. A message typed into a
// sign-in screen picks a menu item or answers its question: Amp's "Would you
// like to log in? [(y)es, (n)o]" took the first letter of a welcome as a no,
// and the login was gone. Each counts only when its own CLI is the program
// here: a Claude Code session whose tool printed Codex's sign-in menu (a check
// of Codex's login, 2026-10-14) is not logged out, and was read as one for as
// long as that output was on screen.
// grokSignin is the sign-in chooser the Cursor CLI's Grok Build starts on with
// no login ("Grok Build v2.0.15 / Choose a sign-in method", with "Sign in with
// Cursor / Grok", "Use a Cursor or xAI API key" and "Continue signed out"): a menu
// of ways in, not an error. Read from a real grok 2.0.15 (cursor-grok-switch;
// testdata/harness-screens/grok-signin.txt). The prompt and the options' own lines
// are read, not the selected row (it is led by "▶" and may sit on any option).
var grokSignin = loginRows(
	`chooseasign-?inmethod`,
	`forcursorandunifiedaccounts,?andworksso`,
	`forgrokandunifiedaccounts`,
	`billedtotheaccountthatownsthekey`,
)

var harnessLoginScreens = map[string][]loginRow{
	// Antigravity CLI: its sign-in screen's heading ("Welcome to the
	// Antigravity CLI. You are currently not signed in."), and its status.
	// 1.5: a sign-in that lapsed mid-session, and its sign-in steps: the
	// link to open, then the code to paste (a message typed there is taken
	// as the code).
	"agy": loginAll(loginRows(
		`(?:welcometotheantigravitycli\.|welcomeback!|noauthenticationmethodsavailable\.+)youarecurrentlynotsignedin`,
		`authenticationexpired\.pleaselogbackin`,
		`openthisurlinyourlocalbrowsertosignin:?`,
		`openthislinkinabrowsertologinwithgoogle:?`,
	), loginBottom(
		`signinrequired`,
		`thenpastetheauthorizationcode,orthefullurlofthepageyoulandon,andpressenter:?`,
	),
		// 1.5.10, signing in where no browser opens: its ask for the code,
		// with its input below it ("authorization code..."); and a code it
		// could not use, with its "Press any key to go back." below. That
		// last reads as a question for the agent if not read here, and the
		// session is still signed out. Each row alone is a sentence an agent
		// could write.
		loginThen(`ifyouaren.?tautomaticallyredirected,pastetheauthorizationcodebelow:`, `authorizationcode`),
		// 1.5.14: the same ask once something is typed into its field (the
		// typed text takes the place of "authorization code...": a message
		// sent to a signed-out session lands there), by the page's own
		// footer under it; and the page a shell reached over SSH gets
		// instead ("Open the URL below in your browser:", the link, then
		// this ask).
		loginThen(`ifyouaren.?tautomaticallyredirected,pastetheauthorizationcodebelow:`, `shift\+up/downnavigate`),
		loginThen(`afterauthenticating,copythecodedisplayedinthebrowserandpasteitbelow:`, `authorizationcode|shift\+up/downnavigate`),
		loginThen(`gotanerror:tokenexchangefailed:.+`, `pressanykeytogoback`),
	),
	// Kiro CLI 3.4.0 with no login (`kiro-cli chat`): its question, with its
	// first answer below it ("❯ Yes"), and the same once answered ("✔ You
	// are not logged in. Login now? · Yes"); its login methods, the heading
	// with its first below it; and its device code, the ask with the code
	// below it. ("Not logged in", its whoami, is the shared status line.)
	"kiro": loginAll(
		loginThen(`youarenotloggedin\.loginnow\?`, `yes`),
		loginRows(`youarenotloggedin\.loginnow\?·(?:yes|no)`),
		loginThen(`selectloginmethod`, `usewithbuilderid`),
		loginThen(`confirmthefollowingcodeinthebrowser`, `code:[a-z0-9]{4}-[a-z0-9]{4}`),
		// Kiro CLI 3.6 changed its wordings: not signed in, a session that
		// lapsed or was refused, and a sign-in that did not go through. Each
		// names its own command, in quotes or backticks.
		loginRows(
			`pleaserun`+kiroLogin+`toauthenticate`,
			`yoursessionhasexpired\.pleaserun`+kiroLogin+`tore-authenticate`,
			`authenticationrequired\.pleaserun`+kiroLogin+`toauthenticate`,
			`failedtoverifyauthentication\.pleaserun`+kiroLogin+`toauthenticate`,
			`yoursessioncredentialswererejected\.run`+kiroLogin+`inanewterminal,thenretry`,
			`authenticationtimedout\.pleasetry`+kiroLogin+`again`,
			`authenticationfailedduetosecurityvalidation\.pleasetry`+kiroLogin+`again`,
			`socialloginfailed\.pleasetry`+kiroLogin+`withadifferentmethod`,
		),
		// Kiro 3.7.0's newer agent ends a turn on a row of its own, perhaps
		// with the request's id after it: no sign-in, a sign-in refused, and
		// an account that cannot use Kiro (suspended, no access, none given).
		// Each needs the person. Read as its whole paragraph, since a row
		// may end on a sentence's full stop where it wraps, and with
		// nothing after it. (From Kiro's own strings; no screen recorded.)
		loginParagraphs("", "signinto", `signintokirotosendaprompt\.?`+kiroRequestEnd),
		loginParagraphs("", "kirocouldnot", `kirocouldnotloadtheavailablemodelsbecauseyouarenotsignedin\.pleasesigninandretry\.?`+kiroRequestEnd),
		loginParagraphs("", "authentication", `authenticationfailed\.pleasesigninagain\.?`+kiroRequestEnd),
		loginParagraphs("", "youraccount", `youraccounthasbeentemporarilysuspended\.?`+kiroRequestEnd),
		loginParagraphs("", "kiroaccess", `kiroaccessnotavailableforthisaccount\.?`+kiroRequestEnd),
		loginParagraphs("", "youdon", `youdon.?thaveakiroseatyet\.askyouradministratortoassignyouaseat\.?`+kiroRequestEnd),
		// Kiro CLI 3.8.1's signed-out line ("You are not logged in. Please
		// log in with `kiro-cli login`.").
		loginParagraphs("", "youarenotloggedin", `youarenotloggedin\.pleaseloginwith`+kiroLogin+`\.?`+kiroRequestEnd),
		// Kiro 3.10: a sign-in the user must act on — sign in and try again,
		// or its sign-in service is down and to try again in a few minutes.
		// Each ends a turn on its own paragraph, perhaps with the request id
		// after it. (From Kiro's own strings; no screen recorded.)
		loginParagraphs("", "signinto", `signintokiro,thentryagain\.?`+kiroRequestEnd),
		loginParagraphs("", "thesign-inservice", `thesign-inserviceisunavailablerightnow\.yourloginwaskept,sotryagaininafewminutes\.?`+kiroRequestEnd),
		// Kiro CLI 3.12.1 with no login, asked for one answer (`kiro-cli
		// chat --no-interactive`): its line as it exits, with the shell's
		// prompt under it (recorded, kiro-noninteractive.txt).
		loginRows(`notloggedin\.setthekiro_api_keyenvironmentvariableorrun`+kiroLogin+`first`),
	),
	// Gemini CLI: no way to sign in chosen yet; its Google sign-in waiting
	// for the code; its API key dialog; no key at all; and a key it cannot
	// use. That last is the service's own words, inside the JSON of the
	// error it prints for the turn ("✕ [API Error: {…\"message\": \"API key
	// not valid. Please pass a valid API key.\" …"), wrapped at the
	// terminal's width wherever the width falls: by that JSON's key and the
	// words' start, not a row of its own.
	"gemini": loginAll(loginOpen(`message[\\"]*:[\\"]*apikeynotvalid\.please`), loginRows(
		`howwouldyouliketoauthenticateforthisproject\?`,
		`noauthenticationmethodselected`,
		`pleasevisitthefollowingurltoauthorizetheapplication:?`,
		`entergeminiapikey`,
		`geminiapikeyismissingornotconfigured`,
	), loginBottom(
		`entertheauthorizationcode:?`,
	)),
	// Amp: its question before it signs in, and what it says of a login it
	// has not got or that lapsed, each with the command it names.
	"amp": loginAll(loginRows(
		`wouldyouliketologintoamp\?\[\(y\)es,\(n\)o\]:?`,
		`noapikeyfound\.(?:startingloginflow|run.?amplogin.?first)`,
		`authenticationfailed\.run.?amplogin.?andtryagain`,
		`(?:error:)?apikeyrequired(?:for(?:--no-tui|headlessmode))?\.pleaserun.?amplogin.?first`,
		`sessionexpiredandcouldnotberefreshed\.run.?amplogin.?toauthenticate`,
		`accesstokenexpired\.run.?amplogin.?torefresh`,
		`invalidormissingapikey\.run.?amplogin.?toauthenticate`,
		// Amp 0.0.1796865003: four more of its lines when it is not signed in
		// (from its own strings; no screen recorded).
		`notloggedintoamp\.run.?amplogin.?first`,
		`signintoampfirst:.?amplogin.?`,
		`noampapikeyfound\.run.?amplogin.?first`,
		`thelogincodeexpired\.run.?amplogin--oauth.?again`,
	), loginBottom(
		`yoursessionhasexpired\.youneedtologinagain`,
	),
		// Amp 0.0.1797609642 signing in (`amp login`, recorded, amp-device.txt):
		// the code to confirm in the browser, with its wait under it; either
		// alone is not it.
		loginThen(`andconfirmthatthecodeshownmatches:[a-z0-9-]{4,32}`, `waitingforconfirmationinthebrowser`),
		// Signed in as another account than the one it was asked to use: it
		// names both, and says to sign in with that one. Two sentences, so
		// read as its whole paragraph and nothing after it; each name is short
		// and the first has no comma. (Its line about a thread that could not
		// be brought in, "... signed in as a different account than the
		// expected account ...", stops nothing: not read. From Amp's own
		// strings; no screen recorded.)
		loginParagraphs("", "theampcli",
			`theampcliissignedinas[^,·]{1,96}?,not[^·]{1,96}?\.run.?amplogin.?withthataccountandtryagain`,
		)),
	// Codex: its sign-in menu (its heading, and its first item with the next
	// below it: "› 1. Sign in with ChatGPT", "2. Sign in with Device Code"),
	// the page of its other ways to sign in and its page asking for an API
	// key, signing in through the browser, and a login it can no longer
	// refresh (its errors led by "■").
	"codex": loginAll(loginRows(
		`finishsigninginviayourbrowser`,
		`signinwithchatgpttousecodexaspartofyourpaidplan`,
		`youraccesstokencouldnotberefreshedbecause(?:youhavesinceloggedoutorsignedintoanotheraccount|yourrefreshtoken(?:hasexpired|wasalreadyused|wasrevoked))\.please(?:logoutand)?signinagain`,
		// 0.166: the same said without why, its sign-in that could not be
		// recovered, and a ChatGPT login with no account in it.
		`youraccesstokencouldnotberefreshed\.pleaselogoutandsigninagain`,
		`yourauthenticationsessioncouldnotberefreshedautomatically\.pleaselogoutandsigninagain`,
		"chatgptaccountidnotavailable,pleasere-run`?codexlogin`?",
		// Codex 0.167.0: signing in by device code (its three rows), and an
		// enterprise identity provider's session it cannot keep.
		`preparingdevicecodelogin`,
		`enterpriseidp(?:sessionhasnorefreshtoken;signinagain|credentialswereremoved;signinagain|identitychanged;signinagainandreconnect)`,
		// Codex 0.169.0: a Codex account it cannot refresh.
		`codexaccounthasnorefreshtoken;signinagain`,
		// Codex 0.175.0: a thread started under another ChatGPT account or
		// workspace, which it resumes only signed in as that one; and a
		// managed setup whose sign-in requirements changed, read again only
		// when it is reopened.
		`thisthreadwascreatedwithadifferentchatgptaccountorworkspace\.signinwiththeoriginalaccounttoresumeit`,
		`managedcloudloginrequirementschanged\.reopencodextoreloadthem`,
	), loginThen(`1\.signinwithchatgpt`, `[23]\.(?:signinwithdevicecode|provideyourownapikey)`),
		// Its device-code steps are its only together: the first, then the second
		// within the next few rows (the link between them). One numbered step
		// alone is an agent's own list.
		// 0.177 ends the second "(expires in 15 minutes)".
		loginThen(`1\.openthislinkinyourbrowserandsignin`, `2\.enterthisone-timecodeafteryouaresignedin(?:\(expiresin[0-9]{1,3}minutes\))?`),
		// Codex 0.170.0 signing in to a provider's gateway: its steps the
		// same way, and its heading with the first step below it.
		loginThen(`1\.openthislinkinabrowser`, `2\.enterthisone-timecodewhenprompted`),
		loginThen(`signintoyourgateway`, `1\.openthislinkinabrowser`),
		// Codex 0.170.0's Amazon Bedrock setup pages: its welcome with the
		// page's heading below it. Either alone is words an agent may write.
		loginThen(`welcometocodex,openai.?scommand-linecodingagent`, `setupamazonbedrock`),
		// Codex 0.167.2: the page its "3. Sign in another way" opens, its
		// heading with its first item below it ("1. Use an OpenAI API key",
		// or a provider's when the key is not offered).
		loginThen(`signinanotherway`, `1\.use(?:anopenaiapikey|amazonbedrock|googlecloudvertexai)`),
		// Its page asking for an API key (that page's "1. Use an OpenAI API
		// key"): its heading with its ask below it.
		loginThen(`useyourownopenaiapikeyforusage-basedbilling`, `pasteortypeyourapikeybelow`), loginMarked("codex",
			`yoursessionhasexpired\.pleasereauthenticate`,
			// Codex 0.174.0: a turn stopped because the provider's gateway
			// needs signing in, or because a sign-in for its credential is
			// still in progress (login/src/oauth_session.rs). Both end the
			// turn as an error row, led by its "■".
			`gatewaysign-inrequired\.choosesigninorreconnect,thenretryyourrequest`,
			`anothersign-inforthiscredentialisinprogress\.finishorcancelit,thenretry`,
			// Codex 0.177.3 (tui reconnect, from its strings): a cloud-backend
			// session whose connection dropped, which only reopening Codex
			// brings back.
			`reopencodextoreconnectthecloudbackend\.?`,
		)),
	// Droid 1.6.0 with no login (recorded in Docker, testdata/harness-screens/
	// droid.txt): "Please login with your Factory account to continue.", its
	// login menu under it ("> Login", "Sign in to a Factory Custom
	// Deployment", "Exit"): the sentence is its only with the menu below, as
	// an agent may write it. ("This Droid is not signed in", a label in its
	// bundle, is not on that screen: not read until recorded.)
	// Droid 1.9.0 after "> Login" (recorded, droid-device.txt): where to
	// enter its device code, wrapped at the terminal's width, then "Waiting
	// for authentication to complete..." below it; either alone is not it.
	"droid": loginAll(loginThen(`pleaseloginwithyourfactoryaccounttocontinue`, `signintoafactorycustomdeployment`),
		loginThen(`ifthelinkdoesnotopenautomatically,pleasevisithttps?://[^·]+?andentercode[a-z0-9-]+tocompleteauthentication`, `waitingforauthenticationtocomplete`),
		// 1.17.1 draws these two screens in the language of LANG: Italian,
		// Japanese, Chinese and Korean beside English (recorded, droid-it.txt
		// and the like). The same pairs: the sentence with the menu's second
		// row under it; where to enter the device code, wrapped, with the
		// waiting row under it.
		loginThen(`accediconiltuoaccountfactorypercontinuare`, `accedaaun.istanzafactorycustomdeployment`),
		loginThen(`seilcollegamentononsiapreautomaticamente,visitarehttps?://[^·]+?einserisciilcodice[a-z0-9-]+percompletarel.autenticazione`, `inattesadelcompletamentodell.autenticazione`),
		loginThen(`factoryアカウントでログインしてください。?`, `factorycustomdeploymentにサインイン`),
		loginThen(`リンクが自動的に開かない場合は、以下にアクセスしてくださいhttps?://[^·]+?コードを入力してください[a-z0-9-]+認証を完了してください。?`, `認証の完了を待機中`),
		loginThen(`请使用您的factory账户登录以继续。?`, `登录factorycustomdeployment`),
		loginThen(`如果链接未自动打开，请访问https?://[^·]+?并输入代码[a-z0-9-]+以完成认证。?`, `等待认证完成`),
		loginThen(`계속하려면factory계정으로로그인하세요`, `factorycustomdeployment에로그인`),
		loginThen(`링크가자동으로열리지않으면다음을방문하세요https?://[^·]+?그리고코드를입력하세요[a-z0-9-]+인증을완료합니다`, `인증완료대기중`),
		// Droid 1.23.0, in a session begun under another organization or
		// account than the one signed in now: the message is not sent, and
		// nothing goes on until the person switches back. Two sentences, so
		// read as its whole paragraph and nothing after it. (From Droid's own
		// strings; no screen recorded.)
		loginParagraphs("", "thissessionbelongsto",
			`thissessionbelongstoanotherorganizationoraccountthantheoneyou.?resignedinto,soyourmessagewasnotsent\.`+
				`switchbacktothatorganizationoraccounttocontinuethissession`,
		),
		// Droid run non-interactively ("droid exec") with no login prints one
		// red line and exits: its auth error, wrapped at run time in "Error
		// during droid execution: ", so the notice also stands without that
		// wrapper. (Recorded signed out in Docker.)
		// Droid 1.37.0 after "Sign in to a Factory Custom Deployment"
		// (recorded, droid-custom-*.txt): the host it asks for, under that
		// heading; its sign-in menu for that host, "> Login" under the
		// host's address; and a host it could not reach, which goes back to
		// the sign-in options.
		loginThen(`signintoafactorycustomdeployment`, `deploymenthost\(forexample,[^)]{1,64}\)`),
		loginThen(`deployment:https?://[^·]{1,128}`, `login`),
		loginRows(`enteroresctoreturntosign-inoptions`),
		loginRows(`(?:errorduringdroidexecution:)?authenticationfailed\.pleaseloginusing/loginorsetavalidfactory_api_keyenvironmentvariable`)),
	// Qwen Code: its provider menu (0.24: "Connect a Provider", a dialog
	// taller than the rows read, so by its last choice), the steps of
	// setting one up, and a login that lapsed.
	"qwen": loginAll(loginRows(
		`alibabamodelstudio.{0,3}accessmethod`,
		`finishprovidersetup`,
		`connectaprovider`,
		`manuallyconnectalocalserver,proxy,orunsupportedprovider`,
		`noauthtypeisselected\.pleaseconfigureanauthtype\(e\.g\.viasettingsor.?--auth-type.?\)beforerunninginnon-interactivemode`,
		`connectwithanexistingmodelstudioapikey`,
		`noapikeyfound:setopenai_api_keyorsecurity\.auth\.apikey\.?`,
		`qwenoauthcredentialsexpired\.pleaseuse/authtore-authenticatewithqwen-oauth`,
		// Qwen Code 0.26.9: a message turned away for want of a login, its
		// /auth flow, its signed-out state, no provider set up, signing in
		// through the browser, and signed in on a plan that has no Qwen Code
		// in it (the plan's name is the hole).
		`notsignedin\.run/authtosignin\.?`,
		`yourqwensessionhasexpired\.run/authtosigninagain\.?`,
		`yourlogincredentialsarenolongervalid\.run/authtosigninagain\.?`,
		`signedoutofqwen\.use/authtosignin(?:again|withanotheraccount)\.?`,
		`use/authtosigninorconfigureamodelfirst\.?`,
		`openingchat\.qwen\.aiinyourbrowser.{0,3}signintheretoconnectqwencode\.?`,
		`you.?resignedinwitha[a-z]{0,12}account,whichdoesn.?tincludeqwencode\.chooseplusorproinyourbrowser;thisterminalcontinuesautomaticallyafteryousubscribe\.?`,
	), loginMarked("qwen",
		`refreshtokenexpiredorinvalid\.pleaseuse.?/auth.?tore-authenticate`,
	)),
	// goose 1.55 with no provider: "error: No provider configured. Run
	// 'goose configure' first." (it exits); a provider whose key the service
	// refused; and its Muse Code sign-in lapsed.
	"goose": loginRows(
		`(?:error:)?noproviderconfigured\.run.?gooseconfigure.?first`,
		`(?:error:)?providerisnotconfigured\.run.?gooseconfigure.?tosetitup`,
		`(?:(?:error|ranintothiserror):)?authenticationfailed—checkyourapikey\.run.?gooseconfigure.?toupdateit`,
		`(?:(?:error|ranintothiserror):)?musecodeapikeyismissing\.signinagain`,
		`(?:(?:error|ranintothiserror):)?metasessionexpired\.signintomusecodeagain`,
		// 1.60: its cursor-agent provider not signed in to cursor-agent, and
		// a provider with nothing set up, each after the message it was given
		// ("error: Ran into this error: …").
		`(?:error:)?(?:ranintothiserror:)?authenticationerror:youarenotloggedintocursor-agent\.pleaserun.?cursor-agentlogin.?toauthenticatefirst`,
		`(?:error:)?ranintothiserror:providerisnotconfigured`,
	),
	// Crush 0.98 with no provider: its first screen ("To start, let's choose
	// a provider and model."), signing in to Hyper, and `crush run`'s error;
	// and a platform's login gone.
	// 0.105.0 on: its sign-in screen, "Authenticate with <provider>" (Hyper,
	// GitHub Copilot, ChatGPT, Grok, a plugin's), read only with the step it
	// draws under it, a device code to copy or the browser to open. As a
	// dialog, the title ends in the dialog's "╱" rule; a tall dialog's top
	// is above the rows read, so its address row is read too, with the wait
	// below it.
	"crush": loginAll(loginRows(
		`tostart,let.?schooseaproviderandmodel`,
		`let.?sauthenticatewithhyper`,
		`(?:error:)?noprovidersconfigured-pleaserun.?crush.?tosetupaproviderinteractively`,
		`pleasesigninto[a-z0-9.\-]+again\.youcanalsorun"crushlogin[a-z0-9.\-]+--force"`,
	), loginThen(`authenticatewith[a-z0-9.\-_()]{1,48}╱*`,
		`pressenterto(?:copythecodebelowandopenthebrowser|openthebrowserandauthenticate)`),
		loginThen(`browsernotopening\?payavisitto:`, `verifying|waitingforbrowserauthentication`),
		loginBottom(
			`youarenotloggedintoanyplatform`,
		)),
	// OpenCode runs on a free built-in model with no login at all; a
	// provider it was set up for and has no key for says so ("Anthropic API
	// key is missing. Pass it using the 'apiKey' parameter or the
	// ANTHROPIC_API_KEY environment variable."), as does a gateway that
	// turned its token away.
	// 1.19.6 (recorded, opencode-gitlab-nokey.txt): its GitLab provider says
	// it in words of its own, in the conversation and in a notice at the
	// top of the screen.
	"opencode": loginRows(
		opencodeKeyMissing,
		opencodeGitLabKeyMissing,
		// Its GitLab login lapsed and could not be renewed, with what the
		// renewal said: the service's refusal by its status, or no token
		// to renew with (the two things the provider can put there).
		`oauthtokenrefreshfailedandnofallback[a-z0-9_]+environmentvariableisset\.refresherror:(?:oauthtokenexchangefailed:[0-9]{3}[a-z]{0,40}|oauthtokenhasexpiredandnorefreshtokenisavailable)\.re-authenticatewith'opencodeauthlogin[a-z0-9.\-]+'orset[a-z0-9_]+`,
		`unauthorized:requestwasblockedbyagatewayorproxy\.yourauthenticationtokenmaybemissingorexpired—tryrunning.?opencodeauthlogin<yourproviderurl>.?tore-authenticate`,
	),
	// Kilo Code CLI 7.8.27, OpenCode's fork, says a provider's key is
	// missing in OpenCode's words. Its own gateway needs no login.
	"kilo": loginRows(opencodeKeyMissing),
	// Cline 3.0.75 with no account (recorded, cline-first.txt): its first
	// screen, a menu of ways to sign in ("Welcome to Cline", then "Connect a
	// model provider to get started."): Enter there starts one. And its
	// device sign-in (cline-device.txt): the address to enter its code at,
	// with "Waiting for sign-in..." under it; either alone is not it. (Its
	// menu is taller than the rows read for most: harnessRowsFor.)
	"cline": loginAll(loginThen(`welcometocline`, `connectamodelprovidertogetstarted`),
		loginThen(`https://[a-z0-9.\-]+/device\?user_code=[a-z0-9\-]+`, `waitingforsign-in(?:\.{3}|…)?`)),
	// Cursor CLI: its first screen with no login ("Press any key to log
	// in..." — a key typed there starts signing in), the sign-in itself, and
	// a login it has not got or can no longer use. A key it was given and
	// cannot use is read apart (harnessKeyRefusals): its words are common
	// enough to come from anything. Its own name in the command is
	// "cursor-agent" or "agent", as it was run.
	"cursor-agent": loginAll(loginRows(
		`pressanykeytologin`,
		`ifyourbrowserdidn.?topen,clickthislinktologin:?`,
		`pressqtoshowaqrcodetologinfromanotherdevice`,
		`(?:error:)?authenticationrequired(?:tousecursoragent)?\.pleaserun.?(?:cursor-)?agentlogin.?(?:toauthenticate|first,orsetcursor_api_keyenvironmentvariable)`,
		// 2026.12.15: "q" pressed there draws a QR code to sign in from
		// another device, under this heading (cursor-qr.txt).
		`scanthisqrcodetologinfromanotherdevice:`,
		`authenticationfailed:yourcursorcredentialsorapikeyareinvalidorexpired\.ifyousetcursor_api_key,checkthatitiscorrect,orrun.?cursor-agentlogin.?tore-authenticate`,
	), loginBottom(
		`yourstoredauthenticationisinvalid\.pleaseloginagain`,
		`yoursessioncouldnotberefreshed\.pleaseloginagain`,
		// The same for a session that has ended.
		`yoursessionhasended\.pleaseloginagain`,
	), cursorQRCode, grokSignin), // run as cursor-agent, it may now show the Grok Build chooser
	// The Cursor CLI's Grok Build, run as grok or agent-host (its binary name):
	// the same sign-in chooser when it has no login. cursor-grok-switch.
	"grok":       grokSignin,
	"agent-host": grokSignin,
	// pi with no model to run on (no provider logged in) says so on its own
	// status line, the last on its screen: its context "0" and its model
	// "unknown" ("0.0%/0 (auto)   unknown"). A message sent it is turned away
	// with "Error: No API key found for the selected model." (or for its
	// provider, by name), or, its login lapsed, "Authentication failed for
	// …". Its startup warning ("No models available. Use /login …") sits
	// above its editor, out of the rows read, and stays there after a
	// /login, so it is not used. A login its provider refuses is read apart
	// (harnessKeyRefusals).
	// pi 1.9's Google AI Ultra plan sign-in, lapsed: its own notice, naming
	// the command to run ("Your Google AI Ultra plan sign-in is no longer
	// valid. Run /login to sign in again."). The 401 the service turns a
	// message away with is read apart (harnessKeyRefusals).
	"pi": loginRows(
		`\d+(?:\.\d+)?%/0(?:\([a-z]+\))?unknown`,
		`error:noapikeyfoundfor(?:"[a-z0-9.\-_/]{1,48}"|theselectedmodel|`+piProviders+`)`,
		`(?:error:)?authenticationfailedfor"[a-z0-9.\-_/]{1,48}"\.credentialsmayhaveexpiredornetworkisunavailable\.run'/login[a-z0-9.\-_/]{1,48}'tore-authenticate`,
		`error:yoursessionhasexpired\.pleasereauthenticate`,
		`yourgoogleaiultraplansign-?inisnolongervalid\.run/logintosigninagain`,
	),
	// Copilot CLI 1.0.106 with no login: it opens to its input box, with this
	// row over it.
	"copilot": loginRows(
		`pleaseuse/logintosignintousecopilot`,
	),
	// Claude Code's own login menu (a fresh machine shows it before anything
	// else), and its sign-in step once a way is picked: "Opening browser to
	// sign in…" under a spinner first, then the link. Its own rows, from
	// their start: its conversation can name these words in a sentence. In a
	// narrow terminal the link's heading wraps beside "(c to copy)", so only
	// its start is on its first row ("Browser didn't open? Use the url").
	// Not seen during the spinner, a logged-out Claude Code was read as at
	// work, then done. And the notices it turns a message away with that are
	// not harnessLoginNotice's shape.
	"claude": loginAll(loginRows(
		`selectloginmethod:?`,
		// Its plans, as many as it lists ("Pro, Max, Team, or Enterprise";
		// a later one adds "Free").
		`(?:\d\.)?claudeaccountwithsubscription·(?:,|or|pro|max|team|enterprise|free|plus|business|education)+`,
		`(?:\d\.)?anthropicconsoleaccount·apiusagebilling`,
		`pastecodehereifprompted>?`,
		`openingbrowsertosignin(?:withyourclaudeaccount)?`,
		`browserdidn.?topen\?usetheurl(?:belowtosignin)?(?:\(c(?:to)?(?:copy)?\)?)?`,
		// A sign-in from an organization this machine does not take: the
		// last row of what it says ("Your authentication token belongs to
		// organization …, but this machine requires …"), which stays above
		// its input box. 2.1.331 dropped the "Please". A row of its own,
		// whole: a sentence that goes on after it is an agent's.
		`(?:please)?loginwithapermittedorganization:claudeauthlogin`,
	), loginMarked("claude",
		`loginexpired·run/logintosigninagain,orre-authenticateyouranthropicprofile`,
		`notsignedintoclaude\.run/loginfirst`,
		// 2.1.332 goes on to say how to sign in again.
		"failedtoauthenticate:(?:oauthtokenrevoked\\.pleaseloginagainorcontactyouradministrator|oauthsessionexpiredandcouldnotberefreshed(?:\\.run`?claudeauthlogin`?tosigninagain)?)",
		// 2.1.317: a login at the end of its time, and the Cloud gateway's
		// own sign-in missing or its token lapsed.
		"failedtoauthenticate:thisloginreacheditstimelimit(?:·signinagaintocontinue|andcannotberenewed\\.run`?claudeauthlogin`?tosigninagain,oruse`?claudesetup-token`?andsetclaude_code_oauth_tokenforunattendedjobs)?",
		`notsignedintothecloudgateway—run/login`,
		`cloudgatewaytokenexpired—refreshanthropic_auth_tokenandrestart`,
		// 2.1.323: a claude.ai login that expired, and the credential it
		// fell back to (a saved Console key, an organization by its name)
		// without the credit to run on.
		`loginexpired·pleaserun/login·claudecodetried[^·"]{1,64}instead,butitdoesn.?thaveenoughcredit·oraddfunds:https://platform\.claude\.com/settings/billing`,
		// 2.1.328: notices led by what went wrong in other words, some
		// asking to sign in again rather than to run /login. An API key its
		// organization turned off, with what to do instead.
		`yourorganizationhasdisabledapikeyauthentication·(?:run/logintosigninwithyourclaude\.aiaccount|signinagainwithyourclaude\.aiaccount|unset(?:anthropic_api_key|theapikeyhelpersetting)andrun/logintosigninwithyourclaude\.aiaccount|unsetanthropic_api_keytouseyourclaude\.aiaccountinstead)`,
		// An Anthropic profile's login that expired.
		`anthropicprofileloginexpired·re-authenticateyouranthropicprofile`,
		// A Console sign-in wanted, and one saved that is not a Console
		// account's.
		// 2.1.330 goes on to say where to get one, and for the saved
		// sign-in gives another way out (a subscription, a Console account
		// set up, or an API key): each with its own ending only.
		`thiscomputer.?ssettingsrequireaconsolesign-in\(forceloginmethod\)\.signinagainwithaconsoleaccount(?:\.togetone,gotohttps://platform\.claude\.comoraskyouradministrator)?`,
		`claudecodecan.?tusetheanthropicconsolesign-insavedonthiscomputer,usuallybecauseitisn.?tforaconsoleaccount·run/loginand(?:signinwithaconsoleaccount(?:·togetone,gotohttps://platform\.claude\.comoraskyouradministrator)?|select"claudeaccountwithsubscription",orsetupaconsoleaccountathttps://platform\.claude\.comandrun/loginagain,oruseananthropicapikeyinstead)`,
		// 2.1.330: a sign-in method this computer's settings do not allow
		// for the organization.
		`thiscomputer.?ssettingsrequireadifferentsign-inmethod\(forceloginmethod\),soitcan.?tsignintoyourorganization`,
		// 2.1.330: a login it could not renew because the new one could not
		// be saved to the Keychain, in each of its three wordings.
		`couldnotrefreshyourlogin:can.?tsavetothekeychain·iflocked,runsecurityunlock-keychain·inasandbox,runclaudeoutsideit·otherwise,retry,then/login`,
		"failedtorefreshoauthtoken:can.?tsavetothekeychain\\.iflocked,run`?securityunlock-keychain`?\\.ifsandboxed,use`?claudesetup-token`?\\.otherwise,retry,then`?claudeauthlogin`?",
		`oauthaccesstokencouldnotberefreshed:can.?tsavetothemacoskeychain\.unlockit,runclaudeoutsideanysandbox,retry,orsigninagain`,
		// Teleport, which needs a claude.ai login.
		`teleportrequiresaclaudeaccount\.run/loginandselect"claudeaccountwithsubscription"`,
		// A login it could not refresh while another Claude Code was.
		`couldnotrefreshyourloginbecauseanotherclaudecodeprocessisrefreshingit(?:\(orexitedmid-refresh\))?·(?:tryagaininaminute;ifitkeepshappening,closeotherclaudecodewindowsor)?signinagainwith/login`,
		// Remote Control's sign-in on this machine, expired or no longer
		// trusted, by its code (after the session's name when it has one).
		`(?:[^·:()"]{1,64}\()?(?:session_stale_relogin\)?:thesign-inonthismachinehasexpired|untrusted_device\)?:theservernolongeracceptsthismachine.?sdeviceproof)\.signinagainonthismachine,thenopenthesessionagain`,
		// 2.1.346 (from its strings, not a recorded screen): a sign-in this
		// machine's managed settings refused, in each of its wordings, and a
		// sign-in that ended.
		"loginblocked:thismachine.?smanagedsettings(?:policycouldnotbesatisfiedorverified(?:;theprevioussign-instatecouldnotbeconfirmedrestoredandtherefusedsign-in(?:wasrevoked\\.signinagain:runclaudeauthloginfromaterminalfordetails|maystillbevalid\\.signinagain\\(runclaudeauthloginfromaterminalfordetails\\),andaskyouradmintorevokeitifthisdeviceisshared)|\\.runclaudeauthloginfromaterminalfordetails)|donotpermitsigningintotheanthropicapihere\\(allowedproviders\\),orthepolicycouldnotberead\\.runclaudeauthloginfromaterminalfordetails)\\.?",
		`yoursign-inended\.run/login\.?`,
	), loginParagraphs(noticeMarksOf("claude"), "claudecodedidnotsignyouin",
		// 2.1.346 (from its strings): an organization not set up for another
		// provider, so Claude Code cannot start; a paragraph (past a row's
		// length), whole, to its last sentence.
		`claudecodedidnotsignyouin\.theaccountororganizationthatyouchoseisnotsetuptouseclaudethroughanotherprovider\(amazonbedrock,googlevertexai,microsoftfoundryoragateway\)\.claudecodestillcannotstart\.signinagainandchoosetheorganizationthatyouradministratorsmanageinanthropic.?senterpriseadminconsole\.(?:ifyoucannot,askyouradministratorforhelp\.)?`,
	), loginParagraphs(noticeMarksOf("claude"), "yourearliersign-intoyourorganizationhasended",
		// 2.1.346 (from its strings): the organization sign-in has ended, so
		// Claude Code starts no new session until the person signs in again.
		// Two forms, each a paragraph (past a row's length); the first's
		// command is a hole (/login or claude auth login).
		`yourearliersign-intoyourorganizationhasended\.claudecodedoesnotstartnewsessions\.tosigninagain,run(?:/login|claudeauthlogin)\.ifyoucannotsigninagain,askyouradministratorforhelp\.?`,
		`yourearliersign-intoyourorganizationhasended\.tostartnewclaudecodesessions,run/loginfromaninteractiveterminaltoauthenticate\.?`,
	), claudeNothingSent, claudeResumeSignIn, claudeGatewaySignIn, claudePasteAddressSignIn),
}

// cursorQRCode is the QR code Cursor CLI draws to sign in from another
// device, read on its own: taller than a 24-row terminal, it pushes its
// heading off the screen and the code is all that is left. Its last row is
// the code's bottom edge, one unbroken run of "▀" as wide as the code. Read
// on the bottom rows only, and only for Cursor CLI.
var cursorQRCode = []loginRow{{re: lazyRE(`^▀{25,}$`), bottom: true}}

// opencodeGitLabKeyMissing is the same from OpenCode's GitLab provider, which
// words it apart: "GitLab API key is missing. Pass it as the 'apiKey'
// parameter, set the GITLAB_TOKEN environment variable, or authenticate with
// 'opencode auth login gitlab'."
const opencodeGitLabKeyMissing = `[a-z0-9.\-]*apikeyismissing\.passitasthe'[a-z0-9_]+'parameter,setthe[a-z0-9_]+environmentvariable,orauthenticatewith'opencodeauthlogin[a-z0-9.\-]+'`

// opencodeKeyMissing is OpenCode's row for a provider it was set up for and
// has no key for, as Kilo Code CLI says it too.
const opencodeKeyMissing = `[a-z0-9.\-]*apikeyismissing\.passitusingthe'[a-z0-9_]+'parameter(?:orthe[a-z0-9_]+environmentvariable|\.environmentvariables(?:are|is)notsupportedinthisenvironment)`

// piProviders are pi's providers by their ids (pi 1.4.0's own list): what
// its "No API key found for anthropic." names. Any other word there is not
// pi's ("No API key found for staging-server", from a tool).
const piProviders = `amazon-bedrock|ant-ling|anthropic|openai|azure|openai-codex|radius|nvidia|deepseek|google|google-vertex|github-copilot|openrouter|vercel-ai-gateway|xai|groq|cerebras|zai|zai-coding-cn|mistral|minimax|minimax-cn|moonshotai|moonshotai-cn|huggingface|fireworks|together|baseten|opencode|opencode-go|kimi-coding|meta|cloudflare-workers-ai|cloudflare-ai-gateway|qwen-token-plan|qwen-token-plan-cn|qwen-token-plan-individual|qwen-token-plan-individual-cn|xiaomi|xiaomi-token-plan-cn|xiaomi-token-plan-ams|xiaomi-token-plan-sgp`

// cursorKeyRefused is Cursor CLI turning away the API key it was given, its
// own row: "⚠ Warning: The provided API key is invalid.", then where the key
// came from ("The API key was loaded from the CURSOR_API_KEY environment
// variable."), and it exits. A key that was passed and refused, not a login
// missing: the key is what to change.
// It also turns away an expired trusted-issuer token given as the key (Cursor
// CLI 2026.12.02): "⚠ This trusted issuer token has expired. Obtain a new
// token from the issuer and try again.", and it exits 1. The key is what to
// change, so it is read as a refused key too.
const cursorKeyRefused = `(?:(?:warning:)?theprovidedapikeyisinvalid` +
	`|(?:⚠)?thistrustedissuertokenhasexpired\.obtainanewtokenfromtheissuerandtryagain\.?)`

// claudeProviderRefused is Claude Code 2.1.318–322 turned away by the
// credential a cloud provider holds for it (Bedrock, Vertex, Foundry, a
// gateway): what lapsed, then what to do about it, then the service's error
// ("AWS credentials expired or invalid · run /login and select "Claude
// Platform on AWS · refresh credentials", or run `aws sso login` in another
// terminal · API Error: 401 …"). The command to run and the sign-in to pick
// are the row's own only between its words; the error after it is the
// service's, so the row is read from its start to that error.
const claudeProviderRefused = `(?:awscredentialsexpiredorinvalid|awsauthenticationfailed|googlecloudcredentialsexpiredorinvalid|googlecloudauthenticationfailed|microsoftfoundryauthenticationfailed)` +
	`(?:·run/loginandselect"[^"·]{1,40}·refreshcredentials",orrun` + "`[^`]{1,80}`" + `inanotherterminal` +
	`|·run` + "`[^`]{1,80}`" + `andretry` +
	`|·refreshyourawscredentials\(ssosign-in,accesskeys,apikeyorproxytoken\)andretry` +
	`|·refreshyourgooglecloudcredentials\(applicationdefaultsign-in,orthekeyfileingoogle_application_credentials\)andretry` +
	`|·refreshthegatewaytokenprovidedviaanthropic_auth_token/anthropic_custom_headersandretry` +
	`|·refreshyourfoundrycredential\(anthropic_foundry_auth_token,anthropic_foundry_api_key,azuresign-inforentra,oryourproxytoken\)andretry` +
	`|·credentialsaremanagedbythisenvironment—retry,orcontactyouradministrator` +
	`|·enablethismodelforyouraccountandregionintheamazonbedrockconsole(?:,orrun(?:/|--)modeltopickanothermodel)?)` +
	`(?:·ifcredentialsarecurrent,check(?:awspermissionsandmodelaccess|gcpiampermissionsandvertexaimodelaccess|gcpiampermissionsandworkspaceaccess|accesstothefoundryresource))?`

// droidEntraRefused is Droid 1.31.0 on a custom Azure AI Foundry model that
// signs in with Microsoft Entra ID, when the credential it is set to use
// gives it no token: its default chain, a configured client id, a service
// principal (refused, or not all set), a managed or workload identity, the
// Azure CLI (refused, or not installed). Every turn on that model ends on
// it until the credential is fixed. Each whole, to its last word; the
// commands in it may be drawn with or without their backticks. Its
// timeouts ("… timed out acquiring a Microsoft Entra ID token. Check
// network access …") are a network fault, not a refusal: not read.
const droidEntraRefused = `(?:couldnotacquireamicrosoftentraidtokenfromthedefaultcredentialchain\(serviceprincipalviaazure_\*envvars,workloadidentity,managedidentity,orazurecli` + "`?azlogin`?" + `\)\.configureoneofthesecredentialsandensuretheidentityhasthecognitiveservicesuserroleontheazureaifoundryresource` +
	`|couldnotacquireamicrosoftentraidtokenfortheconfiguredazure\.clientid\(azureclifallbackisdisabledwhenazure\.clientidisset\)\.configureamatchingserviceprincipal,workloadidentity,oruser-assignedmanagedidentitywiththecognitiveservicesuserroleontheazureaifoundryresource` +
	`|azureserviceprincipalauthenticationfailedtoacquireamicrosoftentraidtoken\.verifyazure_tenant_id,azure_client_id,andazure_client_secretorazure_client_certificate_path,andensuretheserviceprincipalhasthecognitiveservicesuserroleontheazureaifoundryresource` +
	`|azureserviceprincipalcredentialsareincomplete\.set[a-z0-9_.,()]{1,160},ensuretheserviceprincipalhasthecognitiveservicesuserroleontheazureaifoundryresource,andtryagain` +
	`|azuremanagedidentity/workloadidentitycouldnotacquireamicrosoftentraidtoken\.confirmthishosthasanazuremanagedidentity\(setazure\.clientidorazure_client_idforauser-assignedidentity\)orworkloadidentityenvvars\(azure_tenant_id,azure_client_id,azure_federated_token_file\),andthattheidentityhasthecognitiveservicesuserroleontheazureaifoundryresource` +
	"|theazurecli\\(az\\)wasnotfound\\.installitandsigninwith`?azlogin`?,orswitchazure\\.entracredentialto`?managed-identity`?or`?service-principal`?,thentryagain" +
	"|theazureclicouldnotgetamicrosoftentraidtoken\\.signinwith`?azlogin`?\\(add`?--tenant`?foranothertenant\\)andensurethesigned-inidentityhasthecognitiveservicesuserroleontheazureaifoundryresource,thentryagain)"

// droidOIDCRefused is Droid 1.33.0 on a custom model that signs in through
// Computer OIDC, when the credential it is set to use is turned away: its
// identity token refused for its key (HTTP 401) or its setup (HTTP 403), no
// issuer to mint one, the gateway token it got already expired, or that
// token refused by the BYOK gateway. Each is one whole string in its binary,
// its HTTP code written into it, read to its last word. Its timeouts and
// network errors are a network fault, not a refusal: not read.
const droidOIDCRefused = `(?:premrejectedcomputeroidcidentitytokenminting\(http401\)\.checkthatfactory_api_keyisvalidandboundtothiscomputer` +
	`|premrejectedcomputeroidcidentitytokenminting\(http403\)\.verifythatcomputeroidcisenabledforyourorganization,theconfiguredaudienceisallowlisted,factory_api_keyisboundtothiscomputer,anditsownerhasaverifiedemail` +
	`|computeroidcissuerisnotconfiguredortemporarilyunavailableonprem\.contactyouradministrator` +
	`|theconfiguredtokenbrokerreturnedanalready-expiredgatewaytoken` +
	`|thebyokgatewayrejectedthetokenexchangedviacomputeroidc\.checkthetokenbrokerclaims,scope,andgatewayauthorizationpolicy,thentryagain)`

// droidCredentialRows read droidEntraRefused and droidOIDCRefused as a whole
// paragraph, from the row its words start on: after "BYOK Error: " where a
// turn ends on it, or bare, as Droid shows it when it starts with that model
// chosen. The hint it draws under a turn's ("If this persists, …") is a
// paragraph of its own.
var droidCredentialRows = func() []loginRow {
	refused := `(?:byokerror:)?(?:` + droidEntraRefused + `|` + droidOIDCRefused + `)`
	var rs []loginRow
	for _, start := range []string{"byokerror:", "couldnotacquireamicrosoftentraidtoken", "azureserviceprincipal", "azuremanagedidentity/", "theazurecli",
		"premrejectedcomputeroidc", "computeroidcissuer", "theconfiguredtokenbroker", "thebyokgateway"} {
		rs = append(rs, loginParagraphs("", start, refused)...)
	}
	return rs
}()

// harnessKeyRefusals are, by CLI, the rows that say it refused the key it was
// given (not that it has none). Unlike harnessLoginScreens they are taken as
// that CLI's only while it is in front or was just before (noteHarnessHealth):
// "The provided API key is invalid" is also what other tools print, and at a
// plain shell's prompt it says nothing about an agent's login.
var harnessKeyRefusals = map[string][]loginRow{
	"cursor-agent": loginRows(cursorKeyRefused),
	// Droid 1.31.0 with a custom Azure model's Entra ID credential that gives
	// it no token (droidEntraRefused), and Droid 1.33.0 with a Computer OIDC
	// credential turned away (droidOIDCRefused): a system message in its
	// conversation, read as the whole paragraph (droidCredentialRows).
	"droid": droidCredentialRows,
	// Claude Code turned away by the login it was given ("● Please run
	// /login · API Error: 401 OAuth access token is invalid"): it has one,
	// and it was refused — not one it never had. A line of its own, from
	// its start, as harnessLoginRefused reads it. And a key from outside it
	// ("Invalid API key · Fix external API key"). 2.1.318–322: a cloud
	// provider's credential it ran on, refused (claudeProviderRefused), on a
	// row of its own led by its glyph. 2.1.341: its subscription refused
	// (claudeSubscriptionRefused), and its account on hold
	// (claudeAccountOnHold).
	"claude": loginAll(loginOpen(`^[^a-z0-9]*(please)?run/login[·:.,\-]*apierror:40[13]([^0-9]|$)`), loginOpen(`^[`+noticeMarksOf("claude")+`]?`+claudeProviderRefused+`·apierror:40[13]([^0-9]|$)`), loginMarked("claude",
		`invalidapikey·fixexternalapikey`,
	), claudeSubscriptionRefused, claudeAccountOnHold),
	// pi with a login its provider refuses (a token gone stale, a wrong key):
	// it takes the message and answers each with the service's 401 on a row
	// of its own ("Error: 401", then the service's words), at its prompt,
	// ready for more: it read as done. "Error: 401" is also what a script or
	// a curl prints, so only with pi in front (or just before) is it pi's.
	// pi 1.9's Google AI Ultra 401 leads with the bare status and ends on
	// pi's own hint ("401 <Google's words> Run /login to sign in again."):
	// read from the 401, through the service's words (a bounded gap, never an
	// open tail), to that hint, the whole row. Its 403 for a token without
	// the scopes it needs ends on the same hint; its other 403s do not.
	"pi": loginAll(
		loginOpen(`^[^a-z0-9]*error:401([^0-9]|$)`),
		loginRows(`(?:error:)?40[13].{0,160}?run/logintosigninagain`),
	),
	// OpenCode with an OpenAI key the service refuses: it takes each message
	// and answers it, in its own box, with the service's words ("┃  Incorrect
	// API key provided: sk-…"), then sits at its prompt again: it read as
	// done. A key it was given and the service refused, from the row's start.
	"opencode": loginOpen(`^[^a-z0-9]*incorrectapikeyprovided`),
	// Kilo Code CLI 7.8.27 prints the service's words the same way, in the
	// same box.
	"kilo": loginOpen(`^[^a-z0-9]*incorrectapikeyprovided`),
	// Cline 3.0.75 with a login its service turns away: a run ends on the
	// service's words ("error: Unauthorized: Please make sure you're using
	// the latest version of Cline and re-authenticate your Cline account.
	// (Request ID: …)"). The whole row, to its request id: the same words
	// quoted or carried on in an answer are not it.
	"cline": loginRows(`error:unauthorized:pleasemakesureyou.?reusingthelatestversionofclineandre-authenticateyourclineaccount\.\(requestid:[a-z0-9\-]{6,64}\)`),
	// Codex with an OpenAI key the service refuses: "■ unexpected status 401
	// Unauthorized: Incorrect API key provided: …", from the row's start (the
	// same words in a sentence, or a tool's output at a shell, are not it).
	// Codex 0.177.3 with no key reaching the service, or a provider turning
	// away the one it has: "■ unexpected status 401 Unauthorized: Missing
	// bearer or basic authentication in header, url: …" (recorded in Docker,
	// testdata/codex-401-0.177.3), then its prompt again: it read as done. A
	// 401 is always a sign-in problem; only on Codex's own error row, led by
	// its "■" (a tool's output or an answer quoting it is not it).
	"codex": loginAll(
		loginOpen(`^[^a-z0-9]*(unexpectedstatus40[13][a-z]*:)?incorrectapikeyprovided`),
		loginOpen(`^■unexpectedstatus401unauthorized:`),
	),
	// Qwen Code with a key its service refuses, by the plan the key is for,
	// and its provider's credentials refused; in an API error
	// ("API Error: … (Status: 401)").
	"qwen": loginAll(loginRows(
		`(?:apierror:)?invalidapikey\.(?:codingplanapikeysstartwith"sk-sp-"\.pleasecheck|pay-as-you-gokeysstartwith"sk-"or"sk-ws-"\.tokenplankeys\("sk-sp-"\)needthetokenplanentryinstead|tokenplanapikeysstartwith"sk-sp-"\.generateonefromthetokenplanconsole,orusethestandardapikeyentryforapay-as-you-gokey)\.?(?:\(status:40[13]\))?\]?`,
	), loginMarked("qwen",
		`(?:apierror:)?modelapiauthenticationfailed\(http401\)\.checktheconfiguredprovidercredentials\.?(?:\(status:40[13]\))?\]?`,
	)),
}

// harnessLoginRowMax is the longest a whole row is read at, with the rows it
// wraps onto: the longest notice is a few rows' worth. Past it a row is not
// one, and reading one past it costs every pattern a pass.
const harnessLoginRowMax = 320

// harnessLoginRowIn reports whether row i is one of rs, by its words and
// where it is alone: whether it is still current is its caller's
// (loginLines.noticeAt, signInAt). A whole row is read alone, then with the
// one or two rows below it — a long notice wraps at the terminal's width —
// but only where it wraps: never past a blank row, nor past a row that ends
// a sentence (". ", "!", "?"): two rows "Not signed in to Claude." and "Run
// /login first." in an answer are two sentences.
func harnessLoginRowIn(l loginLines, i int, rs []loginRow) bool {
	flat := l.rows[i]
	if flat == "" {
		return false
	}
	bottom := i >= l.bottomFrom
	lead, core, ok := l.core(i)
	for _, r := range rs {
		if r.bottom && !bottom {
			continue
		}
		if !r.whole {
			if r.re.MatchString(flat) {
				return true
			}
			continue
		}
		if r.para != "" {
			if ok && (r.marks == "" && !strings.ContainsAny(lead, l.marks.prompt) || r.marks != "" && strings.ContainsAny(lead, r.marks)) && strings.HasPrefix(core, r.para) && l.paragraphIs(i, core, r.re) {
				return true
			}
			continue
		}
		if !ok || len(core) > harnessLoginRowMax {
			continue
		}
		marked := r.marks != "" && strings.ContainsAny(lead, r.marks)
		if r.marks != "" && !bottom && !marked {
			continue
		}
		// Read only for being on the bottom rows: not if those rows are an
		// agent's answer, or a person's text at the prompt, running on.
		if (r.bottom || (r.marks != "" && !marked)) && l.inAnswer(i) {
			continue
		}
		if r.re.MatchString(core) {
			if r.then == nil || l.followedBy(i, r.then) {
				return true
			}
			continue
		}
		row := core
		for j := i + 1; j < min(i+3, len(l.rows)); j++ {
			next := strings.Trim(l.rows[j], harnessFrameGlyphs)
			if next == "" || strings.ContainsAny(row[len(row)-1:], ".!?") || len(row)+len(next) > harnessLoginRowMax {
				break
			}
			if row += next; r.re.MatchString(row) {
				return r.then == nil || l.followedBy(j, r.then)
			}
		}
	}
	return false
}

// paragraphIs reports whether the paragraph that row i starts (core: the row
// from its first word) is re, whole: the rows under it joined on until one
// that is blank, has no words (a rule, an empty prompt) or is the screen's
// end, and nothing left over.
func (l loginLines) paragraphIs(i int, core string, re *lazyRegexp) bool {
	para := core
	for j := i + 1; j < len(l.rows) && len(para) <= loginParagraphMax; j++ {
		next := strings.Trim(l.rows[j], harnessFrameGlyphs)
		if wordAt(next) < 0 {
			break
		}
		para += next
	}
	return len(para) <= loginParagraphMax && re.MatchString(para)
}

// followedBy reports whether one of the few rows with anything on them
// below row i is then, whole.
func (l loginLines) followedBy(i int, then *lazyRegexp) bool {
	for j, seen := i+1, 0; j < len(l.rows) && seen < 4; j++ {
		if l.rows[j] == "" {
			continue
		}
		seen++
		if _, core, ok := l.core(j); ok && then.MatchString(core) {
			return true
		}
	}
	return false
}

// harnessKeyRefusedBy reports whether the bottom of a screen has prog saying
// it refused its key (harnessKeyRefusals), still current.
func harnessKeyRefusedBy(tail, prog string) bool {
	_, flat := harnessKeyRefusedRowIn(tail, prog)
	return flat != ""
}

// harnessKeyRefusedRowIn is harnessKeyRefusedBy, with the matched row as drawn
// (its case and spaces kept, for the log, redacted) and flattened (to key the
// window on); both "" when none.
func harnessKeyRefusedRowIn(tail, prog string) (drawn, flat string) {
	rs := harnessKeyRefusals[prog]
	if rs == nil {
		return "", ""
	}
	l := harnessFlatRows(tail, prog)
	for i := range l.rows {
		if l.noticeAt(i, rs) {
			return l.drawn[i], l.rows[i]
		}
	}
	return "", ""
}

// harnessKeyRefusedIn reports which CLI ("" if none) the bottom of a screen
// has saying it refused its key, still current, whichever CLI is in front.
//
// Two CLIs can print the same words (Codex and OpenCode both pass on
// OpenAI's "Incorrect API key provided"): then the one named is the first
// by name, the same every time, not whichever a map's order gave (a test
// read OpenCode's refusal as Codex's half the time). Which of them it was
// is the program's in front, asked by name (harnessKeyRefusedBy).
func harnessKeyRefusedIn(tail string) string {
	l := harnessFlatRows(tail, "")
	for i := range l.rows {
		for _, prog := range harnessKeyRefusalOrder {
			if l.noticeAt(i, harnessKeyRefusals[prog]) {
				return prog
			}
		}
	}
	return ""
}

// harnessKeyRefusalOrder is harnessKeyRefusals' programs by name: the order
// harnessKeyRefusedIn asks them in.
var harnessKeyRefusalOrder = func() []string {
	ps := make([]string, 0, len(harnessKeyRefusals))
	for p := range harnessKeyRefusals {
		ps = append(ps, p)
	}
	sort.Strings(ps)
	return ps
}()

// harnessLoginScreenIn reports whether row i is a sign-in screen's or a
// login notice's row of prog, the program here, still current; of any of
// them when it is not known. The sign-in screens and the notices in the
// conversation are specific enough to be read anywhere in the tail.
func harnessLoginScreenIn(l loginLines, i int, prog string) bool {
	if prog == "" {
		for _, rs := range harnessLoginScreens {
			if l.signInAt(i, rs) {
				return true
			}
		}
		return false
	}
	return l.signInAt(i, harnessLoginScreens[prog])
}

// harnessLoginLines are other CLIs' notices, the same from any of them: only
// a row of their own on the bottom (harnessLineRows) — a status line, not a
// sentence in an answer — and only with what they end on ("Authentication
// required for MCP Server: …" is a server's login, not the agent's).
var harnessLoginLines = loginBottom(
	`(?:authenticationrequired|loginrequired|notloggedin|loginexpired)`+loginHowTo,
	`pleaselogin(?:tocontinue|withapermittedorganization:claudeauthlogin)?`,
	`pleasesignin(?:tocontinue)?`,
	`waitingforauth(?:entication(?:callback)?|orization(?:tocomplete)?)?(?:\.|…)*(?:\((?:esctocancel|pressescorctrl\+ctocancel|\^ctocancel)\))?`,
	`pleasesetanauthmethodinyour.{1,80}?orspecifyoneofthefollowingenvironmentvariablesbeforerunning:gemini_api_key,google_genai_use_vertexai,google_genai_use_gca`,
)

// loginHowTo is what such a line may go on with: what to do about it, after
// a mark ("Authentication required · Sign in again to continue", "… Run
// /login", "… (press Enter to sign in)", "… - please sign in"), then
// perhaps a hint the status row carries ("? for shortcuts"), then the row's
// end. Only those words: a command and its own ("run /login", "run `codex
// login`", "use /auth", Cursor's "Run `cursor-agent login` first."),
// signing in or logging in again, re-authenticating.
// A line that goes on in words of its own ("Authentication required for MCP
// Server: github", "… Please run /login so I paused the deploy.") is another
// login, or an agent's sentence, not the agent's status (review).
const loginHowTo = `(?:[·.:\-—(][^a-z0-9]*(?:please)?(?:` +
	`(?:run|use)['"` + "`" + `]?` + loginCommand + `['"` + "`" + `]?(?:to(?:signin(?:again)?|authenticate|continue)|first)?` +
	`|(?:signin|login)(?:again)?(?:tocontinue)?|re-?auth(?:enticate)?|pressentertosignin` +
	`)[.)]*(?:\?forshortcuts)?)?`

// loginCommand is a CLI's command to sign in, as a row reads with its spaces
// gone: named, never "any word", which would run on into a sentence
// ("/loginsoipausedthedeploy").
const loginCommand = `(?:/login|/auth|(?:claude(?:auth)?|codex|amp|cursor-agent|agent|gemini|qwen|opencode(?:auth)?|goose|crush|pi)login)`

// harnessRows is how much of the bottom of the screen is read: the status
// line and the notice above the prompt, not the conversation. Counted in
// rows that have something on them — a sign-in dialog is mostly its own
// blank rows, and counting those left its heading unread.
const harnessRows = 12

// harnessRowsFor is how many rows are read for prog: Gemini CLI's input
// area, its status rows and the banners it keeps above them are taller
// than that, and its error for a turn sits above them all.
func harnessRowsFor(prog string) int {
	if prog == "gemini" {
		return 20
	}
	// Cline's first screen is a menu of four boxes under its heading: the
	// heading is the nineteenth row up.
	if prog == "cline" {
		return 20
	}
	return harnessRows
}

const (
	harnessDownAfter = 2 // reads a limit notice must be seen in to count
	// harnessDownFor is how long the same login or key-refusal row must hold,
	// across the redraws of a moving status line, before the agent is called
	// logged out. A real logout is only seconds slower; a torn frame from a
	// redraw — a self-update installing, output flushing — is gone within it
	// and never counts. (Two 300 ms reads once let a self-update's redraw
	// read a working session as logged out.)
	harnessDownFor = 4 * time.Second
	harnessUpAfter = 10 // reads it must be gone from to clear…
	// …or this long, whichever comes first: the screen is read when it may
	// have changed, so an agent that comes up from its sign-in and then sits
	// still at its prompt gives a few reads, not ten — and was left "logged
	// out", its mail held, for good.
	harnessUpFor = 3 * time.Second
)

// harnessNow is the clock the health state is kept by (tests set it).
var harnessNow = time.Now

// harnessHealth is the debounced state; guarded by Agent.metaMu.
type harnessHealth struct {
	down  bool
	gone  int
	since time.Time
	// badKey identifies the login or key-refusal row last read (harnessRowKey:
	// its rule and its words with the lead glyph and digits masked, so a
	// notice whose own row animates keeps one key), badRule the rule that took
	// it, and badAt when that key was first read in this run: the agent goes
	// down only once the same key has held for harnessDownFor. goneAt is when
	// the screen first read clean. The next read is timed off these
	// (harnessReadAt).
	badKey, badRule string
	badAt, goneAt   time.Time
	// refused is the CLI whose words, while down, say it refused the key it
	// was given (harnessKeyRefusedIn), "" when down for want of a login.
	refused string
}

// harnessHealthTail is harnessTail with the blank rows between the rows it
// keeps: where a paragraph ends, so a row is not read as wrapping onto the
// next paragraph's first.
func harnessHealthTail(render string, n int) string {
	rows := strings.Split(render, "\n")
	at, kept := len(rows), 0
	for at > 0 && kept < n {
		if at--; strings.TrimSpace(rows[at]) != "" {
			kept++
		}
	}
	for at < len(rows) && strings.TrimSpace(rows[at]) == "" {
		at++
	}
	return strings.Join(rows[at:], "\n")
}

// harnessTail is the last n rows of a screen that have anything on them.
func harnessTail(render string, n int) string {
	var rows []string
	for _, row := range strings.Split(render, "\n") {
		if strings.TrimSpace(row) != "" {
			rows = append(rows, row)
		}
	}
	if len(rows) > n {
		rows = rows[len(rows)-n:]
	}
	return strings.Join(rows, "\n")
}

// harnessProblemIn reports whether the bottom of a screen says the agent is
// logged out. prog is the program running here, as the attention probe found
// it ("" when it is not known): only its own sign-in screen, and Claude
// Code's notice only from Claude Code, are its own.
func harnessProblemIn(tail, prog string) bool {
	_, flat, _ := harnessProblemRowIn(tail, prog)
	return flat != ""
}

// harnessProblemRowIn is harnessProblemIn, with the matched row as drawn (for
// the log, redacted), flattened (to key the window on), and the rule that took
// it. All "" when there is no problem.
func harnessProblemRowIn(tail, prog string) (drawn, flat, rule string) {
	if !isAgentProgram(prog) {
		// Not one the probe names as an agent ("node", "python3": an agent
		// run from a path it does not know, or a shell): not known, so every
		// CLI's sign-in screen and notice count, as before.
		prog = ""
	}
	l := harnessFlatRows(tail, prog)
	for i, f := range l.rows {
		if f == "" {
			continue
		}
		bottom := i >= l.bottomFrom
		if harnessLoginScreenIn(l, i, prog) {
			return l.drawn[i], f, "sign-in screen"
		}
		// Claude Code's notice on a row of its own, while current (on its
		// status line, or not yet worked past).
		if (prog == "" || prog == "claude") && harnessNoticeRow(f, bottom) && l.noticeCurrent(i) {
			return l.drawn[i], f, "login notice"
		}
		if l.signInAt(i, harnessLoginLines) {
			return l.drawn[i], f, "sign-in status" // the CLI's own status, not the conversation
		}
		// No agent in front: one that exited on a sign-in left its last
		// words above the shell's prompt.
		if prog == "" && (l.exitNoticeAt(i, claudeExitNotices) || l.exitNoticeAt(i, droidExitNotices)) {
			return l.drawn[i], f, "exit notice"
		}
	}
	return "", "", ""
}

// harnessNoticeRow reports whether a row is Claude Code saying it is logged
// out. It says so in two places: on a line of its own in the conversation
// ("● Login expired · Please run /login"), and at the right-hand end of its
// status line ("⏵⏵ … Not logged in · Run /login"). An agent quoting the notice
// — a lead telling its owner what it saw on a report's screen — puts it in the
// middle of a sentence, and that is not this agent being logged out: reading
// it as one once marked a working lead logged out and held its mail.
func harnessNoticeRow(flat string, bottom bool) bool {
	// A row a quote opens is an agent's own text: "Login expired · Please
	// run /login", in quotes on a row of its own, is a quote of it.
	if lead := wordAt(flat); lead > 0 && strings.ContainsAny(flat[:lead], limitQuoteGlyphs) {
		return false
	}
	core := strings.TrimFunc(flat, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if harnessLoginRefused.MatchString(core) {
		return true // a line of its own, from its start
	}
	loc := harnessLoginNotice.FindStringIndex(core)
	if loc == nil {
		return false
	}
	if loc[0] == 0 && loc[1] == len(core) {
		return true // a line of its own
	}
	return bottom && loc[1] == len(core) // the end of the status line
}

// harnessAtWork reports whether the harness's own hook shows a turn under way
// for longer than a logged-out one lasts: one turned away ends at once ("Login
// expired" and done), so a turn still going after harnessTurnProof, with its
// screen still moving (a spinner, output), is an agent that can work —
// whatever the screen's text says of logins. What that could hide: a CLI that
// keeps its hook "working" and its screen moving after its login failed —
// for at most session.HookStateTTL (15 min), past which the hook is not
// believed. Claude Code ends a turn it turned away at once.
func harnessAtWork(hs *session.HookState, now time.Time, settledMs int64) bool {
	if hs == nil || hs.State != "working" {
		return false
	}
	age := now.Sub(hs.TS)
	return age >= harnessTurnProof && age < session.HookStateTTL && settledMs < attnSettleMs
}

// harnessTurnProof is how long a turn must have been going to show a login.
const harnessTurnProof = 10 * time.Second

var harnessDigits = regexp.MustCompile(`\d+`)

// harnessRowKey is the identity the logged-out window is keyed on: the rule
// that matched, and the row's words with a leading status glyph and all
// digits taken out. So a notice whose own row animates keeps one key across
// the window — a spinner's glyph cycling ("✢ Opening browser to sign in…" to
// "✶ Opening browser to sign in…"), or a clock ticking on a status-line
// notice — while two different notices of the same rule still differ.
func harnessRowKey(rule, row string) string {
	core := strings.TrimLeftFunc(row, func(r rune) bool { return !unicode.IsLetter(r) })
	return rule + "\x00" + harnessDigits.ReplaceAllString(core, "#")
}

var (
	// harnessSecretKey is an API-key-shaped token: a known prefix and the
	// run after it (sk-…, sk-proj-…, sk-ant-…, pk-…, ghp_…, AIza…, ya29.…).
	harnessSecretKey = regexp.MustCompile(`(?i)\b(sk|pk|rk|xox[bap]|gh[posru]|github_pat|AIza|ya29)[-_.][A-Za-z0-9._\-]{6,}`)
	// harnessCodeField is a code or token named by a field: "user_code=…",
	// "code: …", "token=…".
	harnessCodeField = regexp.MustCompile(`(?i)\b(user_code|device_code|code|token)([=:]\s?)[A-Za-z0-9._\-]{4,}`)
	// harnessDeviceCode is an upper-case grouped code ("WXYZ-1234", "ABCD-EFGH
	// -1234"); upper-case so it does not take a hyphenated word.
	harnessDeviceCode = regexp.MustCompile(`\b[A-Z0-9]{4,8}(?:-[A-Z0-9]{4,8}){1,3}\b`)
	// harnessLongToken is a long opaque run that carries a digit: a key, a
	// hash, a code — not a long word.
	harnessLongToken = regexp.MustCompile(`\b[A-Za-z0-9_\-]{16,}\b`)
)

// harnessRedact masks the key-like and code-like tokens a matched row can
// carry before it is logged, so a refused key ("Incorrect API key provided:
// sk-proj-…") or a device code is not written out. The rest of the row — what
// names the frame — is kept.
func harnessRedact(s string) string {
	s = harnessSecretKey.ReplaceAllString(s, "$1-…")
	s = harnessCodeField.ReplaceAllString(s, "$1$2…")
	s = harnessDeviceCode.ReplaceAllString(s, "…")
	s = harnessLongToken.ReplaceAllStringFunc(s, func(m string) string {
		if strings.IndexFunc(m, unicode.IsDigit) >= 0 {
			return "…"
		}
		return m
	})
	return s
}

// noteHarnessHealth is called with each attention tick's screen, the program
// running here ("" when not known), and whether its hook shows it at work.
func (a *Agent) noteHarnessHealth(render, prog string, atWork bool) {
	// The render carries its styling — "\x1b[1mLogin\x1b[m \x1b[1mexpired" —
	// which would sit between the words; the text is what is read.
	tail := harnessHealthTail(stripANSI(render), harnessRowsFor(prog))
	a.metaMu.Lock()
	prev := a.attnPrevFG
	a.metaMu.Unlock()
	drawn, flat, rule, refused := "", "", "", ""
	if !atWork {
		// A refused key is the CLI's own words only when that CLI is here,
		// or exited just now and left them above the shell's prompt.
		// Asked of those two by name: two CLIs' rows can read alike
		// (OpenCode and Codex both pass on OpenAI's "Incorrect API key
		// provided"), and the words are the one in front's.
		for _, p := range []string{prog, prev} {
			if p == "" {
				continue
			}
			if d, f := harnessKeyRefusedRowIn(tail, p); f != "" {
				drawn, flat, rule, refused = d, f, "key refused ("+p+")", p
				break
			}
		}
		if flat == "" {
			drawn, flat, rule = harnessProblemRowIn(tail, prog)
		}
	}
	bad := flat != ""
	key := ""
	if bad {
		key = harnessRowKey(rule, flat)
	}
	now := harnessNow()
	a.metaMu.Lock()
	h := &a.harness
	changed := false
	var logRow, logRule string
	switch {
	case atWork && h.down:
		// Seen at work: logged in, now.
		h.down, h.gone, h.badKey, changed = false, 0, "", true
	case bad:
		h.gone = 0
		if key != h.badKey {
			// The first problem row, or a different one: start its window. A
			// redraw's torn frame reads as a key of its own, so its window
			// restarts and never reaches harnessDownFor.
			h.badKey, h.badRule, h.badAt = key, rule, now
		}
		// A CLI that refused its key and exited (no agent in front now):
		// those are its last words, not a glimpse, and count at once — a
		// read later, the agent was said to have "ended" in between.
		exited := refused != "" && !isAgentProgram(prog)
		if !h.down && (exited || now.Sub(h.badAt) >= harnessDownFor) {
			h.down, h.since, changed = true, now, true
			logRow, logRule = harnessRedact(drawn), rule
		}
	default:
		if h.gone == 0 {
			h.goneAt = now
		}
		h.badKey = ""
		if h.gone++; h.down && (h.gone >= harnessUpAfter || now.Sub(h.goneAt) >= harnessUpFor) {
			h.down, changed = false, true
		}
	}
	if !h.down {
		h.refused = ""
	} else if bad {
		h.refused = refused
	}
	down := h.down
	a.metaMu.Unlock()
	if changed && down && logRow != "" {
		// The matched row and the rule that took it — rows from the screen
		// only, never a credential — so the next false flip names its frame.
		log.Printf("harness health: %q read as logged out — %s matched %q", prog, logRule, logRow)
	}
	if changed && !down {
		// Logged in again: the next tick's screen reading decides the state.
		a.setAttnState("")
	}
}

// harnessReadAt is when the screen should be read again for the health
// state to settle, whatever else the screen does: a notice seen once is
// confirmed a read later, and one gone from a logged-out screen clears at
// harnessUpFor. Zero when nothing waits on a read.
func (a *Agent) harnessReadAt() time.Time {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	h := &a.harness
	switch {
	case !h.down && h.badKey != "":
		// Read again when the row's window is up, in case the screen sits
		// still: a static logged-out screen must go down all the same.
		return h.badAt.Add(harnessDownFor)
	case h.down && h.gone > 0:
		return h.goneAt.Add(harnessUpFor)
	}
	return time.Time{}
}

// harnessSlowToTurnAway are the agents a turn of which runs for a while
// before it says it cannot run: pi with no model to run on works for over
// 2 s before "Error: No API key found for the selected model." Two seconds of
// work is no proof it took the message: the whole window is waited out.
var harnessSlowToTurnAway = map[string]bool{"pi": true}

// harnessKeyRefused is the CLI that, as the agent here is logged out,
// refused the key it was given ("" when it has no login at all).
func (a *Agent) harnessKeyRefused() string {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	return a.harness.refused
}

// harnessDown reports whether the agent here is logged out.
func (a *Agent) harnessDown() bool {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	return a.harness.down
}

// harnessTurnedAway watches, just after a message was typed in, whether the
// agent turned it away for want of a login — true as soon as it says so;
// false once it is plainly working on it, or after a while.
func (a *Agent) harnessTurnedAway() bool {
	start := time.Now()
	for time.Since(start) < 6*time.Second {
		if a.harnessDown() {
			return true
		}
		a.metaMu.Lock()
		working, prog := a.attnState == "working", strings.TrimPrefix(a.attnFG, "-")
		a.metaMu.Unlock()
		if working && time.Since(start) > 2*time.Second && !harnessSlowToTurnAway[prog] {
			return false
		}
		time.Sleep(attnInterval)
	}
	return a.harnessDown()
}
