// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build !windows

package client

// systemPromptSource has nothing to watch here: the prompts it finds are
// Windows' own (see sysprompt.go).
func systemPromptSource() promptSource { return promptSource{} }
