package config

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Computers is computers.toml (Phase 24, part 2): the restic server other
// computers back up to, and their logins. The computers stay in it while
// the server is off: their backups are still here.
type Computers struct {
	On      bool   `toml:"on"`
	Pool    string `toml:"pool,omitempty"`
	Dataset string `toml:"dataset,omitempty"` // POOL/NAME, with a dataset for each computer
	Port    int    `toml:"port,omitempty"`
	// Host is the name or address the computers reach this NAS at.
	Host string `toml:"host,omitempty"`
	// ProxyCert: the reverse proxy's certificate for this name ("": a
	// certificate of its own, made by Packrat).
	ProxyCert string     `toml:"proxy_cert,omitempty"`
	List      []Computer `toml:"computer"`
}

// Computer is a computer that backs up here with its own restic.
type Computer struct {
	Name  string `toml:"name"`  // its login, and its dataset's name
	Space string `toml:"space"` // the most it may take, a ZFS size (500G)
	// Overdue: warn after this many days without a backup (0: never).
	Overdue int `toml:"overdue_days"`
	// Hash is its password's, as the server's password file has it. The
	// password itself is shown once and kept nowhere.
	Hash  string    `toml:"hash"`
	Added time.Time `toml:"added"`
}

const computersHeader = "# The restic server other computers back up to. Written by packratd (Backups, pkr computers).\n"

func (s *Store) readComputers() (Computers, error) {
	var c Computers
	if _, err := toml.DecodeFile(s.path("computers.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Computers{}, fmt.Errorf("computers.toml: %w", err)
	}
	return c, nil
}

// Computers loads computers.toml (missing: off, none).
func (s *Store) Computers() (Computers, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readComputers()
}

// UpdateComputers changes computers.toml in one step.
func (s *Store) UpdateComputers(change func(*Computers) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.readComputers()
	if err != nil {
		return err
	}
	if err := change(&c); err != nil {
		return err
	}
	return s.write("computers.toml", c, 0o600, computersHeader)
}

// HeldFor names the computers whose backups are in ds, inside it or above
// it.
func (c Computers) HeldFor(ds string) (names []string) {
	under := func(d, p string) bool { return d == p || strings.HasPrefix(d, p+"/") }
	for _, x := range c.List {
		if d := c.Dataset + "/" + x.Name; c.Dataset != "" && (under(d, ds) || under(ds, d)) {
			names = append(names, x.Name)
		}
	}
	return names
}
