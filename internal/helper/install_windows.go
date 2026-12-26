// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

//go:build windows

package helper

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"
)

// stateSD: owned by Administrators; SYSTEM and Administrators full control,
// inherited by what is made inside; protected, so nothing from ProgramData
// (where every user may create files) comes down to it.
const stateSD = "O:BAG:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

const (
	sasKey   = `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`
	sasValue = "SoftwareSASGeneration"
	// idKeyPath holds the helper id (value ID) for a session agent to read.
	idKeyPath = `SOFTWARE\reminal-helper`
)

// undoList undoes what an install did so far, last first, when a later
// step fails: a failed install leaves the machine as it found it.
type undoList []func()

func (u *undoList) add(f func()) { *u = append(*u, f) }

func (u undoList) run() {
	for i := len(u) - 1; i >= 0; i-- {
		u[i]()
	}
}

// Install puts the helper on this machine, or updates it in place. It is
// run by an administrator; out is told every step.
func Install(o InstallOptions, out io.Writer) (err error) {
	if !elevated() {
		return errors.New("install needs an administrator: run it from an elevated prompt")
	}
	if err := o.Check(); err != nil {
		return err
	}
	p, err := SystemPaths()
	if err != nil {
		return err
	}
	installed := serviceExists()
	var undo undoList
	defer func() {
		if err != nil {
			undo.run()
			fmt.Fprintln(out, "not installed: everything done so far was undone")
		}
	}()

	// The state folder: made here, atomically, with its permissions; or,
	// only when the helper is installed, the one it made.
	fresh, err := prepareState(p, installed)
	if err != nil {
		return err
	}
	if fresh {
		undo.add(func() { _ = os.RemoveAll(p.State) })
	}
	fmt.Fprintf(out, "state folder %s: SYSTEM and Administrators only\n", p.State)

	// A reinstall keeps the helper's identity and the policy value it
	// first found, from files only an administrator or SYSTEM made.
	var prev *Config
	var prevRaw []byte
	if !fresh {
		if prevRaw, err = trustedRead(p.Config()); err != nil {
			return err
		}
		if prevRaw != nil {
			var c Config
			if json.Unmarshal(prevRaw, &c) == nil {
				prev = &c
			}
		}
	}
	var key ed25519.PrivateKey
	if !fresh {
		raw, err := trustedRead(p.Key())
		if err != nil {
			return err
		}
		if raw != nil {
			if key, err = loadKey(p); err != nil {
				return err
			}
		}
	}
	if key == nil {
		if _, key, err = ed25519.GenerateKey(rand.Reader); err != nil {
			return err
		}
		if err := writeAdminFile(p.Key(), []byte(base64.StdEncoding.EncodeToString(key)+"\n")); err != nil {
			return err
		}
		undo.add(func() { _ = os.Remove(p.Key()) })
	}

	wasRunning, err := stopService()
	if err != nil {
		return err
	}
	if wasRunning {
		undo.add(func() { _ = startService() })
	}

	// The config, with the policy value as found, is written before the
	// policy is changed: whatever happens next, uninstall can put it back.
	cfg := o.Config()
	now, err := readSAS()
	if err != nil {
		return err
	}
	before := now
	if prev != nil && prev.SAS {
		before = prev.SASBefore // what it was before the helper, not what the helper made it
	}
	if o.SAS {
		cfg.SAS, cfg.SASBefore = true, before
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := writeAdminFile(p.Config(), append(b, '\n')); err != nil {
		return err
	}
	undo.add(func() {
		if prevRaw != nil {
			_ = writeAdminFile(p.Config(), prevRaw)
		} else {
			_ = os.Remove(p.Config())
		}
	})
	want := before
	if o.SAS {
		v := uint32(1) // 1 = services may send it; 3 = services and ease-of-access apps
		if before != nil && (*before == 2 || *before == 3) {
			v = 3
		}
		want = &v
	}
	if !sameSAS(now, want) {
		if err := writeSAS(want); err != nil {
			return err
		}
		undo.add(func() { _ = writeSAS(now) })
		fmt.Fprintf(out, "%s set to %s (was %s)\n", sasValue, sasText(want), sasText(now))
	}
	fmt.Fprintf(out, "pinned %d owner device(s)\n", len(o.Owners))

	exe, err := copySelf(p, &undo, out)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "program %s\n", exe)
	if err := eventlog.InstallAsEventCreate(ServiceName, eventlog.Info|eventlog.Warning|eventlog.Error); err == nil {
		undo.add(func() { _ = eventlog.Remove(ServiceName) })
	} else if !strings.Contains(err.Error(), "exists") {
		return fmt.Errorf("event log source: %v", err)
	}
	// The helper id where a session agent on this computer can read it
	// (and tell the page): HKLM, written by administrators only.
	idKey, _, err := registry.CreateKey(registry.LOCAL_MACHINE, idKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("helper id in the registry: %v", err)
	}
	err = idKey.SetStringValue("ID", ID(key.Public().(ed25519.PublicKey)))
	idKey.Close()
	if err != nil {
		return fmt.Errorf("helper id in the registry: %v", err)
	}
	undo.add(func() { _ = registry.DeleteKey(registry.LOCAL_MACHINE, idKeyPath) })
	if err := createService(exe, &undo); err != nil {
		return err
	}
	_ = os.Remove(p.Exe() + ".old")
	fmt.Fprintf(out, "service %s installed and started (LocalSystem, automatic)\n", ServiceName)
	fmt.Fprintf(out, "helper id: %s\n", ID(key.Public().(ed25519.PublicKey)))
	fmt.Fprintf(out, "page: %s (passkeys for %s)\n", cfg.Origin, cfg.RPID)
	return nil
}

// PairOptions are pair's choices.
type PairOptions struct {
	Owner string // the owner device id the window is for; "" = the only one pinned
	// Cred, when set, is the one passkey of that device the code may
	// register (PairWindowFile.Cred): the page made it before it asked.
	Cred string
	Wait bool // wait for the passkey, and show its name to compare with the page's
	// CodeFile, when set, also gets the code, readable only by CodeSID (the
	// person whose reminal started this install elevated: it reads the code
	// once and removes the file). It must be directly in an administrator's
	// setup folder (SetupDir; WriteUserFile refuses any other place). No
	// wait then: that reminal pairs.
	CodeFile, CodeSID string
}

// Pair opens a pairing window for one pinned owner device and shows its
// code: the owner types it on the page to register that device's first
// passkey. Run by an administrator at this computer (install runs it at
// its end). With Wait it shows the name of the passkey registered with
// it, which the page shows too, so the administrator can check they are
// the same.
func Pair(o PairOptions, out io.Writer) error {
	if !elevated() {
		return errors.New("pair needs an administrator: run it from an elevated prompt")
	}
	if !atThisComputer() {
		return ErrNotAtComputer
	}
	if !serviceExists() {
		return errors.New("the helper is not installed")
	}
	p, err := SystemPaths()
	if err != nil {
		return err
	}
	if err := CheckState(p); err != nil {
		return err
	}
	cfg, err := LoadConfig(p.Config())
	if err != nil {
		return err
	}
	device, err := pairDevice(cfg, o.Owner)
	if err != nil {
		return err
	}
	store, err := OpenPasskeys(p.Passkeys())
	if err != nil {
		return err
	}
	before := map[string]bool{}
	for _, pk := range store.ForDevice(device) {
		before[pk.CredID] = true
	}
	book := pairBook(p)
	code, err := book.OpenFor(device, o.Cred, time.Now())
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "\nPairing code for %s: %s-%s\nType it on the page (\"Code from %s\") within %v; %d tries; it works once.\n",
		DeviceName(device), code[:4], code[4:], hostname(), PairWindow, PairTries)
	if o.CodeFile != "" {
		return WriteUserFile(o.CodeFile, o.CodeSID, []byte(code[:4]+"-"+code[4:]))
	}
	if !o.Wait {
		return nil
	}
	fmt.Fprintln(out, "Waiting for the passkey (Ctrl+C stops waiting; the code stays valid)...")
	for book.IsOpen(time.Now()) {
		time.Sleep(time.Second)
	}
	for _, pk := range store.ForDevice(device) {
		if !before[pk.CredID] {
			fmt.Fprintf(out, "Passkey %s registered for %s. The page shows the same name: if it does not, run reminal helper passkeys --remove %s\n", PasskeyName(pk), DeviceName(device), PasskeyName(pk))
			return nil
		}
	}
	fmt.Fprintln(out, "No passkey was registered with that code (it ran out or was mistyped too often). Run reminal helper pair for a new one.")
	return nil
}

// pairDevice is the pinned device a window is for, by its full id.
func pairDevice(cfg Config, owner string) (string, error) {
	keys := cfg.OwnerKeys()
	if owner == "" {
		if len(keys) != 1 {
			return "", errors.New("several owners are pinned: say which with --owner <device id>")
		}
		return ID(keys[0]), nil
	}
	k, err := ParseID(owner)
	if err != nil {
		return "", err
	}
	for _, p := range keys {
		if p.Equal(k) {
			return ID(k), nil
		}
	}
	return "", errors.New("that device is not pinned: install again with it")
}

// atThisComputer: run in the console session, not in a remote desktop
// session, nor in session 0, which is also where OpenSSH, WinRM and PsExec
// run what a remote administrator types. A test build (tag helperrig)
// lets a test rig, driving the machine as SYSTEM, pair too.
func atThisComputer() bool {
	var s uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &s) != nil {
		return false
	}
	return s == windows.WTSGetActiveConsoleSessionId() || (s == 0 && rigAllowsSession0)
}

// PasskeyList lists the registered passkeys; with remove, it first drops
// those matching it (a passkey's pk_ name, or a device's dv_ fingerprint
// for all of that device's). Administrator only.
func PasskeyList(remove string, out io.Writer) error {
	if !elevated() {
		return errors.New("passkeys needs an administrator: run it from an elevated prompt")
	}
	p, err := SystemPaths()
	if err != nil {
		return err
	}
	if err := CheckState(p); err != nil {
		return err
	}
	store, err := OpenPasskeys(p.Passkeys())
	if err != nil {
		return err
	}
	if remove != "" {
		gone, err := store.Remove(remove)
		if err != nil {
			return err
		}
		if len(gone) == 0 {
			return fmt.Errorf("no passkey matches %s", remove)
		}
		for _, pk := range gone {
			fmt.Fprintf(out, "removed %s of %s\n", PasskeyName(pk), DeviceName(pk.Device))
		}
	}
	all, err := store.All()
	if err != nil {
		return err
	}
	if len(all) == 0 {
		fmt.Fprintln(out, "no passkeys")
	}
	for _, pk := range all {
		fmt.Fprintf(out, "%s  %s  added %s\n", PasskeyName(pk), DeviceName(pk.Device), time.Unix(pk.AddedUnix, 0).Format("2006-01-02 15:04"))
	}
	return nil
}

func hostname() string {
	n, _ := os.Hostname()
	return n
}

// pairBook is the pairing window file, owned by Administrators when an
// administrator writes it (CheckState refuses one anyone else owns).
func pairBook(p Paths) *PairBook {
	b := OpenPairBook(p.Pairing())
	b.Own = setOwnerAdmins
	return b
}

func setOwnerAdmins(path string) error {
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, admins, nil, nil, nil)
}

// prepareState makes the state folder, or checks the one there. A folder
// that is there with no helper installed was not made by install, and is
// refused: anyone may create folders in ProgramData, with their own files
// and permissions inside. Made here, it is created in one step with its
// owner and permissions, so there is no moment anyone else can get in.
func prepareState(p Paths, installed bool) (fresh bool, err error) {
	path, _ := windows.UTF16PtrFromString(p.State)
	attrs, aerr := windows.GetFileAttributes(path)
	if aerr != nil {
		if !errors.Is(aerr, windows.ERROR_FILE_NOT_FOUND) && !errors.Is(aerr, windows.ERROR_PATH_NOT_FOUND) {
			return false, aerr
		}
		sd, err := windows.SecurityDescriptorFromString(stateSD)
		if err != nil {
			return false, err
		}
		sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
		if err := windows.CreateDirectory(path, &sa); err != nil {
			return false, fmt.Errorf("make %s: %v", p.State, err) // made meanwhile by someone else: refused
		}
		return true, nil
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return false, fmt.Errorf("%s is not a plain folder: an administrator should look at it and remove it, then install again", p.State)
	}
	if !installed {
		return false, fmt.Errorf("%s is there but the helper is not installed, so it was not made by install: an administrator should look at it and remove it, then install again", p.State)
	}
	if ok, err := ownedByAdmins(p.State); err != nil || !ok {
		return false, fmt.Errorf("%s is not owned by SYSTEM or Administrators: an administrator should look at it and remove it, then install again", p.State)
	}
	return false, protect(p.State)
}

// trustedRead reads a file of the state folder only if SYSTEM or
// Administrators own it and it is a plain file; nil when there is none.
func trustedRead(path string) ([]byte, error) {
	p16, _ := windows.UTF16PtrFromString(path)
	attrs, err := windows.GetFileAttributes(p16)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, nil
		}
		return nil, err
	}
	if attrs&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return nil, fmt.Errorf("%s is not a plain file", path)
	}
	if ok, err := ownedByAdmins(path); err != nil || !ok {
		return nil, fmt.Errorf("%s is not owned by SYSTEM or Administrators", path)
	}
	return os.ReadFile(path)
}

// CheckState is what the service checks before it trusts anything in the
// state folder: the folder, and each file it reads or writes, is plain
// (not a link SYSTEM would follow elsewhere) and owned by SYSTEM or
// Administrators. A file not there yet is fine: the service makes it.
func CheckState(p Paths) error {
	path, _ := windows.UTF16PtrFromString(p.State)
	attrs, err := windows.GetFileAttributes(path)
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return fmt.Errorf("%s is not a plain folder", p.State)
	}
	if ok, err := ownedByAdmins(p.State); err != nil || !ok {
		return fmt.Errorf("%s is not owned by SYSTEM or Administrators", p.State)
	}
	for _, f := range []string{p.Config(), p.Key(), p.Log(), p.Log() + ".1", p.Notices(), p.Notices() + ".tmp",
		p.Passkeys(), p.Passkeys() + ".tmp", p.Pairing(), p.Pairing() + ".tmp"} {
		f16, _ := windows.UTF16PtrFromString(f)
		attrs, err := windows.GetFileAttributes(f16)
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			continue
		}
		if err != nil {
			return err
		}
		if attrs&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
			return fmt.Errorf("%s is not a plain file", f)
		}
		if ok, err := ownedByAdmins(f); err != nil || !ok {
			return fmt.Errorf("%s is not owned by SYSTEM or Administrators", f)
		}
	}
	return nil
}

func ownedByAdmins(path string) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false, err
	}
	return owner.IsWellKnown(windows.WinLocalSystemSid) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid), nil
}

// protect gives path stateSD's owner and permissions.
func protect(path string) error {
	sd, err := windows.SecurityDescriptorFromString(stateSD)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, owner, nil, dacl, nil)
}

// writeAdminFile writes a state file and makes Administrators its owner
// (an administrator's new file is otherwise owned by that person), so a
// reinstall can tell it from one someone else put there.
func writeAdminFile(path string, data []byte) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return setOwnerAdmins(path)
}

// readSAS is the policy value now; nil when there is none.
func readSAS() (*uint32, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, sasKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(sasValue)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u := uint32(v)
	return &u, nil
}

// writeSAS sets the policy to v, or deletes it for nil.
func writeSAS(v *uint32) error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, sasKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if v == nil {
		if err := k.DeleteValue(sasValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	return k.SetDWordValue(sasValue, *v)
}

func sameSAS(a, b *uint32) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func sasText(v *uint32) string {
	if v == nil {
		return "not set"
	}
	return fmt.Sprint(*v)
}

// copySelf puts this program in the program folder, unless it runs from
// there, keeping the one it replaces until the install is through.
func copySelf(p Paths, undo *undoList, out io.Writer) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	dst := p.Exe()
	// Program Files\reminal and its helper folder, as the state folder: made
	// in one step owned by Administrators and closed to users, or, when
	// there, checked (plain, admin-owned) and given those permissions.
	for _, dir := range []string{filepath.Dir(p.Program), p.Program} {
		made, err := makeAdminDir(dir, programSD)
		if err != nil {
			return "", err
		}
		if made {
			d := dir
			undo.add(func() { _ = os.RemoveAll(d) })
		}
	}
	if strings.EqualFold(filepath.Clean(self), dst) {
		return dst, nil
	}
	src, err := heldSelf() // opened at start, shared for reading only
	if err != nil {
		return "", fmt.Errorf("cannot hold this program's own file: %v", err)
	}
	tmp := dst + ".new"
	f, err := createFresh(tmp)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, sum), src); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	old := dst + ".old"
	if err := os.Rename(dst, old); err == nil {
		undo.add(func() { _ = os.Rename(old, dst) })
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	fmt.Fprintf(out, "copied %s (sha256 %x)\n", self, sum.Sum(nil))
	return dst, nil // the .old copy goes once the install is through
}

func serviceExists() bool {
	m, err := mgr.Connect()
	if err != nil {
		return false
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return false
	}
	s.Close()
	return true
}

func createService(exe string, undo *undoList) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	c := mgr.Config{
		DisplayName:  "reminal full control",
		Description:  "Lets this computer's owners see and control every screen, including sign-in and administrator prompts, with acts signed by their own devices. Remove with reminal helper uninstall.",
		StartType:    mgr.StartAutomatic,
		ErrorControl: mgr.ErrorNormal,
	}
	s, err := m.OpenService(ServiceName)
	if err == nil {
		// The service's own config, changed where needed: a fresh Config
		// leaves its type 0, which the service manager refuses.
		cur, cerr := s.Config()
		if cerr != nil {
			s.Close()
			return cerr
		}
		cur.BinaryPathName = windows.EscapeArg(exe) + " service"
		cur.DisplayName, cur.Description = c.DisplayName, c.Description
		cur.StartType, cur.ErrorControl = c.StartType, c.ErrorControl
		cur.ServiceStartName = "LocalSystem"
		err = s.UpdateConfig(cur)
	} else {
		s, err = m.CreateService(ServiceName, exe, c, "service")
		if err == nil {
			undo.add(func() {
				m, err := mgr.Connect()
				if err != nil {
					return
				}
				defer m.Disconnect()
				if s, err := m.OpenService(ServiceName); err == nil {
					_, _ = s.Control(svc.Stop)
					_ = s.Delete()
					s.Close()
				}
			})
		}
	}
	if err != nil {
		return err
	}
	defer s.Close()
	// Restarted when it fails, crash or not (Execute exits with a failure
	// code when it cannot serve).
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 5 * time.Second}}, 86400); err != nil {
		return err
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}
	return s.Start()
}

func startService() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return err
	}
	defer s.Close()
	return s.Start()
}

// stopService stops the service if it is there and running, and says
// whether it was.
func stopService() (bool, error) {
	m, err := mgr.Connect()
	if err != nil {
		return false, err
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return false, nil // not installed
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil || st.State == svc.Stopped {
		return false, err
	}
	if _, err := s.Control(svc.Stop); err != nil {
		return false, err
	}
	for i := 0; i < 50; i++ {
		if st, err := s.Query(); err == nil && st.State == svc.Stopped {
			return true, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return true, errors.New("the service did not stop")
}

// Uninstall removes everything install made and puts the policy back.
func Uninstall(keepLog bool, out io.Writer) error {
	if !elevated() {
		return errors.New("uninstall needs an administrator: run it from an elevated prompt")
	}
	p, err := SystemPaths()
	if err != nil {
		return err
	}
	var cfg Config
	if raw, err := trustedRead(p.Config()); err == nil && raw != nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	if _, err := stopService(); err != nil {
		return err
	}
	if m, err := mgr.Connect(); err == nil {
		if s, err := m.OpenService(ServiceName); err == nil {
			err = s.Delete()
			s.Close()
			if err != nil {
				m.Disconnect()
				return err
			}
			fmt.Fprintf(out, "service %s removed\n", ServiceName)
		}
		m.Disconnect()
	}
	if cfg.SAS {
		if err := writeSAS(cfg.SASBefore); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s put back to %s\n", sasValue, sasText(cfg.SASBefore))
	}
	if err := eventlog.Remove(ServiceName); err == nil {
		fmt.Fprintln(out, "event log source removed")
	}
	if err := registry.DeleteKey(registry.LOCAL_MACHINE, idKeyPath); err == nil {
		fmt.Fprintf(out, `HKLM\%s removed`+"\n", idKeyPath)
	} else if !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	later, err := removeProgram(p)
	if err != nil {
		return err
	}
	if later {
		fmt.Fprintf(out, "program folder %s: removed at the next restart (this program is running from it)\n", p.Program)
	} else {
		fmt.Fprintf(out, "program folder %s removed\n", p.Program)
	}
	// The state folder only if it is the plain folder install made: never
	// through a link to somewhere else.
	path, _ := windows.UTF16PtrFromString(p.State)
	if attrs, err := windows.GetFileAttributes(path); err == nil && attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("%s is a link, not removed: an administrator should look at it", p.State)
	}
	if keepLog {
		for _, f := range []string{p.Config(), p.Key(), p.Notices(), p.Passkeys(), p.Pairing()} {
			if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		fmt.Fprintf(out, "config, key, notices and passkeys removed; log kept at %s\n", p.Log())
		return nil
	}
	if err := os.RemoveAll(p.State); err != nil {
		return err
	}
	fmt.Fprintf(out, "state folder %s removed\n", p.State)
	return nil
}

// removeProgram deletes the program folder. When this program runs from
// it, the folder and what is in it are deleted at the next restart (a
// running program cannot be deleted), and it says so.
func removeProgram(p Paths) (later bool, err error) {
	self, _ := os.Executable()
	if !strings.EqualFold(filepath.Dir(filepath.Clean(self)), p.Program) {
		if err := os.RemoveAll(p.Program); err != nil {
			return false, err
		}
		_ = os.Remove(filepath.Dir(p.Program)) // reminal\, only if now empty
		return false, nil
	}
	entries, _ := os.ReadDir(p.Program)
	for _, e := range entries {
		f := filepath.Join(p.Program, e.Name())
		if os.Remove(f) != nil {
			if err := delayDelete(f); err != nil {
				return true, err
			}
		}
	}
	// Folders last: deleted at restart once empty.
	if err := delayDelete(p.Program); err != nil {
		return true, err
	}
	_ = delayDelete(filepath.Dir(p.Program))
	return true, nil
}

func delayDelete(path string) error {
	p, _ := windows.UTF16PtrFromString(path)
	return windows.MoveFileEx(p, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
}

// Status says what is installed.
func Status(out io.Writer) error {
	p, err := SystemPaths()
	if err != nil {
		return err
	}
	cfg, err := LoadConfig(p.Config())
	if err != nil {
		fmt.Fprintf(out, "not installed (%v)\n", err)
		return nil
	}
	key, err := loadKey(p)
	if err != nil {
		return err
	}
	state := "not installed"
	if m, err := mgr.Connect(); err == nil {
		if s, err := m.OpenService(ServiceName); err == nil {
			if st, err := s.Query(); err == nil {
				state = map[svc.State]string{svc.Running: "running", svc.Stopped: "stopped"}[st.State]
				if state == "" {
					state = "changing"
				}
			}
			s.Close()
		}
		m.Disconnect()
	}
	fmt.Fprintf(out, "service: %s\nhelper id: %s\nrelay: %s\nCtrl+Alt+Del: %v\nowners:\n", state, ID(key.Public().(ed25519.PublicKey)), cfg.Relay, cfg.SAS)
	for _, l := range (InstallOptions{Owners: cfg.Owners}).OwnerLines() {
		fmt.Fprintln(out, "  "+l)
	}
	return nil
}
