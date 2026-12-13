// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/gorilla/websocket"

	"reminal/internal/protocol"
)

// A new session's folder field offers the folders its typed path could go on
// to (TypeDirFolders): "~/Desk" asks for the folders in ~ whose names begin
// "Desk". Asked as a person types, so each answer is one folder read, never
// below it: its names read in chunks, matched by the typed prefix, and the
// read stops at folderSuggestMax matches or folderSuggestTime, whichever
// comes first — a folder of 100,000 names costs no more than its first
// matches. The folder read is the one a session would start in, checked as
// resolveSpawnDir checks it (the session user's home for "~", links
// resolved, one its user can list and enter), opened without following a
// link put in since (openFolderListing); each folder offered is one
// that user can enter. Names only, never a file's.

// folderSuggestMax caps the folders one answer names; more is said, not sent.
const folderSuggestMax = 50

// folderSuggestTime bounds how long one answer may read its folder.
const folderSuggestTime = time.Second

// folderSuggestChunk is how many names a folder is read in at a time.
const folderSuggestChunk = 256

// folderSuggestions is what a typed folder path could go on to.
type folderSuggestions struct {
	Folders []string // names, sorted, at most folderSuggestMax
	More    bool     // more matched than were sent (or the read ran out of time)
}

// splitTyped is a typed folder path as the folder to read and the start of a
// name in it: "~/Desk" is "~/" and "Desk", "~/Desktop/" is "~/Desktop/" and
// "", "~" is "~" and "", "proj" is "~" (the home folder, as resolveSpawnDir
// takes a bare name) and "proj".
func splitTyped(typed string) (dir, prefix string) {
	if typed == "" || typed == "~" {
		return "~", ""
	}
	i := strings.LastIndexAny(typed, folderSeparators)
	if i < 0 {
		return "~", typed
	}
	return typed[:i+1], typed[i+1:]
}

// suggestFolders lists the folders typed could go on to, within the cap and
// the time. Its error is resolveSpawnDir's, in words, for the folder read.
func suggestFolders(typed string, now func() time.Time) (folderSuggestions, error) {
	var out folderSuggestions
	typed = strings.TrimLeftFunc(typed, unicode.IsSpace)
	dirPart, prefix := splitTyped(typed)
	dir, err := resolveSpawnDir(dirPart)
	if err != nil {
		return out, err
	}
	// Opened as a session would see it, and listed from that very folder
	// (openFolderListing): never a folder swapped in since it was checked.
	l, err := openFolderListing(dir)
	if err != nil {
		shown := strings.TrimRight(dirPart, folderSeparators)
		if shown == "" {
			shown = dirPart
		}
		return out, errors.New(shown + ": this machine doesn't have permission to open it")
	}
	defer l.f.Close()
	deadline := now().Add(folderSuggestTime)
	hidden := strings.HasPrefix(prefix, ".")
	low := strings.ToLower(prefix)
	for len(out.Folders) <= folderSuggestMax {
		if now().After(deadline) {
			out.More = true
			break
		}
		ents, err := l.f.ReadDir(folderSuggestChunk)
		for _, e := range ents {
			name := e.Name()
			if !strings.HasPrefix(strings.ToLower(name), low) || (!hidden && strings.HasPrefix(name, ".")) ||
				strings.IndexFunc(name, unicode.IsControl) >= 0 {
				continue
			}
			if !l.folder(e) {
				continue
			}
			out.Folders = append(out.Folders, name)
			if len(out.Folders) > folderSuggestMax {
				break
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && len(ents) == 0 {
				return out, err
			}
			if errors.Is(err, io.EOF) {
				break
			}
		}
	}
	if len(out.Folders) > folderSuggestMax {
		out.Folders, out.More = out.Folders[:folderSuggestMax], true
	}
	sort.Slice(out.Folders, func(i, j int) bool {
		a, b := strings.ToLower(out.Folders[i]), strings.ToLower(out.Folders[j])
		if a != b {
			return a < b
		}
		return out.Folders[i] < out.Folders[j]
	})
	return out, nil
}

// handleDirFolders answers a folder field's TypeDirFolders: the folders its
// typed path could go on to, or why the folder it names would not do.
func (a *Agent) handleDirFolders(conn *websocket.Conn, data string) {
	if ok, wait := a.takeDir(dirActFolders); !ok {
		a.dirBusy(conn, protocol.TypeDirFolders, data, wait)
		return
	}
	var req struct {
		Path  string `json:"path"`
		ReqID string `json:"req_id"`
	}
	if !a.decryptDir(data, &req) {
		return
	}
	reply := struct {
		ReqID        string   `json:"req_id,omitempty"`
		Folders      []string `json:"folders"`
		More         bool     `json:"more,omitempty"`
		Error        string   `json:"error,omitempty"`
		Missing      []string `json:"missing,omitempty"`
		MissingUnder string   `json:"missing_under,omitempty"`
	}{ReqID: req.ReqID, Folders: []string{}}
	if len(req.Path) > folderPathMax {
		reply.Error = "that folder path is too long"
	} else if got, err := suggestFolders(req.Path, time.Now); err != nil {
		reply.Error = err.Error()
		// The typed folder doesn't exist but could be made (under home, no link
		// in the way): name the missing folders so the field can offer to make
		// them before anything starts, the same as a new-session spawn refusal.
		var m *missingDirError
		if errors.As(err, &m) && len(m.names) > 0 {
			reply.Missing, reply.MissingUnder = m.names, m.under
		}
	} else {
		reply.Folders, reply.More = got.Folders, got.More
	}
	a.sendWindowMsg(conn, protocol.TypeDirFolders, reply)
}

// folderPathMax caps a typed folder path asked about (bytes).
const folderPathMax = 4096

// folderSeparators are what end a folder in a typed path here ("/", and on
// Windows "\" too).
const folderSeparators = "/" + string(filepath.Separator)
