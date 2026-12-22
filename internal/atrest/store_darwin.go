// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package atrest

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const caseInsensitiveFS = true

// keychainStore keeps the key as a generic password in the login Keychain,
// through /usr/bin/security. Builds are cgo-free, so reminal cannot call the
// Security framework itself; the item's access list therefore trusts the
// `security` tool, which means any process running as this user can read it
// without a prompt — no weaker than a 0600 file, and the key stays out of
// backups and disk images. The login Keychain is a file-based keychain and is
// never synced to iCloud.
type keychainStore struct{ account string }

func osStore(dir, account string) store { return keychainStore{account: account} }

func (keychainStore) name() string { return "keychain" }
func (keychainStore) source() byte { return srcKeychain }

// changeStamp is the login keychain file's stamp: adding, changing or
// deleting an item in it rewrites that file, so an unchanged stamp means the
// key that was there is still there, with no fork of `security` to ask.
// "" (no stamp: the one-minute lookup) when the file cannot be read.
func (keychainStore) changeStamp() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return fileStamp(filepath.Join(home, "Library", "Keychains", "login.keychain-db"))
}

// errSecItemNotFound, as `security` reports it in its exit status.
const secItemNotFound = 44

func (s keychainStore) get() ([]byte, error) {
	out, _, code, err := runTool(nil, "/usr/bin/security", "find-generic-password",
		"-s", keystoreService, "-a", s.account, "-w")
	if code == secItemNotFound {
		// 44 is also what a keychain outside this security session's
		// search list says. Believe "not there" only once a throwaway item
		// can be written and read back.
		if canaryOn && s.canary() {
			return nil, errNotFound
		}
		return nil, ErrLocked
	}
	if err != nil {
		return nil, ErrLocked
	}
	k, err := hex.DecodeString(strings.TrimSpace(string(out)))
	if err != nil || len(k) != keyLen {
		return nil, ErrLocked
	}
	return k, nil
}

// canary proves the login keychain is open to us: write a throwaway item,
// read it back.
func (s keychainStore) canary() bool {
	cmd := fmt.Sprintf("add-generic-password -U -s %s -a %s -w 01\n", keystoreCanary, s.account)
	if _, _, _, err := runTool([]byte(cmd), "/usr/bin/security", "-i"); err != nil {
		return false
	}
	out, _, _, err := runTool(nil, "/usr/bin/security", "find-generic-password",
		"-s", keystoreCanary, "-a", s.account, "-w")
	_, _, _, _ = runTool(nil, "/usr/bin/security", "delete-generic-password",
		"-s", keystoreCanary, "-a", s.account)
	return err == nil && strings.TrimSpace(string(out)) == "01"
}

// put adds the item, replacing one that exists. The secret goes in on stdin
// (`security -i`), never in an argv another process could read.
func (s keychainStore) put(k []byte) error { return s.add(k, true) }

// putNew adds the item only if there is none: errExists otherwise.
func (s keychainStore) putNew(k []byte) error { return s.add(k, false) }

func (s keychainStore) add(k []byte, replace bool) error {
	flag := ""
	if replace {
		flag = "-U "
	}
	cmd := fmt.Sprintf("add-generic-password %s-s %s -a %s -w %s\n",
		flag, keystoreService, s.account, hex.EncodeToString(k))
	_, stderr, _, err := runTool([]byte(cmd), "/usr/bin/security", "-i")
	if err != nil {
		return err
	}
	// `security -i` exits 0 even when a command in it failed.
	if strings.Contains(string(stderr), "already exists") {
		return errExists
	}
	if strings.Contains(string(stderr), "security:") || strings.Contains(string(stderr), "rror") {
		return fmt.Errorf("keychain: %s", strings.TrimSpace(string(stderr)))
	}
	return nil
}

// hasDesktopKeystore: a real login user here is expected to have an OS keystore.
const hasDesktopKeystore = true
