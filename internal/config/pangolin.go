package config

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/BurntSushi/toml"
)

// Pangolin is pangolin.toml: Network › Services › Pangolin (owner,
// 2026-12-16): this NAS as a site of your Pangolin server, through Newt.
// The site's secret and the API key are root-only in /etc/packrat/secrets.
type Pangolin struct {
	// Endpoint is the Pangolin server (its dashboard's address), Newt's
	// endpoint.
	Endpoint string `toml:"endpoint"`
	// NewtID is the site's Newt ID.
	NewtID string `toml:"newt_id"`
	// Unit: the site runs through a Newt set up outside Packrat, as this
	// service (owner, 2026-12-16); Packrat reads its endpoint and Newt ID
	// from it and leaves it as it is. Empty: Packrat's own
	// packrat-newt.service.
	Unit string `toml:"unit,omitempty"`
	// API: Pangolin's integration API, when a key is saved.
	API *PangolinAPI `toml:"api,omitempty"`
}

// PangolinAPI is where Pangolin's API answers and which site is this
// NAS's.
type PangolinAPI struct {
	URL string `toml:"url"` // https://api.example.com/v1
	Org string `toml:"org"` // the organization's ID
	// SiteID is the site whose Newt ID is this NAS's, found when the key
	// was saved.
	SiteID   int    `toml:"site_id"`
	SiteName string `toml:"site_name"`
}

// Pangolin loads pangolin.toml (missing: not connected).
func (s *Store) Pangolin() (*Pangolin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Pangolin
	if _, err := toml.DecodeFile(s.path("pangolin.toml"), &c); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("pangolin.toml: %w", err)
	}
	return &c, nil
}

// SavePangolin replaces pangolin.toml; nil removes it.
func (s *Store) SavePangolin(c *Pangolin) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c == nil {
		return removeFile(s.path("pangolin.toml"))
	}
	return s.write("pangolin.toml", c, 0o644, "# Network > Services > Pangolin: this NAS as a Pangolin site. Written by packratd. The site's secret and the API key are in /etc/packrat/secrets.\n")
}
