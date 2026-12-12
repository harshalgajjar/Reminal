// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"syscall"
	"unicode"
)

// secretReason is the system's short words for a failure (an errno's text
// where there is one), at most 200 characters, and "" if it shows the
// value in any form secretOutputHas knows.
func secretReason(err error, value []byte) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	var errno syscall.Errno
	if errors.As(err, &errno) {
		s = errno.Error()
	}
	s = secretCleanText(s)
	if len(value) > 0 && secretOutputHas([]byte(s), value) {
		return ""
	}
	if len(s) > 200 {
		s = strings.ToValidUTF8(s[:200], "")
	}
	return s
}

// secretPartLen is the shortest run of the value's bytes that counts as
// showing it.
const secretPartLen = 8

// secretOutputHas reports whether a command's output shows the value: as it
// is, reversed, or any secretPartLen-byte run of either; or encoded: hex
// (any case, spaced or with colons), base64 (standard and URL, at each of
// the three alignments inside a longer encoding, wrapped at any width),
// base32 (at each of five alignments), or URL-encoded.
func secretOutputHas(out, value []byte) bool {
	if len(value) == 0 || len(out) == 0 {
		return false
	}
	if secretOutputHasAsIs(out, value) {
		return true
	}
	return secretOutputHasNormalised(out, value)
}

// secretSeparators are what output puts between characters to lay them
// out (hex's colons, dumps' escapes, quoting): dropped before comparing.
const secretSeparators = ":-_.,;|'\"`\\/"

// secretNorm is b with everything that can sit between the key's own
// characters taken out: zero-width, bidi and control characters
// (secretBadRune), all white space, and secretSeparators. An agent strips
// these to read a key spread out by them, so the check does too.
func secretNorm(b []byte) []byte {
	return bytes.Map(func(r rune) rune {
		if secretBadRune(r) || unicode.IsSpace(r) || strings.ContainsRune(secretSeparators, r) {
			return -1
		}
		return r
	}, b)
}

// secretOutputHasNormalised looks for every form of the value (as it is,
// reversed, any secretPartLen run of either, hex, URL-encoded, base64,
// base32) in the normalised output, all normalised the same way and
// compared without letter case.
func secretOutputHasNormalised(out, value []byte) bool {
	text := bytes.ToLower(secretNorm(out))
	defer wipe(text)
	if len(text) == 0 {
		return false
	}
	rev := make([]byte, len(value))
	for i := range value {
		rev[len(value)-1-i] = value[i]
	}
	defer wipe(rev)
	for _, v := range [][]byte{value, rev} {
		nv := bytes.ToLower(secretNorm(v))
		hit := len(nv) > 0 && (bytes.Contains(text, nv) || secretHasPart(text, nv))
		wipe(nv)
		if hit {
			return true
		}
	}
	// Hex is also written with a 0x or \x before each byte: x is no hex
	// digit, so it is dropped for the hex form alone.
	hexText := bytes.ReplaceAll(text, []byte("x"), nil)
	defer wipe(hexText)
	if bytes.Contains(hexText, []byte(hex.EncodeToString(value))) {
		return true
	}
	var forms []string
	forms = append(forms, url.QueryEscape(string(value)), url.PathEscape(string(value)))
	for skip := 0; skip < 3 && skip < len(value); skip++ {
		part := value[skip:]
		if whole := len(part) / 3 * 3; whole >= 3 {
			forms = append(forms, base64.StdEncoding.EncodeToString(part[:whole]), base64.URLEncoding.EncodeToString(part[:whole]))
		}
	}
	for skip := 0; skip < 5 && skip < len(value); skip++ {
		part := value[skip:]
		if whole := len(part) / 5 * 5; whole >= 5 {
			forms = append(forms, base32.StdEncoding.EncodeToString(part[:whole]), base32.HexEncoding.EncodeToString(part[:whole]))
		}
	}
	for _, f := range forms {
		nf := bytes.ToLower(secretNorm([]byte(f)))
		if len(nf) > 0 && bytes.Contains(text, nf) {
			return true
		}
	}
	return false
}

// secretOutputHasAsIs is the check on the output as it came.
func secretOutputHasAsIs(out, value []byte) bool {
	rev := make([]byte, len(value))
	for i := range value {
		rev[len(value)-1-i] = value[i]
	}
	defer wipe(rev)
	for _, v := range [][]byte{value, rev} {
		if bytes.Contains(out, v) || secretHasPart(out, v) {
			return true
		}
	}
	// Encodings are looked for with what lays them out taken away: line
	// wrapping and spacing, and hex's separators.
	compact := bytes.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n', ':':
			return -1
		}
		return r
	}, out)
	lower := bytes.ToLower(compact)
	upper := bytes.ToUpper(compact)
	if bytes.Contains(lower, []byte(hex.EncodeToString(value))) {
		return true
	}
	for _, enc := range []string{url.QueryEscape(string(value)), url.PathEscape(string(value))} {
		if enc != string(value) && bytes.Contains(out, []byte(enc)) {
			return true
		}
	}
	for skip := 0; skip < 3 && skip < len(value); skip++ {
		part := value[skip:]
		whole := len(part) / 3 * 3
		if whole < 3 {
			continue
		}
		for _, e := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding} {
			if bytes.Contains(compact, []byte(e.EncodeToString(part[:whole]))) {
				return true
			}
		}
	}
	for skip := 0; skip < 5 && skip < len(value); skip++ {
		part := value[skip:]
		whole := len(part) / 5 * 5
		if whole < 5 {
			continue
		}
		for _, e := range []*base32.Encoding{base32.StdEncoding, base32.HexEncoding} {
			if bytes.Contains(upper, []byte(e.EncodeToString(part[:whole]))) {
				return true
			}
		}
	}
	return false
}

// secretHasPart reports whether out holds any secretPartLen-byte run of v.
func secretHasPart(out, v []byte) bool {
	if len(v) < secretPartLen || len(out) < secretPartLen {
		return false
	}
	parts := make(map[string]struct{}, len(v))
	for i := 0; i+secretPartLen <= len(v); i++ {
		parts[string(v[i:i+secretPartLen])] = struct{}{}
	}
	for i := 0; i+secretPartLen <= len(out); i++ {
		if _, ok := parts[string(out[i:i+secretPartLen])]; ok {
			return true
		}
	}
	return false
}
