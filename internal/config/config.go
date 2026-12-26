// Package config reads and writes Packrat's own settings: TOML files in
// /etc/packrat (ARCHITECTURE.md, "Config files").
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
)

// Mode is whether Packrat may change the system.
type Mode string

const (
	// ReadOnly is the default on a fresh install: Packrat observes only.
	ReadOnly Mode = "read-only"
	// Managing lets Packrat apply changes. Switching to it is an
	// explicit owner action.
	Managing Mode = "managing"
)

// Settings is packrat.toml.
type Settings struct {
	Mode       Mode       `toml:"mode"`
	Web        Web        `toml:"web"`
	Appearance Appearance `toml:"appearance"`
}

// Appearance holds look-and-feel settings that apply to every user.
type Appearance struct {
	// Theme is the default theme for the whole app and the login screen
	// (each browser can pick its own): aurora (default), ocean, ember,
	// forest, midnight, light, dark, dusk, sand, contrast.
	Theme string `toml:"theme,omitempty"`
	// Fonts is the font pair for everyone (owner, 2026-12-11): inter
	// (Inter + JetBrains Mono, default), plex, atkinson, source.
	Fonts string `toml:"fonts,omitempty"`
	// LoginBackground is the older name for Theme, still read.
	LoginBackground string `toml:"login_background,omitempty"`
}

// Themes are the valid theme names, default first.
var Themes = []string{"aurora", "ocean", "ember", "forest", "midnight", "light", "dark", "dusk", "sand", "contrast"}

// Fonts are the valid font pairs, default first.
var Fonts = []string{"inter", "plex", "atkinson", "source"}

// Web holds the web UI and API listener settings.
type Web struct {
	Listen  string `toml:"listen,omitempty"`   // default ":8484"
	TLSCert string `toml:"tls_cert,omitempty"` // default <dir>/tls/cert.pem
	TLSKey  string `toml:"tls_key,omitempty"`  // default <dir>/tls/key.pem
}

// User is one account in users.toml.
type User struct {
	Name         string `toml:"name"`
	Role         string `toml:"role"`          // admin
	PasswordHash string `toml:"password_hash"` // pbkdf2-sha256$iter$salt$hash
	TOTPSecret   string `toml:"totp_secret,omitempty"`
}

// usersFile is users.toml: the web admin logins ([[user]]) and the NAS
// accounts and groups Packrat manages ([[account]], [[group]]). Every
// writer reads the whole file and keeps the sections it doesn't change.
type usersFile struct {
	Users    []User    `toml:"user"`
	Accounts []Account `toml:"account,omitempty"`
	Groups   []Group   `toml:"group,omitempty"`
}

const usersHeader = "# Packrat accounts. Managed by packratd; edit with care.\n# [[user]] = web admin login; [[account]] / [[group]] = NAS users and groups.\n"

// Store gives access to the config directory. It is safe for concurrent use.
type Store struct {
	Dir string // /etc/packrat
	mu  sync.Mutex
}

// DefaultDir is where Packrat keeps its settings.
const DefaultDir = "/etc/packrat"

func (s *Store) path(name string) string { return filepath.Join(s.Dir, name) }

// Settings loads packrat.toml, filling defaults. A missing file means a
// fresh install: read-only mode.
func (s *Store) Settings() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings()
}

func (s *Store) settings() (Settings, error) {
	var st Settings
	_, err := toml.DecodeFile(s.path("packrat.toml"), &st)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Settings{}, fmt.Errorf("packrat.toml: %w", err)
	}
	switch st.Mode {
	case "":
		st.Mode = ReadOnly
	case ReadOnly, Managing:
	default:
		return Settings{}, fmt.Errorf("packrat.toml: unknown mode %q (use %q or %q)", st.Mode, ReadOnly, Managing)
	}
	if st.Web.Listen == "" {
		st.Web.Listen = ":8484"
	}
	if st.Web.TLSCert == "" {
		st.Web.TLSCert = s.path("tls/cert.pem")
	}
	if st.Web.TLSKey == "" {
		st.Web.TLSKey = s.path("tls/key.pem")
	}
	if st.Appearance.Theme == "" {
		st.Appearance.Theme = st.Appearance.LoginBackground
	}
	if !slices.Contains(Themes, st.Appearance.Theme) {
		st.Appearance.Theme = Themes[0]
	}
	if !slices.Contains(Fonts, st.Appearance.Fonts) {
		st.Appearance.Fonts = Fonts[0]
	}
	return st, nil
}

// SetAppearance sets the default theme and the fonts in packrat.toml,
// keeping other settings.
func (s *Store) SetAppearance(theme, fonts string) error {
	if !slices.Contains(Themes, theme) {
		return fmt.Errorf("unknown theme %q: one of %s", theme, strings.Join(Themes, ", "))
	}
	if !slices.Contains(Fonts, fonts) {
		return fmt.Errorf("unknown fonts %q: one of %s", fonts, strings.Join(Fonts, ", "))
	}
	return s.updateSettings(func(st *Settings) {
		st.Appearance = Appearance{Theme: theme, Fonts: fonts}
	})
}

// SetMode changes the mode in packrat.toml, keeping other settings.
func (s *Store) SetMode(m Mode) error {
	if m != ReadOnly && m != Managing {
		return fmt.Errorf("unknown mode %q", m)
	}
	return s.updateSettings(func(st *Settings) { st.Mode = m })
}

// updateSettings changes packrat.toml as written (no defaults filled in).
func (s *Store) updateSettings(change func(*Settings)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st Settings
	if _, err := toml.DecodeFile(s.path("packrat.toml"), &st); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("packrat.toml: %w", err)
	}
	change(&st)
	out := struct {
		Mode       Mode        `toml:"mode"`
		Web        *Web        `toml:"web,omitempty"`
		Appearance *Appearance `toml:"appearance,omitempty"`
	}{Mode: st.Mode}
	if st.Web != (Web{}) {
		out.Web = &st.Web
	}
	if st.Appearance != (Appearance{}) {
		out.Appearance = &st.Appearance
	}
	return s.write("packrat.toml", out, 0o644, "# Packrat settings. See https://packrat.jmf.tech/docs/latest/configuration/.\n# mode: \"read-only\" (observe only) or \"managing\".\n")
}

// Users loads users.toml. A missing file means no accounts yet.
func (s *Store) Users() ([]User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.users()
}

func (s *Store) users() ([]User, error) {
	f, err := s.usersFile()
	return f.Users, err
}

func (s *Store) usersFile() (usersFile, error) {
	var f usersFile
	if _, err := toml.DecodeFile(s.path("users.toml"), &f); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return usersFile{}, fmt.Errorf("users.toml: %w", err)
	}
	return f, nil
}

func (s *Store) writeUsers(f usersFile) error {
	return s.write("users.toml", f, 0o600, usersHeader)
}

// SaveUser adds or replaces a user by name.
func (s *Store) SaveUser(u User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.usersFile()
	if err != nil {
		return err
	}
	replaced := false
	for i := range f.Users {
		if f.Users[i].Name == u.Name {
			f.Users[i], replaced = u, true
		}
	}
	if !replaced {
		f.Users = append(f.Users, u)
	}
	return s.writeUsers(f)
}

// write encodes v as TOML and replaces name atomically (temp file, fsync,
// rename), so a crash never leaves a half-written config.
func (s *Store) write(name string, v any, perm os.FileMode, header string) error {
	var buf bytes.Buffer
	buf.WriteString(header)
	if err := toml.NewEncoder(&buf).Encode(v); err != nil {
		return err
	}
	// name may be in a folder of its own (desktops/…)
	dir := filepath.Dir(s.path(name))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(name)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path(name))
}

// ErrUsersExist means the first account was already created.
var ErrUsersExist = errors.New("an account already exists")

// ErrNoUser is an account name that doesn't exist.
var ErrNoUser = errors.New("no such account")

// CreateFirstUser saves u only if there is no account yet, in one step,
// so two simultaneous setups can't both create an admin.
func (s *Store) CreateFirstUser(u User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.usersFile()
	if err != nil {
		return err
	}
	if len(f.Users) > 0 {
		return ErrUsersExist
	}
	f.Users = []User{u}
	return s.writeUsers(f)
}

// UpdateUser changes one account under the store lock: it reads the
// current record, lets change edit it, and saves it, so two changes to
// different fields (a password and two-factor) never undo each other.
func (s *Store) UpdateUser(name string, change func(*User) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.usersFile()
	if err != nil {
		return err
	}
	for i := range f.Users {
		if f.Users[i].Name == name {
			if err := change(&f.Users[i]); err != nil {
				return err
			}
			return s.writeUsers(f)
		}
	}
	return ErrNoUser
}
