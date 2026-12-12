// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"bytes"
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

// secretOutputHas reports whether a command's output shows the value: as
// it is, or in base64 (standard and URL, at each of the three alignments it
// can sit at inside a longer encoding), hex, or URL-encoded.
func secretOutputHas(out, value []byte) bool {
	if len(value) == 0 || len(out) == 0 {
		return false
	}
	if bytes.Contains(out, value) {
		return true
	}
	lower := bytes.ToLower(out)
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
			s := e.EncodeToString(part[:whole])
			if bytes.Contains(out, []byte(s)) {
				return true
			}
		}
	}
	return false
}
