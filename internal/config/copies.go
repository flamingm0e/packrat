package config

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Copies is copies.toml (Phase 20): the linked systems whose ZFS copies
// this NAS stores. A sender stays in it after its link ends, while its
// copies are here.
type Copies struct {
	Senders []CopySender `toml:"sender"`
}

// CopySender is a system that sends its copies here.
type CopySender struct {
	Name string `toml:"name"` // the linked system's name
	// Allowed: it may add copies, while the link it was allowed for lasts
	// (Peer: that link's token hash; linking again is another link).
	Allowed bool   `toml:"allowed"`
	Peer    string `toml:"peer"`
	Account string `toml:"account"` // the account its SSH key signs in to
	Key     string `toml:"key,omitempty"`
	Pool    string `toml:"pool"`
	Dataset string `toml:"dataset"`         // POOL/replicas/NAME
	Limit   string `toml:"limit,omitempty"` // a ZFS quota (12T); "" is none
	// ReadBack: its account may send its own copies back (allowed since
	// Packrat 1.12.1; the ones allowed before get it when they're saved again).
	ReadBack bool `toml:"read_back,omitempty"`
	// Settings: it may keep its settings backup here too (allowed since
	// Packrat 1.12.2; the ones allowed before get it when they're saved again).
	Settings bool `toml:"settings,omitempty"`
	// SettingsPlan is when its settings backup runs, as it told this NAS.
	SettingsPlan CopySettings `toml:"settings_plan,omitzero"`
	// Refused: the token hash of a system that linked under this name and
	// was refused the copies the earlier one left.
	Refused string `toml:"refused,omitempty"`
	// Link is what this NAS saw of the link Peer names, to tell that system
	// from one that links under its name later.
	Link CopyLink `toml:"link,omitzero"`
	// AlwaysKeep: what's never removed, whatever the sender's plans say.
	AlwaysKeep Keep       `toml:"always_keep"`
	Plans      []CopyPlan `toml:"plan"`
}

// CopyLink describes a sender's link.
type CopyLink struct {
	LinkedAt    time.Time `toml:"linked_at,omitzero"`
	LastSeen    time.Time `toml:"last_seen,omitzero"`
	Addr        string    `toml:"addr,omitempty"`
	Certificate string    `toml:"certificate,omitempty"` // SHA-256, AA:BB:…
}

// CopySettings is a sender's settings backup.
type CopySettings struct {
	On    bool      `toml:"on" json:"on"`
	Time  string    `toml:"time,omitempty" json:"time,omitempty"` // daily, HH:MM
	Since time.Time `toml:"since,omitzero" json:"since,omitzero"`
}

// CopyPlan is a sender's replication plan, as it told this NAS.
type CopyPlan struct {
	Name      string   `toml:"name" json:"name"`
	Datasets  []string `toml:"datasets" json:"datasets"` // the sender's own names
	Recursive bool     `toml:"recursive,omitempty" json:"recursive,omitempty"`
	Every     string   `toml:"every" json:"every"`
	Time      string   `toml:"time,omitempty" json:"time,omitempty"`
	Enabled   bool     `toml:"enabled" json:"enabled"`
	Keep      Keep     `toml:"keep" json:"keep"`
	// Since: when this NAS first heard of it, or it was turned on again: a
	// copy isn't overdue before that.
	Since time.Time `toml:"since,omitzero" json:"since,omitzero"`
}

const copiesHeader = "# Copies this NAS stores for linked systems. Written by packratd (System › Systems, pkr systems allow-copies).\n"

func (s *Store) readCopies() (Copies, error) {
	var c Copies
	if _, err := toml.DecodeFile(s.path("copies.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Copies{}, fmt.Errorf("copies.toml: %w", err)
	}
	return c, nil
}

// Copies loads copies.toml (missing: none).
func (s *Store) Copies() (Copies, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readCopies()
}

// UpdateCopies changes copies.toml in one step.
func (s *Store) UpdateCopies(change func(*Copies) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.readCopies()
	if err != nil {
		return err
	}
	if err := change(&c); err != nil {
		return err
	}
	return s.write("copies.toml", c, 0o600, copiesHeader)
}

// HeldFor names the systems whose copies are in ds, inside it or above it
// (whole: ds holds all of a sender's copies).
func (c Copies) HeldFor(ds string) (names []string, whole bool) {
	under := func(d, p string) bool { return d == p || strings.HasPrefix(d, p+"/") }
	for _, s := range c.Senders {
		if under(s.Dataset, ds) {
			names, whole = append(names, s.Name), true
		} else if under(ds, s.Dataset) {
			names = append(names, s.Name)
		}
	}
	return names, whole
}
