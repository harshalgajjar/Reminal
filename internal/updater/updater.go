// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

// Package updater implements the in-binary version check and self-update flow
// used by `reminal` and `reminal --connect`. On start we read a 24h cache at
// ~/.reminal/version-check.json; if a newer release exists we prompt the user
// to upgrade, and on approval we download the tarball and atomically swap the
// running binary.
package updater

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
	"reminal/internal/config"
)

const (
	repo     = "harshalgajjar/Reminal"
	cacheTTL = 24 * time.Hour
	// httpTimeoutBackground caps the on-start version check so a slow
	// network never blocks the agent banner for more than this. Cache hits
	// don't go through this; only the first launch / 24h refresh does.
	httpTimeoutBackground = 2 * time.Second
	// httpTimeoutInteractive applies to explicit `reminal upgrade` — the
	// user is at the keyboard waiting, so a longer ceiling is appropriate
	// (mobile networks regularly take 5-10s for the GitHub API to respond).
	httpTimeoutInteractive = 15 * time.Second
)

type cacheEntry struct {
	CheckedAt time.Time `json:"checked_at"`
	LatestTag string    `json:"latest_tag"`
	AssetURL  string    `json:"asset_url"`
	// SHA256 is the digest the channel published for AssetURL, "" when it
	// publishes none.
	SHA256 string `json:"sha256,omitempty"`
	// Channel is whose answer this is. An entry from another channel is no
	// answer at all for this one (see readCache).
	Channel string `json:"channel,omitempty"`
	// CriticalMin is the maintainer-set version below which an upgrade is FORCED
	// (a security/critical fix), fetched online from the relay's /version beacon
	// so a fix can be pushed out without users doing anything. Empty = nothing
	// forced. Cached with the rest so criticality is re-checked within cacheTTL.
	CriticalMin string `json:"critical_min,omitempty"`
}

// (release / asset structs removed in favour of fetchLatestTag — see
// the comment on that function for the rationale.)

// CheckAndPromptOnStart runs the full check + prompt + (optional) apply flow.
// It is safe to call at the very start of `reminal` or `reminal --connect`;
// it never returns a fatal error — network/cache/permission problems are
// silently swallowed so they can't break the user's primary action.
func CheckAndPromptOnStart(currentVersion string) {
	if justUpgraded() || !shouldCheck(currentVersion) {
		return
	}
	// Where the new version will be, read before the upgrade: on Windows the
	// running binary is moved aside, and this path is where the new one lands.
	self, _ := os.Executable()

	latestTag, build, critical, err := check(currentVersion, httpTimeoutBackground)
	if errors.Is(err, errNoAssetForPlatform) {
		return // nothing installable; stay quiet rather than nag about it
	}
	if err != nil || latestTag == "" {
		return
	}

	// Critical (e.g. security) update: the maintainer flagged it online for
	// this channel, so we don't wait for a Y/n — install it now, even
	// non-interactively. Users never have to run `--force`. The build still
	// comes from this channel's own releases and is checked like any other, so
	// a bad floor can at worst push everyone onto the channel's latest release.
	if critical {
		fmt.Fprintf(os.Stderr, "\n\x1b[1;31m⚠ Critical update %s — installing now (current v%s)\x1b[0m\n",
			latestTag, currentVersion)
		if err := apply(build); err != nil {
			fmt.Fprintf(os.Stderr, "Critical upgrade failed: %v — run `reminal upgrade` manually.\n", err)
			return
		}
		startNew(self, latestTag)
	}

	if !isInteractive() {
		fmt.Fprintf(os.Stderr, "\nA new version of reminal is available: %s (current: v%s)\n",
			latestTag, currentVersion)
		fmt.Fprintln(os.Stderr, "Run `reminal upgrade` to install.")
		return
	}

	if !promptYesDefault(fmt.Sprintf("New version %s available (current: v%s). Upgrade now? (Y/n) ",
		latestTag, currentVersion)) {
		return
	}

	if err := apply(build); err != nil {
		fmt.Fprintf(os.Stderr, "Upgrade failed: %v\n", err)
		return
	}
	startNew(self, latestTag)
}

// startNew goes on with the version just installed, in this terminal. If it
// can't be started, it says to start it, and exits: this binary is no longer
// the installed one.
func startNew(self, latestTag string) {
	fmt.Fprintf(os.Stderr, "Upgraded to %s. Starting it...\n", latestTag)
	if err := startUpgraded(self); err != nil {
		fmt.Fprintf(os.Stderr, "Couldn't start it (%v). Run reminal again to use the new version.\n", err)
	}
	os.Exit(0)
}

// Upgrade runs the explicit `reminal upgrade` subcommand: forces a fresh
// version check and applies the upgrade if one is available. Returns an
// error so the caller can set a nonzero exit code on failure.
// errNoAssetForPlatform means the newest release has no build for this
// GOOS/GOARCH — usually because it is still publishing, or because one
// platform's build failed while the others succeeded.
var errNoAssetForPlatform = errors.New("no build for this platform in the latest release")

// Upgrade performs an interactive upgrade. It reports whether the binary was
// actually replaced (false when already on the latest release) so the caller can
// skip post-upgrade work — like refreshing the background host — on a no-op.
func Upgrade(currentVersion string) (updated bool, err error) {
	if err := updatedByRefusal(); err != nil {
		return false, err
	}
	// Bypass the cache so explicit `reminal upgrade` always hits the network.
	clearCache()
	latestTag, build, _, err := check(currentVersion, httpTimeoutInteractive)
	if errors.Is(err, errNoAssetForPlatform) {
		fmt.Printf("A newer release exists, but it has no %s/%s build yet — it may still be\n"+
			"publishing, or that build failed. Staying on v%s; try again shortly.\n",
			runtime.GOOS, runtime.GOARCH, currentVersion)
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check for updates: %w", err)
	}
	if latestTag == "" {
		fmt.Printf("reminal is already up to date (v%s).\n", currentVersion)
		return false, nil
	}
	fmt.Printf("Upgrading from v%s to %s...\n", currentVersion, latestTag)
	if err := apply(build); err != nil {
		return false, err
	}
	fmt.Printf("Upgraded to %s. Restart reminal to use the new version.\n", latestTag)
	return true, nil
}

// UpgradeQuiet is Upgrade without the printing. The interactive one writes to
// stdout, which for an agent IS the shared shell's terminal — a viewer
// pressing a button in a panel must not spray progress into somebody's tmux.
// Same checks, same apply, results returned instead of printed.
func UpgradeQuiet(currentVersion string) (updated bool, err error) {
	if err := updatedByRefusal(); err != nil {
		return false, err
	}
	clearCache() // an explicit request always hits the network
	latestTag, build, _, err := check(currentVersion, httpTimeoutInteractive)
	if errors.Is(err, errNoAssetForPlatform) {
		return false, fmt.Errorf("the latest release has no %s/%s build yet — it may still be publishing", runtime.GOOS, runtime.GOARCH)
	}
	if err != nil {
		return false, fmt.Errorf("check for updates: %w", err)
	}
	if latestTag == "" {
		return false, nil // already current
	}
	if err := apply(build); err != nil {
		return false, err
	}
	return true, nil
}

// shouldCheck reports whether the version-check is meaningful for this build.
// Dev builds and unknown versions skip the check entirely.
func shouldCheck(currentVersion string) bool {
	if currentVersion == "" || currentVersion == "dev" || currentVersion == "0.0.0" {
		return false
	}
	// Updated by what installed it (UpdatedByEnv): there is nothing for it
	// to offer or apply.
	if UpdatedBy() != "" {
		return false
	}
	bin, err := os.Executable()
	if err != nil {
		return false
	}
	// Homebrew is no longer a supported install path, but installs made while
	// it was still live are out there. Replacing a file inside the Cellar is
	// something brew would undo anyway, so leave those alone rather than
	// prompting for an upgrade that cannot stick; `install.sh` tells anyone in
	// that position how to move across.
	if real, err := filepath.EvalSymlinks(bin); err == nil && strings.Contains(real, "/Cellar/") {
		return false
	}
	return true
}

// check returns the latest release tag of this binary's channel and its
// build for this OS/arch, or ("", Build{}, false, nil) if the running version
// is already current. The result is cached per channel for cacheTTL. The
// timeout caps how long the network fetch can take — short for background
// on-start checks, long for explicit `reminal upgrade`.
func check(currentVersion string, timeout time.Duration) (latestTag string, build Build, critical bool, err error) {
	if entry, ok := readCache(); ok && time.Since(entry.CheckedAt) < cacheTTL {
		// Only ever a newer build: a forced-upgrade floor says how soon, never
		// what — a latest no newer than this one is not installed over it.
		if newer(currentVersion, entry.LatestTag) {
			critical = entry.CriticalMin != "" && newer(currentVersion, entry.CriticalMin)
			return entry.LatestTag, Build{URL: entry.AssetURL, SHA256: entry.SHA256}, critical, nil
		}
		return "", Build{}, false, nil
	}

	// The same release feed the Host panel reads, so the startup prompt and
	// the panel's offer are one answer. Fetching it records the newest as this
	// machine's cached latest (see recordLatest), which is what we read back.
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// The upgrade offer reads the "latest release" redirect — no api.github.com,
	// so it never trips the 60/hour rate limit and keeps working on a busy day.
	// If the redirect is unreachable, fall back to reminal's own notes feed,
	// which is also rate-limit-free.
	tag, err := channel.Latest(ctx)
	if err != nil || tag == "" {
		rs, ferr := releaseFeed(ctx)
		if ferr != nil {
			return "", Build{}, false, err
		}
		if len(rs) == 0 {
			return "", Build{}, false, nil
		}
		tag = "v" + rs[0].Version
	}
	// Records the newest as this machine's cached latest (what Available and the
	// startup prompt read), with the build and the forced-upgrade floor along.
	recordLatest(ctx, tag)
	entry, _ := readCache()
	// As above: newer, or nothing — a floor above this build with no newer
	// latest to meet it is not a reason to install one that is older.
	if !newer(currentVersion, entry.LatestTag) {
		return "", Build{}, false, nil
	}
	critical = entry.CriticalMin != "" && newer(currentVersion, entry.CriticalMin)
	if entry.AssetURL == "" {
		return "", Build{}, false, errNoAssetForPlatform
	}
	return entry.LatestTag, Build{URL: entry.AssetURL, SHA256: entry.SHA256}, critical, nil
}

// fetchCriticalMin reads the relay's /version beacon and returns its
// critical_min ("" on any error or if unset). This is the ONLINE, maintainer-
// controlled switch that forces an upgrade — set it to the version below which
// clients must upgrade (e.g. after shipping a security fix). Best-effort: never
// fails the caller, so a beacon outage can't block or force anything.
func fetchCriticalMin(timeout time.Duration) string {
	base := strings.TrimRight(config.WebURL(), "/")
	if base == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/version", nil)
	if err != nil {
		return ""
	}
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var body struct {
		CriticalMin string `json:"critical_min"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body) != nil {
		return ""
	}
	return strings.TrimSpace(body.CriticalMin)
}

// latestReleaseURL is the /releases/latest web route whose 302 names the newest
// tag. A var so tests can point it at a local redirect server.
var latestReleaseURL = "https://github.com/" + repo + "/releases/latest"

// fetchLatestTag returns the latest release tag (e.g. "v0.8.3") by
// reading the Location header on a request to the public release URL
// — github.com/<repo>/releases/latest redirects to /releases/tag/<tag>.
// This deliberately avoids api.github.com, which rate-limits
// unauthenticated requests at 60/hour per IP and was tripping users
// during the day with a "403 Forbidden" instead of a clean upgrade.
// The web route has separate, much higher anonymous limits and
// returns the redirect regardless.
func fetchLatestTag(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestReleaseURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "reminal")
	// Read the redirect, don't follow it — the Location is all we need.
	cl := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := cl.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	loc := resp.Header.Get("Location") // .../releases/tag/<tag>
	if i := strings.LastIndex(loc, "/tag/"); i >= 0 {
		if tag := strings.TrimSpace(loc[i+len("/tag/"):]); tag != "" {
			return tag, nil
		}
	}
	return "", nil // no redirect = nothing to offer, not an error
}

// assetURLFor builds the direct binary-download URL for the given
// tag + platform. Pattern matches the release-workflow's archive
// naming (reminal_<ver>_<os>_<arch>.tar.gz). No API call needed —
// github resolves /releases/download/<tag>/<file> to the CDN-backed
// asset URL on its own.
func assetURLFor(tag, goos, goarch string) string {
	ver := strings.TrimPrefix(tag, "v")
	return fmt.Sprintf("https://github.com/%s/releases/download/%s/reminal_%s_%s_%s.tar.gz",
		repo, tag, ver, goos, goarch)
}

// apply downloads a build of this binary's channel, checks it, and swaps it in
// for the running one. Nothing is replaced until the whole build is on disk,
// matches the digest its channel published, and — run once — says it follows
// this same channel.
func apply(b Build) error { return applyWith(b, sameChannel) }

// applyWith is apply, with the say over the new build given to accept: asked,
// with the path of the new reminal, before anything is replaced.
func applyWith(b Build, accept func(bin string) error) error {
	bin, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate self: %w", err)
	}
	// Resolve symlinks so we replace the real file, not the link.
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		bin = real
	}

	f, err := fetchBuild(b)
	if err != nil {
		return err
	}
	defer discardBuild(f)
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	// macOS ships a signed reminal.app. Swap the WHOLE bundle so its code
	// signature — and thus the user's Screen Recording grant, which is anchored to
	// the bundle's Designated Requirement — stays intact. (Replacing just the
	// inner binary would break the seal.)
	if root := bundleRoot(bin); root != "" {
		return applyBundleChecked(tr, root, accept)
	}

	// State-based (NOT version-based) migration: a loose macOS binary — a pre-bundle
	// `curl … install.sh` install — upgrading to a modern darwin release, which is a
	// signed reminal.app. Install the bundle and repoint this CLI at it. Extracting
	// the inner binary loose (the fallthrough below) would strip the code identity the
	// daemon's Screen Recording / Accessibility grants are anchored to, silently
	// disabling the always-on capture daemon. Keyed on "am I a bare binary?", so it
	// self-repairs on any bare→bundle transition regardless of the version numbers.
	if runtime.GOOS == "darwin" {
		return migrateBareToBundleChecked(tr, bin, accept)
	}

	return installLoose(tr, bin, accept)
}

// installLoose installs a loose build — the reminal binary and its helpers —
// over bin, asking accept about the new reminal before anything is moved.
func installLoose(tr *tar.Reader, bin string, accept func(bin string) error) error {
	// The (linux, windows, or legacy darwin) archives carry the reminal binary
	// and, beside it, the native window-capture and overlay helpers. Every file
	// is written out first; only once the new reminal has said which channel it
	// follows is anything put in place, so a refused build leaves the install
	// exactly as it was. The helpers are best-effort sidecars: failing to place
	// one doesn't fail the upgrade (the window mirror falls back to
	// screencapture).
	dir := filepath.Dir(bin)
	var staged []stagedFile
	defer func() {
		for _, sf := range staged {
			_ = os.Remove(sf.tmp)
		}
	}()
	mainTmp := ""
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("tar: %w", err)
		}
		switch filepath.Base(hdr.Name) {
		case "reminal", "reminal.exe":
			tmp, err := stageFile(tr, dir, runtime.GOOS == "windows")
			if err != nil {
				return err
			}
			staged = append(staged, stagedFile{tmp: tmp, dest: bin, main: true})
			mainTmp = tmp
		case "reminal-capture", "reminal-overlay":
			if tmp, err := stageFile(tr, dir, false); err == nil {
				staged = append(staged, stagedFile{tmp: tmp, dest: filepath.Join(dir, filepath.Base(hdr.Name))})
			}
		}
	}
	if mainTmp == "" {
		return errors.New("reminal binary not found in archive")
	}
	if accept != nil {
		if err := accept(mainTmp); err != nil {
			return err
		}
	}
	for _, sf := range staged {
		err := commitFile(sf.tmp, sf.dest, dir)
		if err != nil && sf.main {
			return err
		}
	}
	return nil
}

// stagedFile is one file of a build, written out beside where it goes and
// waiting for the build to be accepted.
type stagedFile struct {
	tmp, dest string
	main      bool
}

// bundleHealAllowed reports whether EnsureBundleInstalled may put this
// build's bundle in place of a loose binary: never for a dev or manual
// build, and never for one updated by what installed it (UpdatedByEnv),
// whose loose binary is that installer's to keep — the heal replaces it with
// a link into reminal.app and removes the helpers beside it.
func bundleHealAllowed(currentVersion string) bool {
	if currentVersion == "" || currentVersion == "dev" || currentVersion == "0.0.0" {
		return false
	}
	return UpdatedBy() == ""
}

// EnsureBundleInstalled is the darwin self-heal for `reminal upgrade` run from an
// OLDER version. That old updater, not knowing about the .app, extracts a new
// release's inner binary LOOSE — stripping the sh.reminal code identity the daemon's
// TCC grants are anchored to (no bundle ⇒ no always-on capture daemon). On the next
// run this detects "I'm a loose release binary that should be a bundle," downloads
// THIS EXACT version's signed .app (by version, NOT "latest", so prereleases heal
// too), migrates to it, and returns the bundle's CLI path so the caller can re-exec
// from it. Correctness-based (keyed on install shape, not version numbers) and
// one-shot: once bundled, bundleRoot != "" and it no-ops. Best-effort — any failure
// leaves the loose binary working (degraded) and it retries next run. Returns
// ("", false) when there's nothing to do or on any error.
func EnsureBundleInstalled(currentVersion string) (bundleCLI string, healed bool) {
	if runtime.GOOS != "darwin" || !bundleHealAllowed(currentVersion) {
		return "", false
	}
	bin, err := os.Executable()
	if err != nil {
		return "", false
	}
	if real, rerr := filepath.EvalSymlinks(bin); rerr == nil {
		bin = real
	}
	if bundleRoot(bin) != "" {
		return "", false // already a bundle — the common, cheap path
	}
	// Loose darwin release binary → re-materialize the bundle from this exact
	// version's build, from this binary's own channel.
	ctx, cancel := context.WithTimeout(context.Background(), httpTimeoutInteractive)
	b, err := channel.Build(ctx, "v"+strings.TrimPrefix(currentVersion, "v"), runtime.GOOS, runtime.GOARCH)
	cancel()
	if err != nil {
		return "", false
	}
	f, err := fetchBuild(b)
	if err != nil {
		return "", false
	}
	defer discardBuild(f)
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", false
	}
	defer gz.Close()
	if err := migrateBareToBundleChecked(tar.NewReader(gz), bin, sameChannel); err != nil {
		return "", false
	}
	return filepath.Join(appDir(), "reminal.app", "Contents", "MacOS", "reminal"), true
}

// bundleRoot returns the path to the enclosing reminal.app if bin lives inside a
// macOS bundle (…/reminal.app/Contents/MacOS/reminal), else "". Used to decide
// whether a self-update should swap a whole .app or a loose binary.
func bundleRoot(bin string) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	macos := filepath.Dir(bin)      // …/Contents/MacOS
	contents := filepath.Dir(macos) // …/Contents
	app := filepath.Dir(contents)   // …/reminal.app
	if filepath.Base(macos) == "MacOS" && filepath.Base(contents) == "Contents" &&
		strings.HasSuffix(app, ".app") {
		return app
	}
	return ""
}

// applyBundle installs a new reminal.app from the tar stream: extract it to a
// staging dir beside the current bundle, then swap directories. The running
// process keeps its old binary inode until it hot-restarts from the same bundle
// path, so this is safe to do live. Rolls back the swap on failure.
func applyBundle(tr *tar.Reader, appRoot string) error {
	return applyBundleChecked(tr, appRoot, nil)
}

// applyBundleChecked is applyBundle with a say over the staged bundle: accept,
// given the path of the new bundle's reminal, is asked before the swap, and a
// refusal leaves the installed bundle untouched. nil accepts anything.
func applyBundleChecked(tr *tar.Reader, appRoot string, accept func(bin string) error) error {
	parent := filepath.Dir(appRoot)
	staging, err := os.MkdirTemp(parent, ".reminal-app.new-*")
	if err != nil {
		return fmt.Errorf("staging dir: %w", err)
	}
	defer os.RemoveAll(staging)

	const root = "reminal.app"
	// Where staging is on disk, its links followed (a temp folder may be
	// under one, /var on macOS): what each entry is checked against.
	realStaging, err := filepath.EvalSymlinks(staging)
	if err != nil {
		return fmt.Errorf("staging dir: %w", err)
	}
	within := func(p string) bool {
		return p == realStaging || strings.HasPrefix(p, realStaging+string(filepath.Separator))
	}
	// realDir is where an entry's folder is on disk, the links written so
	// far followed: an entry is put only where that is inside staging —
	// links that each stay inside, read one at a time, can lead out when
	// one is followed through another.
	realDir := func(target string) (string, bool) {
		dir := filepath.Dir(target)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", false
		}
		real, err := filepath.EvalSymlinks(dir)
		if err != nil || !within(real) {
			return "", false
		}
		return real, true
	}
	seen := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("tar: %w", err)
		}
		name := strings.TrimPrefix(filepath.Clean(hdr.Name), "./")
		if name != root && !strings.HasPrefix(name, root+string(filepath.Separator)) {
			continue // ignore anything outside the bundle
		}
		seen = true
		target := filepath.Join(staging, name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			dir, ok := realDir(target)
			if !ok {
				continue // its folder leads out of staging — drop it
			}
			if err := os.MkdirAll(filepath.Join(dir, filepath.Base(target)), 0o755); err != nil {
				return err
			}
		case tar.TypeSymlink:
			// Reject symlinks that escape the staging tree. An absolute or
			// ..-climbing Linkname, followed by a regular-file entry written
			// UNDER that link, would make os.OpenFile follow the link and write
			// through it to an arbitrary path (symlink-based tar slip). Legit
			// macOS .app bundles only carry relative, in-bundle symlinks, so this
			// never rejects a genuine release.
			// The link's target as read from where it is put on disk, not
			// from its name in the archive (whose folders may be links).
			dir, ok := realDir(target)
			if !ok || filepath.IsAbs(hdr.Linkname) {
				continue // its folder, or the link, points outside staging — drop it
			}
			if !within(filepath.Clean(filepath.Join(dir, hdr.Linkname))) {
				continue // link points outside staging — drop it
			}
			at := filepath.Join(dir, filepath.Base(target))
			_ = os.Remove(at)
			if err := os.Symlink(hdr.Linkname, at); err != nil {
				return err
			}
		case tar.TypeReg:
			dir, ok := realDir(target)
			if !ok {
				continue // its folder leads out of staging — drop it
			}
			at := filepath.Join(dir, filepath.Base(target))
			// Never through a link already there: a file is written as a file.
			if fi, err := os.Lstat(at); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				continue
			}
			f, err := os.OpenFile(at, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode&0o777))
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil { //nolint:gosec // release asset, sized by CDN
				_ = f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		}
	}
	if !seen {
		return errors.New("reminal.app not found in archive")
	}
	newApp := filepath.Join(staging, root)
	if accept != nil {
		if err := accept(filepath.Join(newApp, "Contents", "MacOS", "reminal")); err != nil {
			return err
		}
	}

	// Swap: move the old bundle aside (if one exists — a bare→bundle migration
	// installs fresh into ~/Applications with nothing to replace), move the new one
	// in, drop the old. The window between renames is tiny; roll back if the second
	// rename fails.
	backup := appRoot + ".old"
	_ = os.RemoveAll(backup)
	hadOld := false
	if _, statErr := os.Stat(appRoot); statErr == nil {
		if err := os.Rename(appRoot, backup); err != nil {
			return fmt.Errorf("move old bundle: %w", err)
		}
		hadOld = true
	}
	if err := os.Rename(newApp, appRoot); err != nil {
		if hadOld {
			_ = os.Rename(backup, appRoot) // roll back
		}
		return fmt.Errorf("install new bundle: %w", err)
	}
	if hadOld {
		_ = os.RemoveAll(backup)
	}
	// Registered with LaunchServices now, before anything is started from it:
	// the background service is started from this bundle as soon as this
	// returns, and a process started from a bundle LaunchServices does not
	// know yet is taken by macOS for a bare executable, its screen recording
	// asked for (and refused) as a second "reminal" with no icon while the
	// app's own grant goes unused.
	registerBundle(appRoot)
	return nil
}

// migrateBareToBundle upgrades a loose macOS binary install to the signed
// reminal.app: installs the .app under ~/Applications (honoring REMINAL_APP_DIR,
// matching install.sh), repoints the on-PATH CLI at the bundle's binary via a
// symlink, drops the now-stale loose capture helper, and registers the app with
// LaunchServices. The daemon is (re)installed separately by the caller's idempotent
// correctness check. Idempotent: safe to run on any version→bundle transition.
func migrateBareToBundle(tr *tar.Reader, bareBin string) error {
	return migrateBareToBundleChecked(tr, bareBin, nil)
}

// migrateBareToBundleChecked is migrateBareToBundle with the staged bundle
// checked before anything is moved (see applyBundleChecked).
func migrateBareToBundleChecked(tr *tar.Reader, bareBin string, accept func(bin string) error) error {
	appRoot := filepath.Join(appDir(), "reminal.app")
	if err := os.MkdirAll(filepath.Dir(appRoot), 0o755); err != nil {
		return fmt.Errorf("create app dir: %w", err)
	}
	if err := applyBundleChecked(tr, appRoot, accept); err != nil {
		if strings.Contains(err.Error(), "not found in archive") {
			return fmt.Errorf("%w — reinstall: %s", err, channel.Reinstall)
		}
		return err
	}
	// Repoint the PATH entry (…/.local/bin/reminal) at the bundle so `reminal` keeps
	// resolving after the migration, and the daemon (which EvalSymlinks's it) runs
	// the sh.reminal bundle identity.
	inner := filepath.Join(appRoot, "Contents", "MacOS", "reminal")
	_ = os.Remove(bareBin)
	if err := os.Symlink(inner, bareBin); err != nil {
		return fmt.Errorf("symlink CLI at %s: %w", bareBin, err)
	}
	// The bundle carries its own ScreenCaptureKit helper; remove the loose sidecar
	// from the old bare install so it can't shadow the bundle's copy.
	_ = os.Remove(filepath.Join(filepath.Dir(bareBin), "reminal-capture"))
	_ = os.Remove(filepath.Join(filepath.Dir(bareBin), "reminal-overlay"))
	// The bundle was registered with LaunchServices as it went in
	// (applyBundleChecked). Strip quarantine.
	_ = exec.Command("/usr/bin/xattr", "-dr", "com.apple.quarantine", appRoot).Run()
	fmt.Fprintln(os.Stderr,
		"Installed reminal.app. Run `reminal permissions` once to grant screen recording, accessibility, and automation.")
	return nil
}

// appDir is where reminal.app is installed — REMINAL_APP_DIR or ~/Applications
// (matching install.sh).
func appDir() string {
	if d := strings.TrimSpace(os.Getenv("REMINAL_APP_DIR")); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "Applications"
	}
	return filepath.Join(home, "Applications")
}

// lsregister registers the bundle with LaunchServices so Finder/Settings show its
// icon and identity. Best-effort.
var registerBundle = lsregister

func lsregister(app string) {
	const lsr = "/System/Library/Frameworks/CoreServices.framework/Frameworks/" +
		"LaunchServices.framework/Support/lsregister"
	if _, err := os.Stat(lsr); err == nil {
		_ = exec.Command(lsr, "-f", app).Run()
	}
}

// installFileAtomic writes r to dest by streaming into a sibling temp file on
// the same filesystem and renaming it over dest — atomic, and safe to do to a
// currently-running binary (the kernel keeps the old inode alive for running
// processes). dir must be dest's directory so the rename stays on one FS.
func installFileAtomic(dest string, r io.Reader, dir string) error {
	tmpName, err := stageFile(r, dir, false)
	if err != nil {
		return err
	}
	defer func() {
		if _, err := os.Stat(tmpName); err == nil {
			_ = os.Remove(tmpName)
		}
	}()
	return commitFile(tmpName, dest, dir)
}

// stageFile writes r to a new executable file in dir — the destination's
// directory, so the later rename stays on one filesystem — and returns its
// path. runnable gives it the name Windows needs to execute it, for a build
// that is asked a question before it is installed.
func stageFile(r io.Reader, dir string, runnable bool) (string, error) {
	pattern := ".reminal.new-*"
	if runnable && runtime.GOOS == "windows" {
		pattern += ".exe"
	}
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, r); err != nil { //nolint:gosec // a release build
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	return tmpName, nil
}

// commitFile renames a staged file over dest.
func commitFile(tmpName, dest, dir string) error {
	if err := os.Rename(tmpName, dest); err != nil {
		// Windows can't replace a RUNNING executable in place — but it can
		// RENAME one. Shuffle the live file aside and slot the new one in.
		if runtime.GOOS == "windows" {
			old, nerr := displacedPath(dir)
			if nerr != nil {
				return fmt.Errorf("install into %s: %w", dir, nerr)
			}
			if rerr := os.Rename(dest, old); rerr != nil {
				return fmt.Errorf("install into %s: could not move the running binary aside: %w", dir, rerr)
			}
			if err2 := os.Rename(tmpName, dest); err2 != nil {
				_ = os.Rename(old, dest) // put the original back; never leave the install headless
				return fmt.Errorf("install into %s: %w", dir, err2)
			}
			// Now that the new binary is in place, retire what earlier
			// upgrades left behind. Anything still running stays until next
			// time — that is the whole reason these names are unique.
			sweepDisplaced(dir)
			return nil
		}
		return fmt.Errorf("install (need write access to %s): %w", dir, err)
	}
	return nil
}

// displacedPrefix names a binary an upgrade has shuffled aside on Windows.
//
// The name must be UNIQUE per upgrade. A displaced binary is very often still
// executing — the always-on daemon, a live session's agent, and every pty
// holder keep running from the file they were launched as, and Windows will
// neither delete nor overwrite a file with a mapped image section. A single
// fixed ".old" name therefore worked exactly once per machine: the second
// upgrade found the previous one still locked, could not move the live binary
// onto it, and failed with "Access is denied" — leaving the user stranded on
// whatever version they had, with an error that blamed directory permissions.
const displacedPrefix = ".reminal.old-"

// displacedPath returns an unused name in dir to move the running binary to.
func displacedPath(dir string) (string, error) {
	stamp := time.Now().UnixNano()
	for i := 0; i < 100; i++ {
		p := filepath.Join(dir, fmt.Sprintf("%s%d-%d", displacedPrefix, stamp, i))
		if _, err := os.Stat(p); os.IsNotExist(err) {
			return p, nil
		}
	}
	return "", fmt.Errorf("no free name for the displaced binary in %s", dir)
}

// sweepDisplaced deletes the binaries earlier upgrades moved aside, plus the
// fixed-name leftover from before these names were unique. Best-effort by
// design: one that is still running refuses to be deleted, and gets another
// chance on the next upgrade.
func sweepDisplaced(dir string) {
	matches, _ := filepath.Glob(filepath.Join(dir, displacedPrefix+"*"))
	matches = append(matches, filepath.Join(dir, "reminal.exe.old"))
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

// newer returns true if latest > current. Versions are dotted ints with an
// optional leading "v"; non-numeric suffixes (-rc1 etc.) are ignored on the
// part that contains them.
// Newer reports whether candidate is a strictly newer reminal release than
// current. Exported wrapper around the internal comparator so other packages can
// compare two version strings (with or without a leading "v", with or without a
// pre-release suffix) without re-implementing the parse.
func Newer(current, candidate string) bool { return newer(current, candidate) }

func newer(current, latestTag string) bool {
	cur := parseVer(current)
	lat := parseVer(latestTag)
	for i := 0; i < 3; i++ {
		if lat[i] > cur[i] {
			return true
		}
		if lat[i] < cur[i] {
			return false
		}
	}
	return false
}

func parseVer(v string) [3]int {
	v = strings.TrimPrefix(v, "v")
	parts := strings.Split(v, ".")
	var out [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		// Drop anything after a `-` so "1.2.0-rc1" parses as 1.2.0.
		p := strings.SplitN(parts[i], "-", 2)[0]
		n, _ := strconv.Atoi(strings.TrimSpace(p))
		out[i] = n
	}
	return out
}

func cachePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".reminal", channel.CacheFile), nil
}

func readCache() (cacheEntry, bool) {
	path, err := cachePath()
	if err != nil {
		return cacheEntry{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cacheEntry{}, false
	}
	var e cacheEntry
	if err := json.Unmarshal(data, &e); err != nil {
		return cacheEntry{}, false
	}
	// Another channel's answer — a newer version that is not this channel's
	// to install — is treated as no answer. Entries written before channels
	// were recorded can only be the public releases'.
	if e.Channel != channel.Name && !(e.Channel == "" && channel.Name == mainChannel().Name) {
		return cacheEntry{}, false
	}
	return e, true
}

func writeCache(e cacheEntry) {
	e.Channel = channel.Name
	path, err := cachePath()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	data, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(path, data, 0o644)
}

func clearCache() {
	if path, err := cachePath(); err == nil {
		_ = os.Remove(path)
	}
}

func isInteractive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
}

// promptYesDefault prints msg and reads one line from stdin. Returns true for
// y/yes/empty (default), false for n/no.
func promptYesDefault(msg string) bool {
	fmt.Fprint(os.Stderr, msg)
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil {
		return false
	}
	resp := strings.ToLower(strings.TrimSpace(line))
	return resp == "" || resp == "y" || resp == "yes"
}
