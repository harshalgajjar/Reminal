// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

// droidExitNotices are what Droid 1.29.0 prints as it exits when Factory
// turns its sign-in away: the FACTORY_API_KEY it was given ("is set but
// appears to be invalid"), or a login session that may have expired ("log
// in again using /login"). One line, wrapped at the terminal's width, in
// the language of LANG (English, Italian, Japanese, Chinese and Korean, as
// its login screens are), then the shell is in front: read only there, as
// Claude Code's are (exitNoticeAt). English and Italian recorded in Docker
// with a key Factory refused; the rest from Droid's own strings.
var droidExitNotices = loginAll(
	loginParagraphs("", "authenticationfailed.",
		`authenticationfailed\.factory_api_keyissetbutappearstobeinvalid\.unsetitorreplaceitwithavalidkey`,
		`authenticationfailed\.yourloginsessionmayhaveexpired\.pleaseloginagainusing/login`,
	),
	loginParagraphs("", "autenticazionenonriuscita.",
		`autenticazionenonriuscita\.factory_api_keyèimpostatamasembranonesserevalida\.rimuovilaosostituiscilaconunachiavevalida`,
		`autenticazionenonriuscita\.lasessionediloginpotrebbeesserescaduta\.accedidinuovousando/login`,
	),
	loginParagraphs("", "認証に失敗しました。",
		`認証に失敗しました。factory_api_keyが設定されていますが、無効なようです。設定を解除するか、有効なキーに置き換えてください。?`,
		`認証に失敗しました。ログインセッションの有効期限が切れている可能性があります。/loginで再度ログインしてください。?`,
	),
	loginParagraphs("", "认证失败。",
		`认证失败。factory_api_key已设置，但似乎无效。请取消设置或替换为有效密钥。?`,
		`认证失败。您的登录会话可能已过期。请使用/login重新登录。?`,
	),
	loginParagraphs("", "인증에실패했습니다.",
		`인증에실패했습니다\.factory_api_key가설정되어있지만유효하지않은것같습니다\.해제하거나유효한키로교체하세요`,
		`인증에실패했습니다\.로그인세션이만료되었을수있습니다\./login을사용해다시로그인하세요`,
	),
)
