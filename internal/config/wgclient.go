package config

import (
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/BurntSushi/toml"
)

// WGConnection is one of wireguard-connections.toml's connections:
// Network › Remote access's "Connect to another site", the NAS as a
// WireGuard client of a server elsewhere (Phase 10, owner 2026-12-12,
// #182; design NetworkWireGuardClient.dc.html). Public data only: the
// private key, and a preshared key, are in /etc/wireguard/<interface>.conf
// (root only).
type WGConnection struct {
	Name       string    `toml:"name" json:"name"`
	Interface  string    `toml:"interface" json:"interface"`     // wg1 … wg9
	Endpoint   string    `toml:"endpoint" json:"endpoint"`       // host:port the NAS dials
	PublicKey  string    `toml:"public_key" json:"public_key"`   // the other side's
	Address    []string  `toml:"address" json:"address"`         // the NAS's in the tunnel, like 10.20.0.2/32
	AllowedIPs []string  `toml:"allowed_ips" json:"allowed_ips"` // the networks reached through it
	Keepalive  int       `toml:"keepalive" json:"keepalive"`     // seconds
	MTU        int       `toml:"mtu,omitempty" json:"mtu,omitempty"`
	Preshared  bool      `toml:"preshared,omitempty" json:"preshared,omitempty"` // a preshared key is in the .conf
	Added      time.Time `toml:"added" json:"added"`
	// Enabled: brought up (and not disconnected since). Up is when.
	Enabled bool      `toml:"enabled" json:"enabled"`
	Up      time.Time `toml:"up,omitempty" json:"up,omitempty"`
	// Kept: confirmed once, after its first rollback.
	Kept bool `toml:"kept,omitempty" json:"kept,omitempty"`
	// RollbackUntil: brought up and not kept yet; the rollback timer takes
	// it down at this time.
	RollbackUntil time.Time `toml:"rollback_until,omitempty" json:"rollback_until,omitempty"`
}

type wgConnections struct {
	Connection []WGConnection `toml:"connection"`
}

// WGConnections loads wireguard-connections.toml (missing: none).
func (s *Store) WGConnections() ([]WGConnection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c wgConnections
	if _, err := toml.DecodeFile(s.path("wireguard-connections.toml"), &c); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []WGConnection{}, nil
		}
		return nil, fmt.Errorf("wireguard-connections.toml: %w", err)
	}
	if c.Connection == nil {
		c.Connection = []WGConnection{}
	}
	return c.Connection, nil
}

// SaveWGConnections replaces wireguard-connections.toml; none removes it.
func (s *Store) SaveWGConnections(c []WGConnection) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(c) == 0 {
		return removeFile(s.path("wireguard-connections.toml"))
	}
	return s.write("wireguard-connections.toml", wgConnections{Connection: c}, 0o644, "# Network > Remote access: WireGuard connections to other sites. Written by packratd.\n# Public data only: each private key is in /etc/wireguard/<interface>.conf.\n")
}
