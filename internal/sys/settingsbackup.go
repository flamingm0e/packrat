package sys

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The settings backup (Phase 18 part 1): this NAS's settings, sent to one
// or more restic repositories. Its restic commands are the plans' own, with
// a tag no plan can have, the NAS's name, and a fixed list of folders.

// SettingsTag marks a settings backup's snapshots. A plan's tag is
// packrat-<plan>, so no plan can be called this.
const SettingsTag = "packrat_settings"

// SettingsStage holds what a settings backup adds to /etc/packrat, root
// only: Samba's users, the description of the machine, and the compose
// files kept on the system disk.
const SettingsStage = "/var/lib/packrat/settings-backup"

// SettingsSamba is the copy of Samba's user database in the stage.
const SettingsSamba = SettingsStage + "/smbpasswd"

// settingsSambaNew is where pdbedit writes it, before it takes its place.
const settingsSambaNew = SettingsStage + "/smbpasswd.new"

// Remote access keeps files outside /etc/packrat (owner, 2026-12-26):
// WireGuard's private keys, and Caddy's Caddyfile, certificates and authority.
const (
	WireGuardDir = "/etc/wireguard"
	CaddyDir     = "/etc/caddy"
	// CaddyPKI is Caddy's own authority, which signs the home-only names:
	// with another one, every device would have to trust it anew.
	CaddyPKI = CaddyData + "/pki"
)

// SettingsSources are the only folders a settings backup reads.
var SettingsSources = []string{"/etc/packrat", SettingsStage, "/var/lib/packrat/wallpapers", "/var/lib/packrat/icons", WireGuardDir, CaddyDir, CaddyPKI}

// SettingsExcludes are left out of it: copies of older files.
var SettingsExcludes = []string{"--exclude=/etc/packrat/backup", "--exclude=/etc/packrat/staging", "--exclude=" + settingsSambaNew}

var (
	hostTg    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,252}$`)
	stageName = regexp.MustCompile(`^(machine\.json|stacks/[a-z0-9][a-z0-9_-]{0,62}/[A-Za-z0-9._-]{1,128})$`)
)

// HostTag reports whether restic may be given this name as --host.
func HostTag(s string) bool { return hostTg.MatchString(s) }

// settingsBackup checks what follows "backup" in a settings backup:
//
//	--json --verbose=2 --tag packrat_settings --host <name> --exclude=… <folder>…
func settingsBackup(rest []string) bool {
	if len(rest) < 7+len(SettingsExcludes) || rest[0] != "--json" || rest[1] != "--verbose=2" || rest[2] != "--tag" || rest[3] != SettingsTag ||
		rest[4] != "--host" || !HostTag(rest[5]) {
		return false
	}
	rest = rest[6:]
	if !slices.Equal(rest[:len(SettingsExcludes)], SettingsExcludes) {
		return false
	}
	src := rest[len(SettingsExcludes):]
	return len(src) > 0 && !slices.ContainsFunc(src, func(s string) bool { return !slices.Contains(SettingsSources, s) })
}

// SambaExport is pdbedit writing Samba's users to the stage, as an
// smbpasswd file: Samba opens only one tdbsam database at a time, so a copy
// from one to another says it worked and holds nobody.
func SambaExport() []string { return []string{"pdbedit", "-e", "smbpasswd:" + settingsSambaNew} }

// SambaImport is pdbedit adding one user of an unpacked backup to Samba's
// own database, password and all. One, so nobody else's here changes.
func SambaImport(user string) []string {
	return []string{"pdbedit", "-i", "smbpasswd:" + RecoveryDir + SettingsSamba, "-u", user}
}

// SambaUsers are the names in pdbedit -L's output, or in an smbpasswd file.
func SambaUsers(out []byte) []string {
	names := []string{}
	for _, l := range strings.Split(string(out), "\n") {
		if n, _, ok := strings.Cut(l, ":"); ok && AccountName(n) {
			names = append(names, n)
		}
	}
	return names
}

func sambaExport(args []string) bool { return slices.Equal(args, SambaExport()[1:]) }

// SettingsStager fills the settings backup's stage (Host; Fake records it).
type SettingsStager interface {
	// StageSettings makes the stage hold exactly these files (by name in
	// it: machine.json, stacks/<stack>/<file>), and Samba's users if samba
	// (else none). A file that didn't change isn't written again, so a
	// backup says what really changed.
	StageSettings(ctx context.Context, files map[string][]byte, samba bool) error
}

// StageSettings: see SettingsStager. Refused in read-only mode.
func (h Host) StageSettings(ctx context.Context, files map[string][]byte, samba bool) error {
	if h.ReadOnly == nil || h.ReadOnly() {
		return &ErrNotAllowed{Cmd: "write " + SettingsStage + " in read-only mode"}
	}
	for n := range files {
		if !StageFile(n) {
			return &ErrNotAllowed{Cmd: "write " + path.Join(SettingsStage, n)}
		}
	}
	if err := stageFiles(SettingsStage, files); err != nil {
		return err
	}
	if !samba {
		return removeIfThere(SettingsSamba)
	}
	if err := removeIfThere(settingsSambaNew); err != nil {
		return err
	}
	c := SambaExport()
	if _, err := h.Run(ctx, c[0], c[1:]...); err != nil {
		return fmt.Errorf("copying Samba's users: %w", err)
	}
	// a copy without someone in it would only be noticed when it's needed
	have, err := h.Run(ctx, "pdbedit", "-L")
	if err != nil {
		return fmt.Errorf("listing Samba's users: %w", err)
	}
	got, err := os.ReadFile(settingsSambaNew)
	if err != nil {
		return fmt.Errorf("copying Samba's users: %w", err)
	}
	users, lost := sambaNumbers(have, got)
	if len(lost) > 0 {
		return fmt.Errorf("copying Samba's users: %s isn't in the copy", strings.Join(lost, ", "))
	}
	if err := os.WriteFile(settingsSambaNew, users, 0o600); err != nil {
		return err
	}
	return takePlace(settingsSambaNew, SettingsSamba)
}

// sambaNumbers puts the users' numbers in the copy: pdbedit writes 0 for all
// of them, and then doesn't find them again. have is pdbedit -L's output;
// missing are its users that the copy doesn't have.
func sambaNumbers(have, copied []byte) (users []byte, missing []string) {
	in := map[string]string{}
	for _, l := range strings.Split(string(copied), "\n") {
		if n, _, ok := strings.Cut(l, ":"); ok && AccountName(n) {
			in[n] = l
		}
	}
	for _, l := range strings.Split(string(have), "\n") {
		f := strings.SplitN(l, ":", 3)
		if len(f) < 3 || !AccountName(f[0]) {
			continue
		}
		rest := strings.SplitN(in[f[0]], ":", 3)
		if len(rest) < 3 {
			missing = append(missing, f[0])
			continue
		}
		users = append(users, f[0]+":"+f[1]+":"+rest[2]+"\n"...)
	}
	return users, missing
}

// StageFile reports whether the stage may hold a file of this name.
func StageFile(n string) bool {
	return stageName.MatchString(n) && !strings.Contains(n, "..") && path.Base(n) != "."
}

func removeIfThere(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// takePlace moves from over to, unless they hold the same.
func takePlace(from, to string) error {
	a, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if b, err := os.ReadFile(to); err == nil && bytes.Equal(a, b) {
		return os.Remove(from)
	}
	if err := os.Chmod(from, 0o600); err != nil {
		return err
	}
	return os.Rename(from, to)
}

// stageFiles makes dir hold these files, root only, and none of an earlier
// run that aren't among them (Samba's copy stays).
func stageFiles(dir string, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(dir); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s isn't a folder", dir)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	for n, data := range files {
		p := filepath.Join(dir, n)
		if b, err := os.ReadFile(p); err == nil && bytes.Equal(b, data) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p+"~", data, 0o600); err != nil {
			return err
		}
		if err := os.Rename(p+"~", p); err != nil {
			return err
		}
	}
	stacks := filepath.Join(dir, "stacks")
	kept := map[string]bool{stacks: true}
	for n := range files {
		p := filepath.Join(dir, n)
		kept[p], kept[filepath.Dir(p)] = true, true
	}
	var old []string
	err := filepath.WalkDir(stacks, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !kept[p] {
			old = append(old, p)
			if d.IsDir() {
				return fs.SkipDir
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, p := range old {
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	return nil
}
