// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The on-screen banner: while a control session is on, the person at the
// computer sees who is controlling it, on top of every window, on the
// desktop that has input. It is the host's to show and hide; no command
// hides it, and its one button only ends the session (Host.StopLocal).

// Banner is what draws it (banner_windows.go; a fake in tests). Show puts
// it up or changes its words; Hide takes it down. Both are idempotent.
type Banner interface {
	Show(text string)
	Hide()
}

// The banner's words, all of them here.
const (
	bannerOwner = "This computer is being controlled from %s through reminal"
	bannerAgent = "This computer is being controlled by %s, an agent allowed by %s, through reminal"
	// BannerStop is the banner's one button.
	BannerStop = "Stop"
)

// bannerText is what the banner says for an act taken from device (its
// label or fingerprint) for actor.
func bannerText(device, actor string) string {
	if name, ok := strings.CutPrefix(actor, "agent:"); ok {
		return fmt.Sprintf(bannerAgent, DisplayName(name), device)
	}
	return fmt.Sprintf(bannerOwner, device)
}

// maxNameRunes bounds a name on the banner.
const maxNameRunes = 48

// DisplayName makes a name fit to draw: control and format characters
// (which could reorder the line around it) dropped, spaces folded, at most
// maxNameRunes characters.
func DisplayName(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	var b strings.Builder
	n, space := 0, false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			continue
		}
		if n == maxNameRunes {
			break
		}
		if space {
			if n+2 > maxNameRunes { // no room for the space and a character
				break
			}
			b.WriteByte(' ')
			n++
			space = false
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
