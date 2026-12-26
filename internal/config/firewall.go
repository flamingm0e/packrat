package config

import (
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/BurntSushi/toml"
)

// Firewall is firewall.toml: the firewalld rules Packrat added for
// shares and SSH, so it removes only those again (owner decision
// 2026-12-04, "Firewall"). Packrat turns the firewall on only when asked
// (owner, 2026-12-11).
type Firewall struct {
	// LANOnly: the file services (SMB, NFS) are allowed from Networks
	// only, as rich rules in the default zone (firewalld).
	LANOnly  bool     `toml:"lan_only,omitempty"`
	Networks []string `toml:"networks,omitempty"`
	// RollbackUntil: Packrat turned the firewall on and waits until then
	// for the change to be kept (zero: nothing waits).
	RollbackUntil time.Time      `toml:"rollback_until,omitempty"`
	Rules         []FirewallRule `toml:"rule"`
	// Opened: the record before zones were kept (service names only, in
	// the default zone of the time). Read once, then written as Rules.
	Opened []string `toml:"opened,omitempty"`
}

// FirewallRule is a service Packrat allowed in one zone, and which copies
// it added: the runtime one (now), the permanent one (after a reload or
// restart), or both. A copy someone else made is never removed.
type FirewallRule struct {
	Service string `toml:"service"`
	Zone    string `toml:"zone"`
	// Source: a rich rule allowing Service from this network only (LAN
	// only); empty: the service for everyone.
	Source    string `toml:"source,omitempty"`
	Runtime   bool   `toml:"runtime"`
	Permanent bool   `toml:"permanent"`
}

// Firewall loads firewall.toml (missing: nothing opened).
func (s *Store) Firewall() (Firewall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Firewall
	if _, err := toml.DecodeFile(s.path("firewall.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Firewall{}, fmt.Errorf("firewall.toml: %w", err)
	}
	return c, nil
}

// SaveFirewall replaces firewall.toml.
func (s *Store) SaveFirewall(c Firewall) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("firewall.toml", c, 0o644, "# firewalld rules Packrat added for shares and SSH, by zone. Written by packratd.\n# It removes only these when nothing needs them any more.\n")
}
