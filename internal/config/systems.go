package config

import (
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/BurntSushi/toml"
)

// Systems is systems.toml (owner, 2026-12-14: linked systems): the other
// Packrat systems this NAS can open (Links, each with the token the other
// NAS gave it) and the ones that can open this NAS (Peers, each with the
// hash of the token this NAS gave out). Root-only: the tokens are secrets.
type Systems struct {
	Links []SystemLink `toml:"link"`
	Peers []SystemPeer `toml:"peer"`
}

// SystemLink is another Packrat this NAS opens through its API.
type SystemLink struct {
	Name string `toml:"name"` // its host name, as it gave it when linking
	URL  string `toml:"url"`  // https://HOST:PORT
	// Fingerprint: the SHA-256 of its HTTPS certificate (AA:BB:…), checked
	// on every connection instead of a certificate authority.
	Fingerprint string `toml:"fingerprint"`
	Token       string `toml:"token"`
	// Access: full or watch, as the other NAS allowed it.
	Access   string    `toml:"access"`
	Color    int       `toml:"color"` // 1–6: --sys1 … --sys6
	LinkedAt time.Time `toml:"linked_at"`
	// As is this NAS's name there (since Packrat 1.12.2).
	As string `toml:"as,omitempty"`
}

// SystemPeer is another Packrat that can open this NAS.
type SystemPeer struct {
	Name      string `toml:"name"`
	TokenHash string `toml:"token_hash"` // SHA-256 of the token, hex
	// Access: what it may do (full or watch); Cap: the most this NAS
	// allows it (the link code's limit, or Make it watch only).
	Access   string    `toml:"access"`
	Cap      string    `toml:"cap"`
	LinkedAt time.Time `toml:"linked_at"`
	LastUsed time.Time `toml:"last_used,omitzero"`
	LastAddr string    `toml:"last_addr,omitempty"`
}

const systemsHeader = "# Linked Packrat systems. Written by packratd (System › Systems, pkr systems).\n# [[link]]: systems this NAS can open; [[peer]]: systems that can open this NAS. Holds tokens: root only.\n"

// Systems loads systems.toml (missing: none).
func (s *Store) Systems() (Systems, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Systems
	if _, err := toml.DecodeFile(s.path("systems.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Systems{}, fmt.Errorf("systems.toml: %w", err)
	}
	return c, nil
}

// UpdateSystems changes systems.toml in one step.
func (s *Store) UpdateSystems(change func(*Systems) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Systems
	if _, err := toml.DecodeFile(s.path("systems.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("systems.toml: %w", err)
	}
	if err := change(&c); err != nil {
		return err
	}
	return s.write("systems.toml", c, 0o600, systemsHeader)
}
