package config

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/BurntSushi/toml"
)

// Apps is apps.toml: the tiles at the top of Overview (owner,
// 2026-12-13). Docker apps are containers the admin picked (never added
// on their own: a published port isn't always a web page); shortcuts link
// to any URL. The file's order is the order on the page; a group's place
// is where its first app is.
type Apps struct {
	Apps []App `toml:"app"`
}

// App is one tile.
type App struct {
	ID          string `toml:"id"`
	Name        string `toml:"name"`
	Description string `toml:"description,omitempty"`
	Group       string `toml:"group"`
	// Container: a Docker app's container name (empty: a shortcut).
	Container string `toml:"container,omitempty"`
	// Port and Scheme: where a Docker app opens, on the NAS's own name.
	Port   int    `toml:"port,omitzero"`
	Scheme string `toml:"scheme,omitempty"`
	// URL: a shortcut's address, or a Docker app's own (a reverse-proxy
	// name) in place of the port.
	URL string `toml:"url,omitempty"`
	// Icon: "" the initials, "di:SLUG" an icon from dashboard-icons
	// (downloaded when picked), "upload:EXT" an uploaded picture.
	Icon string `toml:"icon,omitempty"`
}

// Apps loads apps.toml (missing: none).
func (s *Store) Apps() (Apps, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Apps
	if _, err := toml.DecodeFile(s.path("apps.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Apps{}, fmt.Errorf("apps.toml: %w", err)
	}
	return c, nil
}

// SaveApps replaces apps.toml.
func (s *Store) SaveApps(c Apps) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write("apps.toml", c, 0o644, "# The apps on Overview: picked Docker containers and shortcuts, in page order. Written by packratd.\n# Use Overview › Apps or pkr apps.\n")
}
