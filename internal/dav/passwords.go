// Package dav is WebDAV (Phase 10, owner 2026-12-12; design
// SharesWebDAV.dc.html): packratd serves the shares with WebDAV on at
// /dav/<share>/ to Packrat's users, who sign in with a WebDAV password,
// one per device. Every file operation goes through the Files helper
// running as that user, so permissions, and a share's read or
// read-write, are the same as over SMB and in Files.
package dav

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"packrat/internal/auth"
	"packrat/internal/config"
	"packrat/internal/files"
	"packrat/internal/tz"
)

// ErrInput is a request that can't be done as asked.
var ErrInput = errors.New("invalid request")

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// KV keeps when each password was last used.
type KV interface {
	Value(k string) (string, error)
	SetValue(k, v string) error
}

// Manager keeps WebDAV passwords and serves WebDAV.
type Manager struct {
	Store *config.Store
	Files *files.Manager
	KV    KV
	// ReadOnly: Packrat is in read-only mode, so WebDAV only reads (as
	// Files does).
	ReadOnly func() bool
	Now      func() time.Time
	Throttle auth.Throttle

	mu   sync.Mutex
	used map[string]time.Time // user/device → last use written to KV
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// Password is one of a user's WebDAV passwords, for the Users page.
type Password struct {
	Name     string     `json:"name"`
	Added    string     `json:"added"`
	LastUsed *time.Time `json:"last_used,omitempty"`
}

var deviceName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

func usedKey(user, name string) string { return "dav_used/" + user + "/" + name }

// hash is a password's SHA-256: dashes and spaces left out, lowercase,
// as people may type it.
func hash(pw string) string {
	pw = strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(pw))
	sum := sha256.Sum256([]byte(pw))
	return hex.EncodeToString(sum[:])
}

// NewPassword is 80 random bits: 16 base32 characters in groups of 4.
func NewPassword() string {
	t := strings.ToLower(rand.Text()[:16])
	return t[:4] + "-" + t[4:8] + "-" + t[8:12] + "-" + t[12:]
}

func findAccount(accs []config.Account, user string) int {
	return slices.IndexFunc(accs, func(a config.Account) bool { return a.Name == user })
}

// Passwords lists a user's WebDAV passwords, with when each was last used.
func (m *Manager) Passwords(user string) ([]Password, error) {
	accs, _, err := m.Store.Accounts()
	if err != nil {
		return nil, err
	}
	i := findAccount(accs, user)
	if i < 0 {
		return nil, inputErr("%s isn't a user Packrat manages", user)
	}
	out := []Password{}
	for _, p := range accs[i].WebDAV {
		v := Password{Name: p.Name, Added: p.Added}
		if m.KV != nil {
			if s, err := m.KV.Value(usedKey(user, p.Name)); err == nil && s != "" {
				if t, err := time.Parse(time.RFC3339, s); err == nil {
					v.LastUsed = &t
				}
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// Add makes a WebDAV password for one of user's devices and returns it:
// the only time it's shown.
func (m *Manager) Add(user, name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !deviceName.MatchString(name) {
		return "", inputErr("a device's name: lowercase letters, digits, . _ - (up to 32), like robin-phone")
	}
	pw := NewPassword()
	err := m.Store.UpdateAccounts(func(accs []config.Account, grps []config.Group) ([]config.Account, []config.Group, error) {
		i := findAccount(accs, user)
		if i < 0 {
			return nil, nil, inputErr("%s isn't a user Packrat manages", user)
		}
		if slices.ContainsFunc(accs[i].WebDAV, func(p config.DAVPassword) bool { return p.Name == name }) {
			return nil, nil, inputErr("%s has a WebDAV password called %s already", user, name)
		}
		accs[i].WebDAV = append(slices.Clone(accs[i].WebDAV), config.DAVPassword{Name: name, Hash: hash(pw), Added: m.now().Format("2006-01-02")})
		return accs, grps, nil
	})
	if err != nil {
		return "", err
	}
	return pw, nil
}

// Remove removes one of user's WebDAV passwords: that device can't sign
// in any more. Its last use goes with it (a new password with the same
// name starts unused).
func (m *Manager) Remove(user, name string) error {
	defer m.forget(user, name)
	return m.Store.UpdateAccounts(func(accs []config.Account, grps []config.Group) ([]config.Account, []config.Group, error) {
		i := findAccount(accs, user)
		if i < 0 {
			return nil, nil, inputErr("%s isn't a user Packrat manages", user)
		}
		j := slices.IndexFunc(accs[i].WebDAV, func(p config.DAVPassword) bool { return p.Name == name })
		if j < 0 {
			return nil, nil, inputErr("%s has no WebDAV password called %q", user, name)
		}
		accs[i].WebDAV = slices.Delete(slices.Clone(accs[i].WebDAV), j, j+1)
		return accs, grps, nil
	})
}

// check finds the device whose password user signed in with ("": none).
func (m *Manager) check(user, pw string) string {
	accs, _, err := m.Store.Accounts()
	if err != nil {
		return ""
	}
	i := findAccount(accs, user)
	if i < 0 || pw == "" {
		return ""
	}
	h := []byte(hash(pw))
	found := ""
	for _, p := range accs[i].WebDAV {
		if subtle.ConstantTimeCompare(h, []byte(p.Hash)) == 1 {
			found = p.Name
		}
	}
	return found
}

func (m *Manager) forget(user, name string) {
	k := usedKey(user, name)
	m.mu.Lock()
	delete(m.used, k)
	m.mu.Unlock()
	if m.KV != nil {
		m.KV.SetValue(k, "") //nolint:errcheck
	}
}

// touch notes that a password was used, at most every 10 minutes.
func (m *Manager) touch(user, name string) {
	if m.KV == nil {
		return
	}
	now := m.now()
	k := usedKey(user, name)
	m.mu.Lock()
	if m.used == nil {
		m.used = map[string]time.Time{}
	}
	if t, ok := m.used[k]; ok && now.Sub(t) < 10*time.Minute {
		m.mu.Unlock()
		return
	}
	m.used[k] = now
	m.mu.Unlock()
	m.KV.SetValue(k, now.UTC().Format(time.RFC3339)) //nolint:errcheck
}
