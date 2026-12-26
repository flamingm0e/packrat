package config

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/BurntSushi/toml"
)

// Beszel is beszel.toml: System › Monitoring › Beszel agent (Phase 19,
// owner 2026-12-26). The hub's key and the token are root-only in
// /etc/packrat/secrets.
type Beszel struct {
	// Hub is the Beszel hub's address.
	Hub string `toml:"hub"`
	// Containers: the agent gets Docker's socket and reports containers.
	Containers bool `toml:"containers"`
}

// Beszel loads beszel.toml (missing: not connected).
func (s *Store) Beszel() (*Beszel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Beszel
	if _, err := toml.DecodeFile(s.path("beszel.toml"), &c); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("beszel.toml: %w", err)
	}
	return &c, nil
}

// SaveBeszel replaces beszel.toml; nil removes it.
func (s *Store) SaveBeszel(c *Beszel) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c == nil {
		return removeFile(s.path("beszel.toml"))
	}
	return s.write("beszel.toml", c, 0o644, "# System > Monitoring > Beszel agent: the hub it reports to. Written by packratd. The hub's key and the token are in /etc/packrat/secrets.\n")
}
