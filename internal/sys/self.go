package sys

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Packrat releases (Phase 5, owner decision 2026-12-05, question 13):
// installing one replaces packratd and pkr where they are installed and
// restarts packratd. The binaries being replaced are kept next to them as
// <name>.previous, to go back to.

// SelfBinaries are the programs a release replaces.
var SelfBinaries = []string{"packratd", "pkr"}

var (
	selfMu  sync.Mutex
	selfDir string
)

// SetSelfDir records where packratd and pkr are installed (packratd's own
// folder, at start). Without it, releases can't be installed.
func SetSelfDir(dir string) {
	selfMu.Lock()
	defer selfMu.Unlock()
	selfDir = filepath.Clean(dir)
}

// SelfDir is where packratd and pkr are installed ("" = unknown).
func SelfDir() string {
	selfMu.Lock()
	defer selfMu.Unlock()
	return selfDir
}

// SelfReplacer replaces Packrat's own programs (Host, Fake).
type SelfReplacer interface {
	// ReplacePair installs new packratd and pkr together. The pair being
	// replaced becomes <name>.previous only once both new programs are in
	// place; on any failure both pairs stay as they were (#107).
	ReplacePair(data map[string][]byte) error
	// RestorePreviousPair swaps both programs with their .previous ones
	// (so going back can be undone), or neither.
	RestorePreviousPair() error
}

// RestartSelfCmd restarts packratd (after a release was installed). It
// returns at once; systemd stops and starts the service.
var RestartSelfCmd = []string{"systemctl", "--no-block", "restart", "packratd.service"}

func selfTarget(name string) (string, error) {
	ok := false
	for _, b := range SelfBinaries {
		ok = ok || b == name
	}
	dir := SelfDir()
	if !ok || dir == "" || dir == "." {
		return "", &ErrNotAllowed{Cmd: "replace " + name}
	}
	return filepath.Join(dir, name), nil
}

// ReplacePair writes both new programs next to the old ones, keeps the
// current pair aside, renames the new ones into place, and only then
// makes the kept pair .previous. A failed step puts everything back.
func (h Host) ReplacePair(data map[string][]byte) error {
	if h.ReadOnly == nil || h.ReadOnly() {
		return &ErrNotAllowed{Cmd: "replace packratd and pkr (read-only mode)"}
	}
	type item struct{ name, target, tmp, keep string }
	var items []item
	cleanup := func() {
		for _, it := range items {
			if it.tmp != "" {
				os.Remove(it.tmp)
			}
			if it.keep != "" {
				os.Remove(it.keep)
			}
		}
	}
	for _, name := range SelfBinaries {
		target, err := selfTarget(name)
		if err != nil {
			return err
		}
		b := data[name]
		if len(b) == 0 {
			cleanup()
			return errors.New("refusing to install an empty " + name)
		}
		tmp, err := writeTemp(target, name, b)
		if err != nil {
			cleanup()
			return err
		}
		items = append(items, item{name: name, target: target, tmp: tmp})
	}
	// keep the current pair aside (hard links: the files stay where they are)
	for i := range items {
		keep := items[i].target + ".rollback"
		os.Remove(keep)
		if err := os.Link(items[i].target, keep); err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanup()
			return fmt.Errorf("keeping the old %s: %w", items[i].name, err)
		}
		items[i].keep = keep
	}
	for i, it := range items {
		if err := os.Rename(it.tmp, it.target); err != nil {
			for _, done := range items[:i] { // put back what was replaced
				os.Rename(done.keep, done.target) //nolint:errcheck
			}
			cleanup()
			return fmt.Errorf("installing %s: %w (both programs were put back)", it.name, err)
		}
		items[i].tmp = ""
	}
	// committed: the kept pair is the one to go back to
	for _, it := range items {
		if err := os.Rename(it.keep, it.target+".previous"); err != nil && !errors.Is(err, os.ErrNotExist) {
			// Both new programs are in place: the install worked, but there
			// is no whole pair to go back to. No .previous at all rather than
			// one program's old version beside the other's older one.
			for _, it := range items {
				os.Remove(it.keep)
				os.Remove(it.target + ".previous")
			}
			return &ErrNoPrevious{Err: fmt.Errorf("keeping the old %s as %s.previous: %w", it.name, it.name, err)}
		}
	}
	return nil
}

// ErrNoPrevious is ReplacePair's answer when both new programs were
// installed but the old pair couldn't be kept as .previous (#165): the
// install worked, and there is nothing to go back to.
type ErrNoPrevious struct{ Err error }

func (e *ErrNoPrevious) Error() string {
	return "installed, but the old programs couldn't be kept: " + e.Err.Error()
}

func (e *ErrNoPrevious) Unwrap() error { return e.Err }

func writeTemp(target, name string, b []byte) (string, error) {
	tmp, err := os.CreateTemp(filepath.Dir(target), "."+name+".new.*")
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp.Name())
		}
	}()
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	ok = true
	return tmp.Name(), nil
}

// RestorePreviousPair swaps both programs with their .previous ones, or
// neither.
func (h Host) RestorePreviousPair() error {
	if h.ReadOnly == nil || h.ReadOnly() {
		return &ErrNotAllowed{Cmd: "restore packratd and pkr (read-only mode)"}
	}
	data := map[string][]byte{}
	for _, name := range SelfBinaries {
		target, err := selfTarget(name)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(target + ".previous")
		if err != nil {
			return fmt.Errorf("no previous %s to go back to", name)
		}
		data[name] = b
	}
	return h.ReplacePair(data) // the current pair becomes .previous in turn
}

// ReplacePair records the new pair in Written. FailReplace makes
// installing that program fail (after the other one may have been
// placed), to test that both pairs are kept.
func (f *Fake) ReplacePair(data map[string][]byte) error {
	if f.ReadOnly {
		return &ErrNotAllowed{Cmd: "replace packratd and pkr (read-only mode)"}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Written == nil {
		f.Written = map[string]string{}
	}
	for _, name := range SelfBinaries {
		target, err := selfTarget(name)
		if err != nil {
			return err
		}
		if len(data[name]) == 0 {
			return errors.New("refusing to install an empty " + name)
		}
		if f.FailReplace == name {
			return fmt.Errorf("installing %s at %s: fake failure (both programs were put back)", name, target)
		}
	}
	for _, name := range SelfBinaries {
		target, _ := selfTarget(name)
		f.Calls = append(f.Calls, "replace "+target)
		if old, ok := f.Written[target]; ok {
			f.Written[target+".previous"] = old
		}
		f.Written[target] = string(data[name])
	}
	if f.FailPrevious {
		for _, name := range SelfBinaries {
			target, _ := selfTarget(name)
			delete(f.Written, target+".previous")
		}
		return &ErrNoPrevious{Err: errors.New("fake failure")}
	}
	return nil
}

// RestorePreviousPair swaps the recorded pair with the previous one.
func (f *Fake) RestorePreviousPair() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, name := range SelfBinaries {
		target, err := selfTarget(name)
		if err != nil {
			return err
		}
		if _, ok := f.Written[target+".previous"]; !ok {
			return fmt.Errorf("no previous %s to go back to", name)
		}
	}
	for _, name := range SelfBinaries {
		target, _ := selfTarget(name)
		f.Calls = append(f.Calls, "restore "+target)
		f.Written[target+".previous"], f.Written[target] = f.Written[target], f.Written[target+".previous"]
	}
	return nil
}

// Package installs (Phase 7, owner 2026-12-07): a Packrat installed from
// its .rpm or .deb is updated by installing the release's package with
// dnf or apt, never by replacing the programs under the package manager.
// The package marks itself in InstallConf ("package=rpm" or "deb").

// InstallConf is the marker the packages install.
const InstallConf = "/usr/lib/packrat/install.conf"

// ReleaseDir is where a downloaded, checked release package is kept for
// dnf or apt to install.
const ReleaseDir = "/var/lib/packrat/releases"

var selfPackage string

// ReadInstallConf returns the package format that installed Packrat
// ("rpm", "deb"), or "" (installed some other way).
func ReadInstallConf(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && strings.TrimSpace(k) == "package" {
			if v = strings.TrimSpace(v); v == "rpm" || v == "deb" {
				return v
			}
		}
	}
	return ""
}

// SetSelfPackage records the package format that installed Packrat
// (packratd, at start; "" = not a package install).
func SetSelfPackage(format string) {
	selfMu.Lock()
	defer selfMu.Unlock()
	selfPackage = format
}

// SelfPackage is the package format that installed Packrat ("" = none).
func SelfPackage() string {
	selfMu.Lock()
	defer selfMu.Unlock()
	return selfPackage
}

// releasePackageName is a package file Packrat keeps and installs.
var releasePackageName = regexp.MustCompile(`^packrat(-[0-9][0-9A-Za-z.~+_]*-[0-9]+\.(x86_64|aarch64)\.rpm|_[0-9][0-9A-Za-z.~+-]*_(amd64|arm64)\.deb)$`)

// ReleasePackagePath is where a release package of that name is kept
// ("" for a name Packrat doesn't accept).
func ReleasePackagePath(name string) string {
	if !releasePackageName.MatchString(name) {
		return ""
	}
	return ReleaseDir + "/" + name
}

// PackageInstallCmd installs a kept release package with the package
// manager of its format; downgrade goes back to an older one.
func PackageInstallCmd(path string, downgrade bool) []string {
	if strings.HasSuffix(path, ".deb") {
		return []string{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "--allow-downgrades", path}
	}
	if downgrade {
		return []string{"dnf", "downgrade", "-y", path}
	}
	return []string{"dnf", "install", "-y", path}
}

// packageInstallCommand reports whether a job unit's command installs a
// kept release package.
func packageInstallCommand(inner []string) bool {
	if len(inner) == 0 {
		return false
	}
	p := inner[len(inner)-1]
	if !strings.HasPrefix(p, ReleaseDir+"/") || ReleasePackagePath(strings.TrimPrefix(p, ReleaseDir+"/")) != p {
		return false
	}
	return slices.Equal(inner, PackageInstallCmd(p, false)) || slices.Equal(inner, PackageInstallCmd(p, true))
}

// ReleasePackageKeeper keeps a downloaded release package (Host, Fake).
type ReleasePackageKeeper interface {
	// KeepReleasePackage writes the package into ReleaseDir, replacing any
	// package kept before, and returns its path.
	KeepReleasePackage(name string, data []byte) (string, error)
}

// KeepReleasePackage writes a checked release package into ReleaseDir
// (only root can read the folder) and removes the ones kept before.
func (h Host) KeepReleasePackage(name string, data []byte) (string, error) {
	if h.ReadOnly == nil || h.ReadOnly() {
		return "", &ErrNotAllowed{Cmd: "keep " + name + " (read-only mode)"}
	}
	path := ReleasePackagePath(name)
	if path == "" || len(data) == 0 {
		return "", &ErrNotAllowed{Cmd: "keep " + name}
	}
	if err := os.MkdirAll(ReleaseDir, 0o700); err != nil {
		return "", err
	}
	old, _ := filepath.Glob(ReleaseDir + "/packrat*")
	tmp, err := writeTemp(path, "package", data)
	if err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", err
	}
	for _, o := range old {
		if o != path {
			os.Remove(o)
		}
	}
	return path, nil
}

// KeepReleasePackage records the package in Written.
func (f *Fake) KeepReleasePackage(name string, data []byte) (string, error) {
	if f.ReadOnly {
		return "", &ErrNotAllowed{Cmd: "keep " + name + " (read-only mode)"}
	}
	path := ReleasePackagePath(name)
	if path == "" || len(data) == 0 {
		return "", &ErrNotAllowed{Cmd: "keep " + name}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Written == nil {
		f.Written = map[string]string{}
	}
	f.Calls = append(f.Calls, "keep "+path)
	f.Written[path] = string(data)
	return path, nil
}
