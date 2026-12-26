package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/BurntSushi/toml"
)

// WireGuard is wireguard.toml: Network › Remote access's WireGuard server
// (Phase 10, owner 2026-12-12). Public data only: the NAS's private key
// is in /etc/wireguard/wg0.conf (root only), and a device's private key
// is shown once and never kept.
type WireGuard struct {
	Port      int      `toml:"port" json:"port"`
	Network   string   `toml:"network" json:"network"`                         // the VPN network, like 10.8.0.0/24
	ReachLAN  []string `toml:"reach_lan,omitempty" json:"reach_lan,omitempty"` // LAN networks devices may reach too
	Endpoint  string   `toml:"endpoint" json:"endpoint"`                       // the host name or address devices dial
	PublicKey string   `toml:"public_key" json:"public_key"`                   // the NAS's
	Peers     []WGPeer `toml:"peer" json:"peers"`
}

// WGPeer is one device.
type WGPeer struct {
	Name      string    `toml:"name" json:"name"`
	Address   string    `toml:"address" json:"address"` // its VPN address, like 10.8.0.2
	PublicKey string    `toml:"public_key" json:"public_key"`
	Added     time.Time `toml:"added" json:"added"`
}

// WireGuard loads wireguard.toml (missing: not set up).
func (s *Store) WireGuard() (*WireGuard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c WireGuard
	if _, err := toml.DecodeFile(s.path("wireguard.toml"), &c); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("wireguard.toml: %w", err)
	}
	return &c, nil
}

// SaveWireGuard replaces wireguard.toml; nil removes it.
func (s *Store) SaveWireGuard(c *WireGuard) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c == nil {
		if err := removeFile(s.path("wireguard.toml")); err != nil {
			return err
		}
		return nil
	}
	return s.write("wireguard.toml", c, 0o644, "# Network > Remote access: the WireGuard server and its devices. Written by packratd.\n# Public keys only: the NAS's private key is in /etc/wireguard/wg0.conf.\n")
}

// removeFile removes a config file; one that's already gone is fine.
func removeFile(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
