// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
)

// helperMainPath is the main package of reminal's full-control helper, as
// Go records it in the program's build info.
const helperMainPath = "reminal/cmd/reminal-helper"

// verifyHelperIdentity: the file is reminal's full-control helper (not
// reminal itself, nor anything else the same signer signed) and was built
// as this reminal was (no older helper). allowUnsigned widens it only as
// checkHelperSigner does: for an unsigned reminal, a dev build.
func verifyHelperIdentity(signer func(string) (signerInfo, error), self, exe string, allowUnsigned bool) error {
	s, err := signer(self)
	if err != nil {
		return err
	}
	selfInfo, err := buildinfo.ReadFile(self)
	if err != nil {
		return fmt.Errorf("cannot read this reminal's build: %v", err)
	}
	candInfo, err := buildinfo.ReadFile(exe)
	if err != nil {
		return errors.New("that file is not reminal's full-control helper: nothing was installed")
	}
	return helperIdentityOK(candInfo, selfInfo, allowUnsigned && !s.Signed)
}

// helperIdentityOK checks a candidate helper's build info against this
// reminal's. The version is `-X main.version=` from the recorded -ldflags;
// a -trimpath build records no -ldflags, so with neither side's version
// readable it is the commit both were built from (vcs.revision). With
// neither readable, only allowDev passes it.
func helperIdentityOK(cand, self *debug.BuildInfo, allowDev bool) error {
	if cand == nil || cand.Path != helperMainPath {
		return errors.New("that file is not reminal's full-control helper: nothing was installed")
	}
	if self == nil {
		self = &debug.BuildInfo{}
	}
	cv, sv := stampedVersion(cand), stampedVersion(self)
	if cv != "" || sv != "" {
		if cv != sv {
			return fmt.Errorf("that helper is version %s, this reminal is %s: nothing was installed", versionOrUnknown(cv), versionOrUnknown(sv))
		}
		return nil
	}
	cr, sr := buildSetting(cand, "vcs.revision"), buildSetting(self, "vcs.revision")
	switch {
	case cr != "" && sr != "" && cr != sr:
		return fmt.Errorf("that helper was built from %s, this reminal from %s: nothing was installed", shortRev(cr), shortRev(sr))
	case cr != "" && cr == sr:
		return nil
	case allowDev:
		return nil
	}
	return errors.New("that helper's version cannot be checked against this reminal's: nothing was installed")
}

// stampedVersion is the value of the last `-X main.version=<v>` (or
// `-X=main.version=<v>`) in the recorded -ldflags, "" when there is none.
func stampedVersion(b *debug.BuildInfo) string {
	f := strings.Fields(buildSetting(b, "-ldflags"))
	v := ""
	for i := 0; i < len(f); i++ {
		t := unquoteFlag(f[i])
		var def string
		switch {
		case t == "-X" || t == "--X":
			if i+1 >= len(f) {
				continue
			}
			i++
			def = unquoteFlag(f[i])
		case strings.HasPrefix(t, "-X="):
			def = t[len("-X="):]
		case strings.HasPrefix(t, "--X="):
			def = t[len("--X="):]
		default:
			continue
		}
		if s, ok := strings.CutPrefix(def, "main.version="); ok {
			v = s
		}
	}
	return v
}

func unquoteFlag(s string) string {
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

func buildSetting(b *debug.BuildInfo, key string) string {
	for _, s := range b.Settings {
		if s.Key == key {
			return s.Value
		}
	}
	return ""
}

func versionOrUnknown(v string) string {
	if v == "" {
		return "unknown"
	}
	return v
}

func shortRev(r string) string {
	if len(r) > 12 {
		return r[:12]
	}
	return r
}
