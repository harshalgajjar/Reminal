// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Config is what install writes and the service reads, in the helper's state
// folder (writable by SYSTEM and Administrators only). It is the root of
// trust: the owner devices here are the only keys whose acts are taken.
type Config struct {
	Version int      `json:"version"`
	Owners  []string `json:"owners"` // owner device ids (IDPrefix...), pinned at install
	Relay   string   `json:"relay"`  // the relay's ws(s) URL, as REMINAL_RELAY is written
	// Labels are the pinned devices' names (id -> label), given at install:
	// what the banner and notices call a device. Display only; a device
	// without one is called by its fingerprint.
	Labels map[string]string `json:"labels,omitempty"`
	// SAS: install set SoftwareSASGeneration so this service may send
	// Ctrl+Alt+Del. SASBefore is the value it found (nil: there was none),
	// put back at uninstall.
	SAS       bool    `json:"sas,omitempty"`
	SASBefore *uint32 `json:"sas_before,omitempty"`
	// Origin is the page owners use, and RPID the site its passkeys are
	// made for: an assertion from anywhere else is refused.
	Origin string `json:"origin"`
	RPID   string `json:"rp_id"`
}

// SiteFor is the page and rp id that go with a relay: the same host, over
// https (http for a relay on this computer, as a test rig uses).
func SiteFor(relay string) (origin, rpID string, err error) {
	u, err := url.Parse(relay)
	if err != nil || u.Host == "" {
		return "", "", fmt.Errorf("relay %q is not a URL", relay)
	}
	scheme := "https"
	if u.Scheme == "ws" {
		scheme = "http"
	}
	return scheme + "://" + u.Host, u.Hostname(), nil
}

// checkSite: the origin is a page's (https, or http on this computer), and
// the rp id is its host or a domain above it, as WebAuthn requires.
func checkSite(origin, rpID string) error {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.Path != "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"))) {
		return fmt.Errorf("origin %q is not an https page", origin)
	}
	h := u.Hostname()
	if rpID == "" || (h != rpID && !strings.HasSuffix(h, "."+rpID)) {
		return fmt.Errorf("rp id %q is not %s or a domain above it", rpID, h)
	}
	return nil
}

// ConfigVersion is the only config version this build reads.
const ConfigVersion = 1

// Check says what is wrong with a config, if anything.
func (c Config) Check() error {
	if c.Version != ConfigVersion {
		return fmt.Errorf("config version %d, this helper reads %d", c.Version, ConfigVersion)
	}
	if len(c.Owners) == 0 {
		return errors.New("no owner devices pinned")
	}
	for _, o := range c.Owners {
		if _, err := ParseID(o); err != nil {
			return fmt.Errorf("owner %q: %v", o, err)
		}
	}
	u, err := url.Parse(c.Relay)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
		return fmt.Errorf("relay %q is not a ws:// or wss:// URL", c.Relay)
	}
	return checkSite(c.Origin, c.RPID)
}

// Site is the config's passkey site.
func (c Config) Site() RP { return RP{ID: c.RPID, Origin: c.Origin} }

// OwnerKeys are the pinned owner devices' keys (Check has passed).
func (c Config) OwnerKeys() []ed25519.PublicKey {
	var out []ed25519.PublicKey
	for _, o := range c.Owners {
		if k, err := ParseID(o); err == nil {
			out = append(out, k)
		}
	}
	return out
}

// LoadConfig reads and checks a config.
func LoadConfig(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return ParseConfig(b)
}

// DeviceLabels are the pinned devices' labels by fingerprint (what an act
// taken names its signer by), for the banner and notices.
func (c Config) DeviceLabels() map[string]string {
	out := map[string]string{}
	for id, label := range c.Labels {
		if k, err := ParseID(id); err == nil {
			out[Fingerprint(k)] = label
		}
	}
	return out
}

// renameFile is os.Rename; a test swaps it to fail a save half way.
var renameFile = os.Rename

// SaveConfig writes a config whole or not at all: a temporary file in the
// same folder (so it takes the folder's protected permissions and the
// rename stays on one volume), synced, then renamed over the old one. A
// config that does not pass Check is never written.
func SaveConfig(path string, c Config) error {
	if err := c.Check(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".helper-*.json")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = renameFile(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("save %s: %v", path, err)
	}
	return nil
}

// SaveOwners rewrites the config at path with only the devices left pinned
// (and their labels), everything else as it was.
func SaveOwners(path string, left []ed25519.PublicKey) error {
	c, err := LoadConfig(path)
	if err != nil {
		return err
	}
	labels := c.Labels
	c.Owners, c.Labels = nil, nil
	for _, k := range left {
		id := ID(k)
		c.Owners = append(c.Owners, id)
		if l, ok := labels[id]; ok {
			if c.Labels == nil {
				c.Labels = map[string]string{}
			}
			c.Labels[id] = l
		}
	}
	sort.Strings(c.Owners)
	return SaveConfig(path, c)
}

// ParseConfig checks a config already read.
func ParseConfig(b []byte) (Config, error) {
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("config: %v", err)
	}
	return c, c.Check()
}

// InstallOptions are install's choices.
type InstallOptions struct {
	// Owners are the owner device ids to pin, given on the command line.
	// Never read from the machine's owners.json: its folder lets any user
	// create files in it, so what it says is not an administrator's word.
	Owners []string
	// Labels name owners (id -> label), given as --owner <id>=<label>.
	Labels map[string]string
	Relay  string // ws(s) URL: the build's own relay, or --relay
	Origin string // the owners' page; "" = SiteFor(Relay)
	SAS    bool   // let the service send Ctrl+Alt+Del
}

// Config is the config these options make (Check has passed).
func (o InstallOptions) Config() Config {
	c := Config{Version: ConfigVersion, Owners: o.Owners, Relay: o.Relay, Origin: o.Origin}
	for id, l := range o.Labels {
		if l = DisplayName(l); l != "" {
			if c.Labels == nil {
				c.Labels = map[string]string{}
			}
			c.Labels[id] = l
		}
	}
	if c.Origin == "" {
		c.Origin, _, _ = SiteFor(o.Relay)
	}
	if u, err := url.Parse(c.Origin); err == nil {
		c.RPID = u.Hostname()
	}
	return c
}

// Check says what is missing or wrong, before anything is changed.
func (o InstallOptions) Check() error {
	if len(o.Owners) == 0 {
		return errors.New("name the owner devices to pin with --owner <device id> (shown by `reminal own` on each device)")
	}
	return o.Config().Check()
}

// OwnerLines are the devices install will pin, as the person confirming
// sees them: each id's short fingerprint (as `reminal owners` lists it)
// and the start of the id.
func (o InstallOptions) OwnerLines() []string {
	var out []string
	for _, id := range o.Owners {
		k, err := ParseID(id)
		if err != nil {
			out = append(out, "not a device id: "+id)
			continue
		}
		full := ID(k)
		out = append(out, Fingerprint(k)+"  "+full[:min(len(full), 16)]+"...")
	}
	return out
}

// RelayChannelURL is the socket the helper serves on: the relay's base and
// the helper's channel, as config.SessionWS builds one for an agent.
func RelayChannelURL(relay, channel string) string {
	return strings.TrimRight(relay, "/") + "/" + channel + "/agent"
}
