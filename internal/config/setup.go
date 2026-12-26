package config

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/BurntSushi/toml"
)

// Setup is setup.toml: how far first-run setup got (owner decision
// 2026-12-04, "First-run setup"). Started is set when the wizard creates
// the admin account; until Done, the web UI opens the wizard after login.
// An admin made with `pkr admin init` never starts it.
type Setup struct {
	Started  bool   `toml:"started"`
	Done     bool   `toml:"done"`
	Finished string `toml:"finished,omitempty"` // RFC 3339
}

// Setup loads setup.toml (missing: setup never started).
func (s *Store) Setup() (Setup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Setup
	if _, err := toml.DecodeFile(s.path("setup.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Setup{}, fmt.Errorf("setup.toml: %w", err)
	}
	return c, nil
}

// SaveSetup replaces setup.toml.
func (s *Store) SaveSetup(c Setup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("setup.toml", c, 0o644, "# How far first-run setup got. Written by packratd.\n")
}
