package config

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/BurntSushi/toml"
)

// DDNS is ddns.toml: Network › Remote access's dynamic DNS (Phase 10,
// owner 2026-12-12). The token (or, for "url", the whole update URL,
// which usually holds one) is root-only in /etc/packrat/secrets.
type DDNS struct {
	// Provider: duckdns, cloudflare or url.
	Provider string `toml:"provider"`
	// Name: the host name kept pointing at the public address
	// (home.duckdns.org, nas.example.com); for url, the name it updates.
	Name string `toml:"name"`
}

// DDNS loads ddns.toml (missing: off).
func (s *Store) DDNS() (*DDNS, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c DDNS
	if _, err := toml.DecodeFile(s.path("ddns.toml"), &c); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("ddns.toml: %w", err)
	}
	return &c, nil
}

// SaveDDNS replaces ddns.toml; nil removes it.
func (s *Store) SaveDDNS(c *DDNS) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c == nil {
		return removeFile(s.path("ddns.toml"))
	}
	return s.write("ddns.toml", c, 0o644, "# Network > Remote access: dynamic DNS. Written by packratd. The token is in /etc/packrat/secrets.\n")
}
