// Package recovery restores a NAS's settings from its settings backup
// (Phase 18 part 2; design canvas/nas-recovery): it loads the backup into a
// folder of its own, reviews what each part would do here, and applies the
// parts picked with the same managers that make them today. The old
// system's files are never copied over this one's.
package recovery

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/restic"
	"packrat/internal/sys"
)

// ErrInput wraps what the person asking can put right.
var ErrInput = errors.New("invalid request")

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// The most a settings backup unpacks to: settings are small, and wallpapers
// are the largest thing in it.
const (
	maxFiles = 20000
	maxFile  = 64 << 20
	maxAll   = 512 << 20
)

// Info is which backup was loaded, in backup.json beside it: a restore goes
// on with it after packratd restarts.
type Info struct {
	ID    string    `json:"id"`
	Time  time.Time `json:"time"`
	Host  string    `json:"host"`
	Where string    `json:"where"` // the repository, for people
}

// Backup is a settings backup, unpacked in Dir with the paths it had.
type Backup struct {
	Dir     string
	Info    Info
	Machine restic.Machine
	// Store reads its /etc/packrat: with this version's readers, so what an
	// older Packrat wrote is brought up to date as an update would.
	Store *config.Store
}

// Path is where a file of the old system is in the unpacked backup.
func (b *Backup) Path(p string) string {
	return filepath.Join(b.Dir, filepath.FromSlash(path.Clean("/"+p)))
}

// Stage is a file the backup added to the settings (machine.json …).
func (b *Backup) Stage(name string) string { return b.Path(sys.SettingsStage + "/" + name) }

// Unpack replaces dir with the backup in a zip archive restic made. Only
// plain files in the folders a settings backup has are taken.
func Unpack(archive io.ReaderAt, size int64, dir string, info Info, have string) (*Backup, error) {
	z, err := zip.NewReader(archive, size)
	if err != nil {
		return nil, fmt.Errorf("reading the backup: %w", err)
	}
	if len(z.File) > maxFiles {
		return nil, fmt.Errorf("the backup has %d files: that's no settings backup", len(z.File))
	}
	tmp := dir + ".new"
	if err := os.RemoveAll(tmp); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp) //nolint:errcheck // gone after the rename
	left := int64(maxAll)
	for _, f := range z.File {
		p := path.Clean("/" + f.Name)
		if strings.Contains(f.Name, "\\") || "/"+strings.Trim(f.Name, "/") != p {
			return nil, fmt.Errorf("the backup has a file with an unsafe name: %q", f.Name)
		}
		if !f.Mode().IsRegular() || !inSources(p) {
			continue
		}
		n, err := unpackFile(f, filepath.Join(tmp, filepath.FromSlash(p)), min(left, maxFile))
		if err != nil {
			return nil, fmt.Errorf("unpacking %s: %w", p, err)
		}
		left -= n
	}
	b, err := json.Marshal(info)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tmp, "backup.json"), b, 0o600); err != nil {
		return nil, err
	}
	if _, err := Open(tmp, have); err != nil { // before an earlier one goes
		return nil, err
	}
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return nil, err
	}
	return Open(dir, have)
}

func inSources(p string) bool {
	for _, s := range sys.SettingsSources {
		if strings.HasPrefix(p, s+"/") {
			return true
		}
	}
	return false
}

func unpackFile(f *zip.File, to string, limit int64) (int64, error) {
	r, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer r.Close()
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return 0, err
	}
	w, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	// what the archive says of a file's size isn't believed
	n, err := io.Copy(w, io.LimitReader(r, limit+1))
	if err = errors.Join(err, w.Close()); err == nil && n > limit {
		err = errors.New("it's too large for a settings backup")
	}
	return n, err
}

// Open reads the backup unpacked in dir. have is this Packrat's version: a
// backup from a newer one is refused. Without a backup there the error is
// fs.ErrNotExist.
func Open(dir, have string) (*Backup, error) {
	b := &Backup{Dir: dir}
	if err := readJSON(filepath.Join(dir, "backup.json"), &b.Info); err != nil {
		return nil, err
	}
	b.Store = &config.Store{Dir: b.Path("/etc/packrat")}
	if err := readJSON(b.Stage("machine.json"), &b.Machine); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("the backup has no machine.json, so it isn't a whole settings backup")
		}
		return nil, fmt.Errorf("machine.json: %w", err)
	}
	if newer(b.Machine.Packrat, have) || b.Machine.Format > 1 {
		return nil, inputErr("this backup is from Packrat %s, and this is %s: install %s or newer first, then restore", b.Machine.Packrat, have, b.Machine.Packrat)
	}
	if _, err := b.Store.MigrateRestic(); err != nil {
		return nil, err
	}
	return b, nil
}

func readJSON(p string, v any) error {
	f, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	return json.Unmarshal(f, v)
}

var versionRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-beta\.(\d+))?(?:-(\d+)-g[0-9a-f]+)?`)

// newer: a is a later Packrat than b, by release, test build and commits
// since. A development build without a number is neither.
func newer(a, b string) bool {
	x, y := versionRe.FindStringSubmatch(a), versionRe.FindStringSubmatch(b)
	if x == nil || y == nil || strings.HasPrefix(a, "0.0.0") || strings.HasPrefix(b, "0.0.0") {
		return false
	}
	for i := 1; i < len(x); i++ {
		if x[i] == y[i] {
			continue
		}
		if i == 4 && (x[i] == "" || y[i] == "") {
			return x[i] == "" // a release is later than its test builds
		}
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		return m > n
	}
	return false
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func sameFile(a, b string) bool {
	x, err := os.ReadFile(a)
	if err != nil {
		return false
	}
	y, err := os.ReadFile(b)
	return err == nil && bytes.Equal(x, y)
}
