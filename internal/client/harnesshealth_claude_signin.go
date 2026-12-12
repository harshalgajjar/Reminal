// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import "strings"

// Claude Code's sign-in notices of several sentences, each read as a whole
// paragraph (loginParagraphs): its words to the last, and nothing after.

// claudeNothingSent are Claude Code's notices (2.1.332 on) for a message it
// did not send because the sign-in the session began on is gone, was
// replaced, or was never known; because the session cannot go on with the
// sign-in there is now (2.1.333), one made here or one set by a profile or
// a workload identity; or because it has held a conversation its
// organization keeps to itself. The ones of that family that are no
// sign-in to make again are not here: one that passes ("couldn't be
// confirmed. Try again."), and a key, a provider or an address set in its
// settings.
var claudeNothingSent = loginParagraphs(noticeMarksOf("claude"), "nothingwassent:",
	"nothingwassent:thissession.?ssign-in(?:isgone,possiblyaftera/loginor/logoutinanotherterminal|wasreplacedbyoneforadifferentorunknownorganization)\\.tocontinuehere,signinagaintotheorganizationthissessionbeganon\\.run/logininaninteractivesession,chooseanthropicconsoleaccount,thensigninwithyourconsoleaccount\\.ifanothertoolmadethissign-in,usethattool\\.touse(?:another|thenew)sign-in,startanewsession",
	"nothingwassent:theorganizationofthissession.?ssign-inwasn.?tknownwhenitbegan,sothere.?snowaytoconfirmthatthesign-inisunchanged\\.ifthissessionisinteractive,run/loginhere,chooseanthropicconsoleaccount,thensigninwithyourconsoleaccount,andsignintotheorganizationitbeganon\\.otherwisesigninagainwiththetoolthatmadethissign-in,thenstartanewsession",
	"nothingwassent:thissessioncan.?tcontinueonyourcurrentsign-in\\.(?:tocontinueithere,signinagainwiththeaccountorapikeyitbeganwith|anthropic_profileoraworkloadidentitysetsthatsign-in,soaclaude\\.ailoginwon.?ttakeitsplace\\.tocontinuethissession,changeanthropic_profileortheworkloadidentity)\\.tokeepyourcurrentsign-in,startanewsession",
	"nothingwassent:thissessionhasheldaconversationfromanorganizationwhosepolicydisablesusingitoutsidethatorganization\\.togoon,youcansignintothatorganizationwithnoapikeyortokensetinitsplace,orrestartclaudecode",
)

// Claude Code 2.1.335's notices that a session cannot go on until the person
// signs in again: "Not logged in, so this conversation can't be resumed. Log
// in to the organization it's from with claude auth login or /login …" (and,
// if the login is there but unreadable, unlock the keychain), and "To
// continue, exit, then sign in again … rerun … with --resume". Each is its
// own lead phrase, a clause of its own, then the sign-in how-to; the middle
// (which organization, the keychain remedy, the folder) is left general and
// the notice pinned by its lead, its how-to and its own last words — so a
// reword of the middle still reads, while an agent quoting "can't be resumed"
// and carrying on in a sentence of its own does not (the paragraph is matched
// whole, to its end).
const (
	claudeResumeNotLogged  = `notloggedin,sothisconversationcan.?tberesumed\.loginto[^·]{0,60}?(?:claudeauthlogin|/login)[^·]{0,220}?,thentryagain`
	claudeResumeToContinue = `tocontinue,exit,thensigninagain[^·]{0,220}?--resumeandnoprompt`
)

// claudeResumeSignIn reads those notices in a turn, where Claude Code draws
// them under its notice mark. Printed above the shell as it exits, they have
// no mark: read there too, as claudeExitNotices.
var claudeResumeSignIn = loginAll(
	loginParagraphs(noticeMarksOf("claude"), "notloggedin", claudeResumeNotLogged),
	loginParagraphs(noticeMarksOf("claude"), "tocontinue", claudeResumeToContinue),
)

// claudePasteAddressSignIn reads Claude Code 2.1.335's sign-in that takes the
// address of a page that would not load (takesPastedAddress): the label above
// the box it waits at, the help under it, the "don't paste" note, and the
// error when the pasted address is for another sign-in. Drawn plain on the
// sign-in screen, each read as a whole paragraph (so a wrap landing at a
// sentence end does not split it), and led by its own words so an agent
// telling someone to sign in at a URL ("First, sign in at the URL below") is
// not taken for it.
var claudePasteAddressSignIn = loginAll(
	loginParagraphs("", "ifyouend",
		`ifyouendonapagethatwon.?tload,comebackandpasteitsaddress\.first,signinattheurlbelow`,
	),
	loginParagraphs("", "ifapage",
		`ifapagewon.?tloadaftersign-in,pasteitsaddresshereandnowhereelse\.copyitonlyfromyourownbrowser`,
	),
	loginParagraphs("", "don",
		`don.?tpasteanythinghere\.ifyourbrowsercan.?treachthiscomputer,pressctrl\+c,startclaudecode,andrun/login\.signinagainthere,thenpastetheaddressofthepagethatwon.?tload`,
	),
	loginParagraphs("", "thataddress",
		`thataddressdoesn.?tmatchthissign-in\.signinattheurlonthisscreen,thenpastethewholeaddressofthepagethatwon.?tload`,
	),
)

// claudeExitNotices are what Claude Code 2.1.333 prints as it exits for a
// sign-in to make again: its organization's settings not loaded because the
// sign-in was refused, so the session did not start; a gateway (named by
// its address) that did not accept a new sign-in; and a conversation
// resumed away from the organization that keeps it to itself. Printed with
// no mark, and the shell is in front after them: read only there, never
// inside a turn (exitNoticeAt). The first's sibling, with no sign-in in it
// ("Try again; if this persists, contact your admin."), is not one, nor is
// the banner that turns Remote Control off for such a conversation: the
// session goes on.
var claudeExitNotices = loginAll(
	loginParagraphs("", "claudecodecouldn",
		"claudecodecouldn.?tloadyourorganization.?ssettingsbecauseyoursign-inwasrefused,sothissessiondidn.?tstart\\.signinagain,oraskanadminofyourorganization",
	),
	loginParagraphs("", "cloudgateway",
		"cloudgatewayhttps?://[a-z0-9.\\-_:/%?=&@+~#\\[\\]]{1,200}didnotacceptthenewsign-in\\.start`?claude`?totry/loginagain,orcontactyouradministrator",
	),
	loginParagraphs("", "thisconversationisfrom",
		"thisconversationisfromanorganizationwhosepolicydisablesusingitoutsidethatorganization\\.toresumeit,youcansignintothatorganizationwithnoapikeyortokensetinitsplace,orstartanewconversation",
	),
	// 2.1.335's resume / unreadable-login notices, printed as a failed
	// resume exits (claudeResumeSignIn reads them in a turn).
	loginParagraphs("", "notloggedin", claudeResumeNotLogged),
	loginParagraphs("", "tocontinue", claudeResumeToContinue),
	// 2.1.341, with this machine's settings requiring an organization
	// (forceLoginOrgUUID) its token could not be checked against: four
	// sentences, the organization by its id, ending on the sign-in to
	// make again. It may be the network, as it says, but it exits all the
	// same, and the command it names is a sign-in.
	loginParagraphs("", "unabletoverifyorganization",
		"unabletoverifyorganizationforthecurrentauthenticationtoken\\.thismachinerequiresorganization[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}butthetokencouldnotbevalidated\\.thismaybeanetworkerror,orthetokenmayhavebeenrevoked\\.tryagain,orrun:`?claudeauthlogin`?",
	),
)

// claudeSubscriptionMarks are the marks Claude Code 2.1.341 leads its
// subscription notices with: "∷", its mark for its own rows in a turn, and
// "⎿", the one its notices had before. Not "●", which is also an answer's:
// an agent repeating the words in its reply is not the CLI saying them.
const claudeSubscriptionMarks = "∷⎿"

// claudeSubscriptionRefused are Claude Code 2.1.341's notices for a
// claude.ai subscription it is signed in with and cannot use: a payment past
// due ("∷ Claude Code can't use your Claude subscription, usually because a
// payment is past due · Pay or renew at https://claude.ai/settings/billing
// (if you just paid, try again shortly), or use an Anthropic API key
// instead"), or, on a team or enterprise plan, its organization turning
// that access off ("∷ Your organization has disabled Claude subscription
// access for Claude Code · Use an Anthropic API key instead, or ask your
// admin to enable access"). It has a sign-in, and it was refused: every
// message is turned away until the owner pays, gets access, or gives it a
// key, so each is read as a refused sign-in (harnessKeyRefusals). A notice
// several rows long at a narrow width, so each is read as a whole paragraph
// under its mark: carried on in words of its own, it is not it.
var claudeSubscriptionRefused = loginAll(
	loginParagraphs(claudeSubscriptionMarks, "claudecodecan",
		`claudecodecan.?tuseyourclaudesubscription,usuallybecauseapaymentispastdue·payorrenewathttps://claude\.ai/settings/billing(?:\(ifyoujustpaid,tryagainshortly\))?,oruseananthropicapikeyinstead`,
	),
	loginParagraphs(claudeSubscriptionMarks, "yourorganization",
		`yourorganizationhasdisabledclaudesubscriptionaccessforclaudecode·useananthropicapikeyinstead,oraskyouradmintoenableaccess`,
	),
)

// claudeAccountOnHold is Claude Code 2.1.341 turned away because the account
// it is signed in with is on hold: the service's 400 with that error ("∷ API
// Error: 400 account_on_hold"), its own words, under its mark. As with a
// subscription it cannot use, it has a sign-in and it was refused: nothing
// goes through until the account's owner acts, so it is read as a refused
// sign-in (harnessKeyRefusals). The whole paragraph, so an error that goes
// on in other words is not it.
var claudeAccountOnHold = loginParagraphs(claudeSubscriptionMarks, "apierror:400",
	`apierror:400account_on_hold`,
)

// exitNoticeAt reports whether row i starts one of rs, a CLI's last words
// before it exited: a row with no mark before its words, not under an
// answer's or a notice's mark (the rows above it, up to a blank row, a row
// with no words or a prompt's row: the command that started the CLI), and
// its rows together the notice's words, whole. The rows under it may go on
// with the shell's prompt, which has words of its own ("me@box:~$"), so the
// notice ends where one of its rows ends; a sentence that goes on after its
// words on the same row is not it.
func (l loginLines) exitNoticeAt(i int, rs []loginRow) bool {
	lead, core, ok := l.core(i)
	if !ok || lead != "" {
		return false
	}
	var starts []loginRow
	for _, r := range rs {
		if strings.HasPrefix(core, r.para) {
			starts = append(starts, r)
		}
	}
	if len(starts) == 0 {
		return false
	}
	for j := i - 1; j >= 0; j-- {
		lead, ok := l.lead(j)
		if !ok || strings.ContainsAny(lead, l.marks.prompt) {
			break
		}
		if strings.ContainsAny(lead, l.marks.answer) {
			return false
		}
	}
	para := core
	for j := i + 1; len(para) <= loginParagraphMax; j++ {
		for _, r := range starts {
			if r.re.MatchString(para) {
				return true
			}
		}
		if j >= len(l.rows) {
			break
		}
		next := l.rows[j]
		if wordAt(next) < 0 {
			break
		}
		para += next
	}
	return false
}

// claudeGatewaySignIn are Claude Code's notices (2.1.330 on) for a sign-in
// to an organization's gateway, or an organization's own sign-in, that the
// person has to make again: not signed in, ended, its renewal refused, not
// accepted; a request it did not send for want of it; the organization's
// sign-in not named by this computer's settings; and, at the sign-in
// itself, a token past its time by this computer's clock, and the
// organization changed meanwhile. Its notices beside these that ask for
// another try, a restart or an administrator are not sign-ins to make.
var claudeGatewaySignIn = loginAll(
	loginParagraphs(noticeMarksOf("claude"), "youarenotsignedintoyourorganization",
		"youarenotsignedintoyourorganization.?sgateway\\.run/logininclaudecode,orrunclaudeauthlogin--organization-gatewayinaterminal",
	),
	loginParagraphs(noticeMarksOf("claude"), "yoursign-intoyourorganization",
		"yoursign-intoyourorganization.?sgatewayhasended\\.run/logininclaudecode,orrunclaudeauthlogin--organization-gatewayinaterminal",
	),
	loginParagraphs(noticeMarksOf("claude"), "therequesttorenewyoursign-in",
		"therequesttorenewyoursign-intoyourorganization.?sgatewaywasrefused\\.run/logininclaudecode,orrunclaudeauthlogin--organization-gatewayinaterminal\\.ifthesign-infailstoo,askyouradministrator",
	),
	loginParagraphs(noticeMarksOf("claude"), "yourorganization",
		"yourorganization.?sgatewaydidnotacceptyoursign-in\\.claudecodecannotrenewit\\.run/logininclaudecode,orrunclaudeauthlogin--organization-gatewayinaterminal",
	),
	loginParagraphs(noticeMarksOf("claude"), "claudecodedidnotsendthisrequest",
		"claudecodedidnotsendthisrequest\\.yourorganizationsendsclaudecode.?srequeststhroughitsgateway,whichyouaren.?tsignedinto,and/logincan.?tofferthatsign-inhere",
		"claudecodedidnotsendthisrequest\\.yoursign-intoyourorganization.?sgatewayhasexpired(?:·run/logintosignintoitagain|\\.signinginagainneedsaninteractivesession:start`?claude`?inaterminal,run/loginandsignintothegateway\\.thenrunthisagain)",
		"claudecodedidnotsendthisrequest\\.thissessionsendsitsrequeststotheapiproviderthatcamewithanorganizationsign-in,butthesessionnolongerrunsunderthatsign-in\\.usually,thisisbecauseyousignedoutorsignedintoanotheraccount,inthiswindoworinanotherwindow\\.tocontinue,run/loginandchoosetheorganizationthatyouradministratorsmanageinanthropic.?senterpriseadminconsole\\.ifclaudecodestilldoesnotsendrequests,exitandrun`?claude`?\\.anewsessionusestheaccountthatyouaresignedintonow",
	),
	loginParagraphs(noticeMarksOf("claude"), "youhaveanorganizationsign-in",
		"youhaveanorganizationsign-in\\(notaclaude\\.ailogin\\)\\.thiscomputer.?smanagedsettingsdidnotnametheorganizationofthatsign-inwhenclaudecodestarted\\.soclaudecodeusesnoneofthese:thatorganization.?scloudprovider,youranthropicapikey,oryourclaude\\.ailogin\\.touseaclaude\\.ailogin,run/logininaninteractivesession,or`?claudeauthlogin`?atyourshellprompt\\.choosetheaccountororganizationthathasyourclaudesubscription\\.thatloginreplacestheorganizationsign-in\\.orrun`?claudeauthlogout`?,whichsignsyououtofeveryaccount\\.thenstartclaudecodeagainwithyourapikey,orsignin\\.oraskyouritadministratortoaddtheorganizationtoforceloginorguuidinthiscomputer.?smanagedsettings,ifitisn.?tthereyet\\.thenstartclaudecodeagainwithnoapikeyset,becausethatsettingrefusesone",
	),
	loginParagraphs(noticeMarksOf("claude"), "bythiscomputer",
		"bythiscomputer.?sclock,thetokenfromyourorganization.?sidentityproviderhasexpiredorisabouttoexpire\\.checkthedateandtimeonthiscomputer\\.thensigninagain",
	),
	loginParagraphs(noticeMarksOf("claude"), "theorganizationsign-inchanged",
		"theorganizationsign-inchangedwhileyouweresigningintothegateway\\.run/logininclaudecodeandchoosetheorganizationthatyouradministratorsmanageinanthropic.?senterpriseadminconsole\\.thensignintoitsgateway",
	),
)
