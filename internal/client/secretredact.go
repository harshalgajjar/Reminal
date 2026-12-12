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
