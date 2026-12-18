// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package piext

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// installRecord is bin.json: the reminal the extension calls (the only field
// the extension reads), and the sha256 of each file the install wrote.
type installRecord struct {
	Bin   string            `json:"bin"`
	Files map[string]string `json:"files,omitempty"`
}

// fileSum is a file's sha256, as installRecord keeps it.
func fileSum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RefreshResult is what Refresh found, and did.
type RefreshResult int

const (
	// NotInstalled: no extension of reminal's here. Nothing is installed.
	NotInstalled RefreshResult = iota
	// OtherReminal: set up for another reminal (bin.json names another
	// path). That reminal's to keep up to date.
	OtherReminal
	// Current: already the extension this binary carries.
	Current
	// Edited: its files are not a version any reminal shipped: the person's
	// own change, left as it is.
	Edited
	// Refreshed: an older copy, written over with this binary's.
	Refreshed
)

// Refresh brings the installed extension up to the one this binary carries,
// in place, when it is a copy a reminal wrote for exe and nobody changed
// since. Never installs one that is not there, and never writes over a copy
// set up for another reminal or one whose files are not a version reminal
// shipped. For Edited, digest is a digest of what is there, so the caller can
// say it once for each such copy.
func Refresh(home, exe string) (result RefreshResult, digest string, err error) {
	dir := Dir(home)
	if !isOurs(dir) {
		return NotInstalled, "", nil
	}
	rec, ok := readRecord(dir)
	if !ok || rec.Bin != exe {
		return OtherReminal, "", nil
	}
	if UpToDate(home) {
		return Current, "", nil
	}
	known, digest := shippedCopy(dir, rec)
	if !known {
		return Edited, digest, nil
	}
	if err := Install(home, exe); err != nil {
		return NotInstalled, "", err
	}
	return Refreshed, "", nil
}

// isOurs is whether dir is a directory (not a link to one: a person's own
// checkout, say) holding reminal's manifest.
func isOurs(dir string) bool {
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return false
	}
	raw, err := readSmall(filepath.Join(dir, "package.json"))
	if err != nil {
		return false
	}
	var manifest struct{ Name string }
	return json.Unmarshal(raw, &manifest) == nil && manifest.Name == marker
}

// readRecord reads dir's bin.json.
func readRecord(dir string) (installRecord, bool) {
	var rec installRecord
	raw, err := readSmall(filepath.Join(dir, "bin.json"))
	if err != nil || json.Unmarshal(raw, &rec) != nil || rec.Bin == "" {
		return installRecord{}, false
	}
	return rec, true
}

// readSmall reads a regular file (never through a link) of at most 4 MB:
// none of the extension's is near that.
func readSmall(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New(path + " is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 4<<20))
}

// maxFiles caps how many files a copy is read for: a copy with more than any
// reminal shipped is not one.
const maxFiles = 32

// shippedCopy says whether every file in dir is as a reminal shipped it: as
// the install that wrote it recorded (rec.Files, every one of them there),
// or, for an install from before it recorded them, as a version reminal ever
// shipped (shippedBefore). bin.json, which the install writes for its own
// reminal, is not compared. digest is a digest of every file there.
func shippedCopy(dir string, rec installRecord) (known bool, digest string) {
	h := sha256.New()
	known, seen := true, 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			h.Write([]byte(rel + "/\n"))
			return nil
		}
		if rel == "bin.json" {
			return nil
		}
		if seen++; seen > maxFiles {
			return errors.New("too many files")
		}
		body, err := readSmall(p)
		if err != nil {
			return err
		}
		sum := fileSum(body)
		h.Write([]byte(rel + " " + sum + "\n"))
		if rec.Files != nil {
			known = known && rec.Files[rel] == sum
		} else {
			known = known && shippedBefore[rel+" "+sum]
		}
		return nil
	})
	if err != nil || (rec.Files != nil && seen != len(rec.Files)) {
		known = false
	}
	return known, hex.EncodeToString(h.Sum(nil)[:16])
}

// shippedBefore is every file of the extension as a reminal shipped it before
// installs recorded what they wrote ("<path> <sha256>", from the history of
// extension/ and of the embed list in piext.go). Those installs are told
// from a person's edit by it. Not to be added to: an install from now on
// records its own files in bin.json.
var shippedBefore = map[string]bool{
	"inbox.ts 17d1c8372b4204e5b01e2c90abcbc597eecd081f09ff070ffe6f84af31424e74":     true,
	"inbox.ts e29ead4552f436c36e86d3d767322490eb48eb8741b99def7ee014945b75dbed":     true,
	"inbox.ts edd9785c8f0009afd352cb54877bf7b58636fb6a82f100ac7a00d36671e5eb99":     true,
	"index.ts 0056e51fd01121a141de4d604aae5384b12f020722ec2a1828f78b7c4090a236":     true,
	"index.ts 02bf836c2bf8780d0a0974fd5218fe3adc6f90e48e24495287f048c373d3fe4a":     true,
	"index.ts 20b2b6c70a457b70496d331ffba84209e73fa1d4434bebdfe23728c08c944788":     true,
	"index.ts 315f43315e22838e6e6e9402e90aa17a10053fd36caa157a1ee148c867b78059":     true,
	"index.ts 49b153b31d1cc77f87012d8faeefa2360e7ee7400456d45204e8e46d9f9d1a97":     true,
	"index.ts 4dfed41f6c7a38439f996271bb1320b4bcd16427033f937f9eefb83f2308d153":     true,
	"index.ts 5d76968fe7ad869ef5739f9e8b476c5abf9fadaa96cf0a285e654f684674a782":     true,
	"index.ts 7b15f04923b33d4bad025ab3f8972b12eb7306233878c0b6f5296c8cf6dd953c":     true,
	"index.ts a3b298cc57e9a841e96413539955777d3348d323db1d42c2e6d5ae560812e7b2":     true,
	"index.ts a6e0b4df510f2c9111399af11ac6b5cb8daadf1b74d51e395af10088d69c2fc9":     true,
	"index.ts b650cfbd84277ff7c45d3f4a591a662dbc93c2d66451be6b0b55e8a85bf096bf":     true,
	"index.ts c963e144b09a91bcb30bf3ab9041ef812854f68bf3f0c326536cbcc37b3b0b86":     true,
	"index.ts e48350fbac86637a79d94a003ed5cc699994f56753cc77357e865d1e83229912":     true,
	"index.ts ea2178e9e84fd12917faf9f597d01fbccfced63747eeee3acb851bba89fca688":     true,
	"index.ts eccddf23795ebbbb9ac28eebcb0b6dbcdaa97b70f8afeb5d2088b905fd034c50":     true,
	"index.ts f6984071c224ea723cdd6f205818bd7d2d92c28900341d6048312594c61a0038":     true,
	"mcp.ts 29548a33cbc75082625148c95529f1fe072dbd1d73f928c6a60725b4713cccac":       true,
	"mcp.ts 67e4257f95035640625b43da15ee0f281717279231b54eee8d8585977a987af2":       true,
	"mcp.ts b6163fae7e991a53b7b4804764a997b5c22113a65a7eb8732a7cf99448fe1b18":       true,
	"package.json 25a47b865492cbd845ce07e8d2ecd8a5484883c5ef523144e96d6e5a6546c45c": true,
	"package.json a57f3302a8caea67a0dc8e5234dcdfcb82171ba5440df504f1fec6b59d6b4a5f": true,
	"package.json b29eb0f3f36d4795c6e7748b82a3cf20b94ed122bf705027329d501429cd6f5e": true,
	"src/index.ts 7b7361ea9ea2eb12e1ee49c047c941c3db66a5fac3ed7b7e43768e9547163986": true,
	"src/mcp.ts 29548a33cbc75082625148c95529f1fe072dbd1d73f928c6a60725b4713cccac":   true,
}
