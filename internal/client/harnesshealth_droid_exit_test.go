// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"strings"
	"testing"
)

// droidRefusedSignIns are what Droid 1.29.0 prints as it exits when Factory
// turns its sign-in away: the FACTORY_API_KEY it was given, or a login
// session that has expired; in each language it draws (English and Italian
// recorded in Docker with a key Factory refused, the rest from its strings).
var droidRefusedSignIns = []string{
	"Authentication failed. FACTORY_API_KEY is set but appears to be invalid. Unset it or replace it with a valid key.",
	"Authentication failed. Your login session may have expired. Please log in again using /login.",
	"Autenticazione non riuscita. FACTORY_API_KEY è impostata ma sembra non essere valida. Rimuovila o sostituiscila con una chiave valida.",
	"Autenticazione non riuscita. La sessione di login potrebbe essere scaduta. Accedi di nuovo usando /login.",
	"認証に失敗しました。FACTORY_API_KEY が設定されていますが、無効なようです。設定を解除するか、有効なキーに置き換えてください。",
	"認証に失敗しました。ログインセッションの有効期限が切れている可能性があります。/login で再度ログインしてください。",
	"认证失败。FACTORY_API_KEY 已设置，但似乎无效。请取消设置或替换为有效密钥。",
	"认证失败。您的登录会话可能已过期。请使用 /login 重新登录。",
	"인증에 실패했습니다. FACTORY_API_KEY가 설정되어 있지만 유효하지 않은 것 같습니다. 해제하거나 유효한 키로 교체하세요.",
	"인증에 실패했습니다. 로그인 세션이 만료되었을 수 있습니다. /login을 사용해 다시 로그인하세요.",
}

// hardWrap is text as a terminal of width columns draws it: cut at the
// width, mid-word if need be.
func hardWrap(text string, width int) string {
	var rows []string
	r := []rune(text)
	for len(r) > width {
		rows = append(rows, string(r[:width]))
		r = r[width:]
	}
	return strings.Join(append(rows, string(r)), "\n")
}

// Droid's refused sign-in is its last words before it exits: read with the
// shell in front, at any width, under any prompt; not with Droid in front
// (its turn may quote them), nor run on into more words, nor in an answer.
func TestDroidsRefusedSignInIsReadAboveAShell(t *testing.T) {
	for _, text := range droidRefusedSignIns {
		for width := 40; width <= 240; width += 7 {
			for _, shell := range []struct{ above, under string }{
				{"$ droid\n", "\n$ "},
				{"me@box:~/work$ droid\n", "\nme@box:~/work$ "},
				{"❯ FACTORY_API_KEY=fk-x droid\n", "\n❯ "},
				{"work % droid\n", "\nwork % ls\nmain.go  go.mod\nwork % "},
				{"", ""},
			} {
				screen := shell.above + hardWrap(text, width) + shell.under
				for _, prog := range []string{"", "zsh", "bash"} {
					if !harnessProblemIn(screen, prog) {
						t.Errorf("%.30s… at %d columns, as %q, not read as a sign-in problem:\n%s", text, width, prog, screen)
					}
				}
			}
		}
	}
	for _, not := range []struct{ why, screen string }{
		{"words run on after it", "$ droid\n" + droidRefusedSignIns[0] + " So I set a new key and it works now.\n$ "},
		{"words run on after it", "$ droid\n" + droidRefusedSignIns[3] + " Poi ho rifatto il login.\n$ "},
		{"quoted in an answer", "⏺ Droid said:\n  " + droidRefusedSignIns[1] + "\n\n$ "},
		{"only its first words", "$ droid\nAuthentication failed. FACTORY_API_KEY is set but appears to be\n$ "},
	} {
		for _, prog := range []string{"", "bash"} {
			if harnessProblemIn(not.screen, prog) {
				t.Errorf("%s, as %q: read as a sign-in problem:\n%s", not.why, prog, not.screen)
			}
		}
	}
}
